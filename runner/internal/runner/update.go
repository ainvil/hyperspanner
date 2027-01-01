package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// An installed runner updates itself to the build of the server that it connects to.
//
//  1. The server's welcome names its build and the SHA-256 of the archive with the runner.
//  2. The runner downloads the archive, and unpacks it beside its own version.
//  3. It starts the new version's command `install --update=<build>` outside its own service, which that restarts.
//  4. If the new runner does not reach the server, that command starts the old runner again (Update in install.go).
//
// Any later build has to understand what this one does here, as server/docs/protocol.md lists.

const (
	archivePath = "/release/hyperspanner-linux-x64.tar.gz"
	// downloadTimeout also ends a download that hangs while the control connection works.
	downloadTimeout = 10 * time.Minute
	downloadTries   = 3
	downloadPause   = 5 * time.Second
)

// failure is the last update that failed, in update.json.
// The build that failed can have written it, so its path and its fields never change.
type failure struct {
	Version string `json:"version"`
	Error   string `json:"error"`
}

func failurePath(stateDir string) string { return filepath.Join(stateDir, "update.json") }

func saveFailure(stateDir string, f failure) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writeFile(failurePath(stateDir), append(b, '\n'))
}

// readFailure returns the error with which the update to this build failed, or the empty text.
func readFailure(stateDir, version string) string {
	var f failure
	b, err := os.ReadFile(failurePath(stateDir))
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("could not read how the last update went: %v", err)
	}
	if f.Version != version {
		return ""
	}
	return f.Error
}

func forgetFailure(stateDir string) error {
	if err := os.Remove(failurePath(stateDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// offer is the build that the server's welcome names, on the control connection that it came over.
type offer struct {
	ctx     context.Context // ends with the connection
	conn    *wire.Conn
	server  string // its address
	version string
	sha256  string // empty if the server has no release
}

// updates is the runner's own update.
type updates struct {
	mu      sync.Mutex
	offer   *offer // the last one, or nil before the first
	running string // the build that the runner updates itself to, or the empty text
}

// offered takes up what the server's welcome says.
func (r *Runner) offered(o *offer) {
	r.updates.mu.Lock()
	defer r.updates.mu.Unlock()
	r.updates.offer = o
	r.update()
}

// updateAgain is the person's wish to try a build again that has failed.
func (r *Runner) updateAgain() {
	r.updates.mu.Lock()
	defer r.updates.mu.Unlock()
	if r.updates.running != "" {
		return
	}
	if err := forgetFailure(r.StateDir); err != nil {
		log.Printf("does not update itself: %v", err)
		return
	}
	r.update()
}

// update starts an update if the server has another build, and tells the server how it stands.
// The caller holds updates.mu.
func (r *Runner) update() {
	u := &r.updates
	o := u.offer
	if r.Releases == "" || o == nil || o.sha256 == "" || o.ctx.Err() != nil {
		return
	}
	status := map[string]any{"t": "update", "version": o.version}
	if u.running != "" {
		status["version"] = u.running
	} else if o.version == r.Version {
		return
	} else if why := readFailure(r.StateDir, o.version); why != "" {
		status["error"] = why
	} else {
		log.Printf("updates itself from version %s to the server's version %s", r.Version, o.version)
		u.running = o.version
		go r.runUpdate(o)
	}
	o.conn.WriteRecord(status) // an error ends the connection, and the next one gets the status again
}

// runUpdate returns only if the update fails, since it otherwise ends this process.
func (r *Runner) runUpdate(o *offer) {
	err := r.install(o)
	r.updates.mu.Lock()
	defer r.updates.mu.Unlock()
	r.updates.running = ""
	// After the end of a connection, the next welcome decides. Its server can have another build.
	if err != nil && o.ctx.Err() == nil {
		log.Printf("could not update itself to version %s: %v", o.version, err)
		if err := saveFailure(r.StateDir, failure{o.version, err.Error()}); err != nil {
			// Without the file, the runner would try the same build at once, again and again.
			log.Printf("could not save why the update failed: %v", err)
			o.conn.WriteRecord(map[string]any{"t": "update", "version": o.version, "error": err.Error()})
			return
		}
	}
	r.update()
}

// install gives the error that it has to save. The new version's command saves its own.
func (r *Runner) install(o *offer) error {
	dir, err := os.MkdirTemp(r.Releases, ".update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for try := 1; ; try++ {
		if err = download(o, dir); err == nil || try == downloadTries {
			break
		}
		// The server may be stopping, and then the connection ends soon too.
		select {
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-time.After(downloadPause):
		}
	}
	if err != nil {
		return fmt.Errorf("could not download the new version: %w", err)
	}
	if err := o.ctx.Err(); err != nil {
		return err
	}
	out, err := exec.Command("systemd-run", "--user", "--collect", "--wait", "--quiet",
		"--description=Update of the Hyperspanner runner", "--",
		filepath.Join(dir, "hyperspanner-runner"), "install", "--update="+o.version).CombinedOutput()
	if readFailure(r.StateDir, o.version) != "" {
		return nil
	}
	if err == nil {
		err = errors.New("this runner still runs")
	}
	return fmt.Errorf("the new version's install did not do its work: %w: %s", err, tail(out))
}

// download unpacks the server's archive into dir.
func download(o *offer, dir string) error {
	ctx, cancel := context.WithTimeout(o.ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", o.server+archivePath, nil)
	if err != nil {
		return err
	}
	client := &http.Client{CheckRedirect: wire.NoRedirect}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return wire.ReadRefusal(res)
	}
	path := filepath.Join(dir, "archive")
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(file, sum), res.Body)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != o.sha256 {
		return fmt.Errorf("the archive has the SHA-256 %s, and the server names %s", got, o.sha256)
	}
	if out, err := exec.CommandContext(ctx, "tar", "-xzf", path, "-C", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("tar: %w: %s", err, tail(out))
	}
	return nil
}
