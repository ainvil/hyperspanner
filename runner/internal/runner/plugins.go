package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

	sending bool // a request is on its way
	listed  bool // a list came after that request began
	// After a request that failed, the next one waits until again.
	again time.Time
	wait  time.Duration
	// What follows is of the build that the server lacks.
	failed  int    // how often the server did not take it
	refusal string // why, if the server is to tell the person
}

type build struct {
	API  int
	Hash string
	Code []byte
}

// buildMods builds the mods whose folders are linked, after each saved change, until ctx ends.
// It reads the list of them from the server each time changed has a value.
func buildMods(ctx context.Context, s savedServer, changed <-chan struct{}) {
	lists := make(chan []wire.LinkedMod)
	go readLists(ctx, s, changed, lists)
	var all []*mod
	sent := make(chan func()) // what a request that has ended changes in its mod
	tick := time.NewTicker(modsInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case list := <-lists:
			all = withList(all, list)
		case change := <-sent:
			change()
		case <-tick.C:
			for _, m := range all {
				m.refresh()
				m.send(ctx, s, sent)
			}
		}
	}
}

func readLists(ctx context.Context, s savedServer, changed <-chan struct{}, lists chan<- []wire.LinkedMod) {
	for {
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
		for wait := retryFirst; ; wait = min(2*wait, retryMost) {
			list, err := readList(ctx, s)
			if err == nil {
				select {
				case lists <- list:
				case <-ctx.Done():
				}
				break
			}
			if ctx.Err() != nil {
				return
			}
			log.Printf("could not read the list of mods: %v", err)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
		}
	}
}

func readList(ctx context.Context, s savedServer) ([]wire.LinkedMod, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodGet, "/api/runner/mods", "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, wire.ReadRefusal(res)
	}
	var q struct{ Mods []wire.LinkedMod }
	err = json.NewDecoder(res.Body).Decode(&q)
	return q.Mods, err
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
		m.LinkedMod, m.listed, m.again, m.wait = linked, true, time.Time{}, 0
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
	m.again, m.wait, m.failed, m.refusal = time.Time{}, 0, 0, ""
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

// send begins to send the last build or its error, unless the server has it.
// The runner goes on looking at all folders meanwhile, since a large build can take minutes.
func (m *mod) send(ctx context.Context, s savedServer, sent chan<- func()) {
	if m.built == "" || m.sending || time.Now().Before(m.again) {
		return
	}
	b, problem := m.build, m.err
	switch {
	case m.refusal != "":
		b, problem = nil, m.refusal
	case b != nil && b.Hash == m.Hash && m.Error == "", b == nil && problem == m.Error:
		return
	}
	m.sending, m.listed = true, false
	files, id, folder, name := m.built, m.ID, m.Folder, m.name
	go func() {
		err := put(ctx, s, id, folder, name, b, problem)
		select {
		case sent <- func() { m.end(files, b, problem, err) }:
		case <-ctx.Done():
		}
	}()
}

// end takes in how the request with this build or problem ended. It was of these files, which can have changed since.
func (m *mod) end(files string, b *build, problem string, err error) {
	m.sending = false
	if err == nil {
		log.Printf("sent the mod in %s to the server", m.Folder)
		if !m.listed { // else the list is newer, or one that is newer follows
			m.Error = problem
			if b != nil {
				m.Hash = b.Hash
			}
		}
	} else {
		log.Printf("could not send the mod in %s to the server: %v", m.Folder, err)
	}
	if files != m.built {
		return
	}
	m.refusal = ""
	if err == nil {
		m.wait = 0
		return
	}
	m.wait = min(max(2*m.wait, retryFirst), retryMost)
	m.again = time.Now().Add(m.wait)
	if b == nil {
		return
	}
	// The first time can be a short cut of the network. Later ones would only say the same again.
	if m.failed++; m.failed == 2 {
		m.refusal = errorText(fmt.Errorf("The mod was built, but the server did not take it: %w", err))
		m.again = time.Time{}
	}
}

// put sends a build, or the problem if there is none.
func put(ctx context.Context, s savedServer, id, folder, name string, b *build, problem string) error {
	path := "/api/runner/mods/" + url.PathEscape(id)
	var kind string
	var body []byte
	if b != nil {
		query := url.Values{"folder": {folder}, "name": {name}, "api": {strconv.Itoa(b.API)}, "hash": {b.Hash}}
		path += "/build?" + query.Encode()
		kind, body = "text/javascript", b.Code
	} else {
		var err error
		if body, err = json.Marshal(map[string]string{"folder": folder, "name": name, "error": problem}); err != nil {
			return err
		}
		path += "/error"
		kind = "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, wire.UploadTimeout)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPut, path, kind, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return wire.ReadRefusal(res)
	}
	return nil
}

// ask sends a request to the server, with the machine's key.
func ask(ctx context.Context, s savedServer, method, path, kind string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.Address+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Key)
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	res, err := (&http.Client{CheckRedirect: wire.NoRedirect}).Do(req)
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err // without the long address
	}
	return res, err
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
