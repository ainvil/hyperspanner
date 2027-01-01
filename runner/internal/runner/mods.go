package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The runner builds the mods whose folders are linked on this machine, and sends the builds to the server.

// modsInterval is how often the runner looks for changes in the linked folders while it is connected to the server.
// It builds a mod once two looks in a row found the same, so that it does not build files that are half saved.
// After maxLooks it builds one whose files never rest, such as because a program writes a log there.
const (
	modsInterval = 250 * time.Millisecond
	maxLooks     = 8
)

// uploadTimeout is as long as the server waits for a build.
const uploadTimeout = 5 * time.Minute

// modules are what a mod gets from the app and not from its build.
var modules = []string{"react", "react/jsx-runtime", "hyperspanner"}

// look is what the runner found in a mod's folder, and how many looks in a row found something else each time.
type look struct {
	files string
	looks int
}

// mod is a linked mod, with what the runner has found in its folder since it connected to the server.
type mod struct {
	wire.LinkedMod // what the server has of it
	seen           look
	built          string // the fingerprint of the files that were built last, or empty
	name           string // what follows is of that build
	build          *build // nil if it failed
	err            string // why it failed
	// After a request that failed, the next one waits until again.
	again time.Time
	wait  time.Duration
}

type build struct {
	API  int
	Hash string
	Code []byte
}

// buildMods builds the mods of the newest list that came, after each saved change, until ctx ends.
func buildMods(ctx context.Context, s savedServer, lists <-chan []wire.LinkedMod) {
	var all []*mod
	tick := time.NewTicker(modsInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case list := <-lists:
			all = withList(all, list)
		case <-tick.C:
			for _, m := range all {
				m.refresh()
				m.send(ctx, s)
			}
		}
	}
}

// withList returns the mods of a new list, which keep what the runner has found in their folders.
func withList(all []*mod, list []wire.LinkedMod) []*mod {
	known := map[string]*mod{}
	for _, m := range all {
		known[m.ID+" "+m.Folder] = m
	}
	next := make([]*mod, len(list))
	for i, linked := range list {
		m := known[linked.ID+" "+linked.Folder]
		if m == nil {
			m = &mod{}
		}
		m.LinkedMod, m.again, m.wait = linked, time.Time{}, 0
		next[i] = m
	}
	return next
}

// refresh builds the mod if its files have changed.
func (m *mod) refresh() {
	files, err := fingerprint(m.Folder)
	if err != nil {
		files = err.Error()
	}
	last := m.seen
	m.seen = look{files: files}
	if files == m.built {
		return
	}
	if last.files != files && last.looks < maxLooks {
		m.seen.looks = last.looks + 1
		return
	}
	m.built, m.err = files, ""
	m.again, m.wait = time.Time{}, 0
	m.name, m.build, err = buildMod(m.Folder)
	if err != nil {
		m.err = errorText(err)
		log.Printf("could not build the mod in %s: %v", m.Folder, err)
	}
}

// errorText returns an error as the server takes it.
func errorText(err error) string {
	text := strings.ReplaceAll(err.Error(), "\x00", "")
	return strings.ToValidUTF8(text[:min(len(text), wire.MaxErrorBytes)], "")
}

// send sends the last build or its error, unless the server has it.
func (m *mod) send(ctx context.Context, s savedServer) {
	if m.built == "" || time.Now().Before(m.again) {
		return
	}
	var err error
	address := s.Address + "/api/runner/mods/" + url.PathEscape(m.ID)
	switch {
	case m.build != nil && (m.build.Hash != m.Hash || m.Error != ""):
		query := url.Values{
			"folder": {m.Folder}, "name": {m.name}, "api": {strconv.Itoa(m.build.API)}, "hash": {m.build.Hash},
		}
		err = put(ctx, s, address+"/build?"+query.Encode(), "text/javascript", m.build.Code)
	case m.build == nil && m.err != m.Error:
		var body []byte
		body, err = json.Marshal(map[string]string{"folder": m.Folder, "name": m.name, "error": m.err})
		if err == nil {
			err = put(ctx, s, address+"/error", "application/json", body)
		}
	default:
		return
	}
	if err != nil {
		m.wait = min(max(2*m.wait, retryFirst), retryMost)
		m.again = time.Now().Add(m.wait)
		if ctx.Err() == nil {
			log.Printf("could not send the mod in %s to the server: %v", m.Folder, err)
		}
		return
	}
	m.wait = 0
	m.Error = m.err
	if m.build != nil {
		m.Hash = m.build.Hash
	}
	log.Printf("sent the mod in %s to the server", m.Folder)
}

// put sends a request with the machine's key.
func put(ctx context.Context, s savedServer, address, kind string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Key)
	req.Header.Set("Content-Type", kind)
	res, err := (&http.Client{CheckRedirect: wire.NoRedirect}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return wire.ReadRefusal(res)
	}
	io.Copy(io.Discard, res.Body)
	return nil
}

// findFolder returns the full path of a folder that a person typed.
// Two ways to one folder give the same path, so that it is the same mod.
func findFolder(folder string) (string, error) {
	folder, err := absFolder(folder)
	if err != nil {
		return "", err
	}
	if err := checkFolder(folder); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(folder)
}

// skipped says whether a file or folder is none of a mod's own code.
// Editors keep their temporary files under names with a dot.
func skipped(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

// fingerprint changes with each saved change to the folder's files.
func fingerprint(dir string) (string, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	// Without it there is nothing to build, and the folder can be one with very many files.
	if _, err := os.Stat(filepath.Join(dir, "mod.json")); err != nil {
		return "", err
	}
	hash := sha256.New()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed just now
			}
			return err
		}
		if path != dir && skipped(d.Name()) {
			if !d.IsDir() {
				return nil
			}
			if d.Name() == "node_modules" { // npm changes the folder's time with each installation
				if info, err := d.Info(); err == nil {
					fmt.Fprintf(hash, "%q %d\n", path, info.ModTime().UnixNano())
				}
			}
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(hash, "%q %d %d\n", path, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return string(hash.Sum(nil)), err
}

// buildMod also returns the mod's name if it fails, unless mod.json has none.
func buildMod(dir string) (name string, _ *build, _ error) {
	if err := checkFolder(dir); err != nil {
		return "", nil, err
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	text, err := os.ReadFile(filepath.Join(dir, "mod.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, errors.New("the folder has no mod.json")
	}
	if err != nil {
		return "", nil, err
	}
	var manifest struct {
		Name  string `json:"name"`
		API   int    `json:"api"`
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(text, &manifest); err != nil {
		return "", nil, fmt.Errorf("mod.json: %w", err)
	}
	if manifest.Name == "" {
		return "", nil, errors.New(`mod.json has no "name"`)
	}
	if !wire.ValidName(manifest.Name) {
		return "", nil, errors.New(`the "name" in mod.json has to have at most 100 characters, and no invisible ones`)
	}
	if manifest.API == 0 {
		return manifest.Name, nil, errors.New(`mod.json has no "api": the version of the mod API that the mod is for, such as 1`)
	}
	if manifest.Entry == "" {
		return manifest.Name, nil, errors.New(`mod.json has no "entry": the file with the entry function, such as "index.tsx"`)
	}
	result := api.Build(api.BuildOptions{
		AbsWorkingDir: dir,
		EntryPoints:   []string{manifest.Entry},
		Outdir:        dir, // nothing is written
		Bundle:        true,
		Format:        api.FormatESModule,
		Platform:      api.PlatformBrowser,
		Target:        api.ESNext,
		JSX:           api.JSXAutomatic,
		External:      modules,
		Loader:        map[string]api.Loader{".css": api.LoaderText},
		LogLevel:      api.LogLevelSilent,
		LogLimit:      5,
	})
	if len(result.Errors) > 0 {
		messages := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		text := strings.ReplaceAll(strings.Join(messages, ""), "✘ [ERROR] ", "")
		return manifest.Name, nil, errors.New(strings.TrimSpace(text))
	}
	code := result.OutputFiles[0].Contents
	if len(code) > wire.MaxModBytes {
		return manifest.Name, nil, fmt.Errorf("the built mod has more than %d MiB, which is the most that the app takes", wire.MaxModBytes/1024/1024)
	}
	// All that the app loads anew for: a changed name or API too.
	hash := sha256.New()
	fmt.Fprintf(hash, "%q %d\n", manifest.Name, manifest.API)
	hash.Write(code)
	b := &build{API: manifest.API, Hash: hex.EncodeToString(hash.Sum(nil))[:16], Code: code}
	return manifest.Name, b, nil
}
