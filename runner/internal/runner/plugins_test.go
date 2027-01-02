package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

const helloManifest = `{"name": "Hello", "api": 2, "app": "index.tsx"}`

// savePlugin writes files of a plugin, by their paths in its folder.
func savePlugin(t *testing.T, folder string, files map[string]string) {
	t.Helper()
	for path, text := range files {
		path = filepath.Join(folder, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
	}
}

// pluginServer takes the sources and errors, as the real server does.
type pluginServer struct {
	savedServer
	changed chan struct{}

	mu      sync.Mutex
	plugins []wire.LinkedPlugin
	code    map[string]string
	got     int           // the requests
	broken  bool          // it refuses them all
	full    bool          // it refuses the sources
	bad     string        // why it cannot build them
	slow    chan struct{} // the sources of the first plugin wait for this, if there is one
}

// servePlugins starts a server with these folders linked, and the part of the runner that sends their sources.
func servePlugins(t *testing.T, folders ...string) *pluginServer {
	t.Helper()
	return servePluginsOn(t, &pluginServer{}, folders...)
}

func servePluginsOn(t *testing.T, s *pluginServer, folders ...string) *pluginServer {
	t.Helper()
	s.changed, s.code = make(chan struct{}, 1), map[string]string{}
	for i, folder := range folders {
		s.plugins = append(s.plugins, wire.LinkedPlugin{ID: fmt.Sprint(i), Folder: folder})
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.savedServer = savedServer{Address: server.URL, Key: "the-key"}
	go sendPlugins(t.Context(), s.savedServer, s.changed)
	s.sendList()
	return s
}

func (s *pluginServer) sendList() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *pluginServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if s.slow != nil && strings.HasSuffix(r.URL.Path, "/0/source") {
		<-s.slow
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodGet && !s.broken {
		json.NewEncoder(w).Encode(map[string]any{"plugins": s.plugins})
		return
	}
	if r.Method == http.MethodGet {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	s.got++
	parts := strings.Split(r.URL.Path, "/") // /api/runner/plugins/<id>/<source or error>
	var i int
	fmt.Sscan(parts[4], &i)
	m := &s.plugins[i]
	q := r.URL.Query()
	var failed struct{ Folder, Name, Error string }
	json.Unmarshal(body, &failed)
	switch {
	case s.broken || r.Header.Get("Authorization") != "Bearer the-key":
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	case parts[5] == "source" && s.bad != "":
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(wire.Refusal{Code: wire.BadSource, Text: s.bad})
		return
	case parts[5] == "source" && s.full:
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	case parts[5] == "source" && q.Get("folder") == m.Folder:
		source, err := bundle.Read(body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b, err := source.Build()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		m.Source, m.Error, s.code[m.ID] = source.Hash(), "", string(b.App)
	case parts[5] == "error" && failed.Folder == m.Folder:
		m.Error = failed.Error
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// until waits for a state of the plugin.
func (s *pluginServer) until(t *testing.T, plugin int, what string, ok func(m wire.LinkedPlugin, code string) bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		m, code := s.plugins[plugin], s.code[fmt.Sprint(plugin)]
		s.mu.Unlock()
		if ok(m, code) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timed out: %s: %+v", what, m)
		}
	}
}

func (s *pluginServer) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got
}

func TestPluginsAreSentAfterASave(t *testing.T) {
	t.Parallel()
	calm, busy, plain := t.TempDir(), t.TempDir(), t.TempDir()
	savePlugin(t, calm, map[string]string{"plugin.json": helloManifest, "index.tsx": `import "later"; export default () => {}`})
	savePlugin(t, busy, map[string]string{"plugin.json": helloManifest, "index.tsx": "export default () => {}"})
	var writing sync.WaitGroup
	ctx, stop := context.WithCancel(t.Context())
	writing.Go(func() { // as a program that writes a log
		for i := 0; ctx.Err() == nil; i++ {
			os.WriteFile(filepath.Join(busy, "log"), []byte(strings.Repeat("x", i)), 0o600)
			time.Sleep(20 * time.Millisecond)
		}
	})
	t.Cleanup(writing.Wait)
	s := servePlugins(t, calm, busy, plain)
	s.until(t, 0, "the calm plugin lacks a package", func(m wire.LinkedPlugin, _ string) bool {
		return strings.Contains(m.Error, `Could not resolve "later"`) && m.Source == ""
	})
	s.until(t, 1, "the busy plugin is built too", func(m wire.LinkedPlugin, _ string) bool { return m.Source != "" })
	s.until(t, 2, "the folder has no plugin", func(m wire.LinkedPlugin, _ string) bool { return m.Error == "the folder has no plugin.json" })
	savePlugin(t, busy, map[string]string{"index.tsx": "export default () => 22"})
	s.until(t, 1, "a save of the busy plugin comes", func(_ wire.LinkedPlugin, code string) bool { return strings.Contains(code, "22") })
	stop()
	s.until(t, 1, "the log comes once it rests", func(m wire.LinkedPlugin, _ string) bool {
		_, want, err := pack(busy)
		return err == nil && m.Source == want.hash
	})
	savePlugin(t, calm, map[string]string{"node_modules/later/index.js": ""})
	s.until(t, 0, "an installed package mends the build", func(m wire.LinkedPlugin, _ string) bool { return m.Source != "" && m.Error == "" })
}

// TestLogAloneIsNotSent looks at the folder itself, with a write before each look. The runner would look by the clock,
// and on a busy machine two of its looks can have no write between them: the log then rests, and the runner sends it.
func TestLogAloneIsNotSent(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	savePlugin(t, folder, map[string]string{"plugin.json": helloManifest, "index.tsx": "export default () => {}"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(server.Close)
	p := &plugin{LinkedPlugin: wire.LinkedPlugin{ID: "0", Folder: folder}}
	sent, requests := make(chan func()), 0
	for i := range 4 * (maxLooks + 1) { // the runner packs such a folder at every ninth look
		write(t, filepath.Join(folder, "log"), strings.Repeat("x", i))
		p.refresh()
		p.send(t.Context(), savedServer{Address: server.URL, Key: "the-key"}, sent)
		if p.sending {
			(<-sent)()
			requests++
		}
	}
	if requests != 1 || p.Source == "" {
		t.Errorf("the runner sent %d requests, and the server has the source %q", requests, p.Source)
	}
}

// TestPluginsReachTheServer saves and breaks a plugin in random orders, while the server refuses requests and sends lists.
func TestPluginsReachTheServer(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	savePlugin(t, folder, map[string]string{"plugin.json": helloManifest, "index.tsx": "export default () => {}"})
	s := servePlugins(t, folder)
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for round := range 8 {
		for range 1 + r.IntN(4) {
			switch r.IntN(4) {
			case 0:
				s.mu.Lock()
				s.broken = !s.broken
				s.mu.Unlock()
			case 1:
				s.sendList()
			case 2:
				savePlugin(t, folder, map[string]string{"index.tsx": "export default (" + strings.Repeat(" ", r.IntN(3))})
			case 3:
				savePlugin(t, folder, map[string]string{"index.tsx": fmt.Sprintf("export default () => %d;", r.IntN(3))})
			}
			time.Sleep(time.Duration(r.IntN(600)) * time.Millisecond)
		}
		s.mu.Lock()
		s.broken = false
		s.mu.Unlock()
		_, want, err := pack(folder)
		s.until(t, 0, fmt.Sprintf("the last save of round %d, with the error %v", round, err), func(m wire.LinkedPlugin, code string) bool {
			if err != nil {
				return m.Error == wire.ErrorText(err)
			}
			return m.Error == "" && m.Source == want.hash && code != ""
		})
	}
	// The server has all, so nothing more comes, also after a list.
	time.Sleep(time.Second) // a build from before the last save can still be on its way
	before := s.requests()
	s.sendList()
	time.Sleep(time.Second)
	if got := s.requests(); got != before {
		t.Errorf("the runner sent %d more requests", got-before)
	}
}

func TestSlowUploadDoesNotHoldUpOtherPlugins(t *testing.T) {
	t.Parallel()
	large, small := t.TempDir(), t.TempDir()
	for _, folder := range []string{large, small} {
		savePlugin(t, folder, map[string]string{"plugin.json": helloManifest, "index.tsx": "export default () => 1"})
	}
	slow := make(chan struct{})
	s := servePluginsOn(t, &pluginServer{slow: slow}, large, small)
	s.until(t, 1, "the small plugin comes", func(_ wire.LinkedPlugin, code string) bool { return code != "" })
	savePlugin(t, small, map[string]string{"index.tsx": "export default () => 22"})
	savePlugin(t, large, map[string]string{"index.tsx": "export default () => 333"})
	s.until(t, 1, "its saved change too", func(_ wire.LinkedPlugin, code string) bool { return strings.Contains(code, "22") })
	s.until(t, 0, "the large one is on its way", func(m wire.LinkedPlugin, _ string) bool { return m.Source == "" })
	close(slow)
	s.until(t, 0, "its newest build comes", func(_ wire.LinkedPlugin, code string) bool { return strings.Contains(code, "333") })
}

func TestPersonHearsOfASourceThatTheServerDoesNotTake(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	savePlugin(t, folder, map[string]string{"plugin.json": helloManifest, "index.tsx": "export default () => 1"})
	s := servePluginsOn(t, &pluginServer{full: true}, folder)
	s.until(t, 0, "the app gets the reason", func(m wire.LinkedPlugin, _ string) bool {
		return strings.Contains(m.Error, "server did not take the source") && strings.Contains(m.Error, "413") && m.Source == ""
	})
	s.mu.Lock()
	s.full = false
	s.mu.Unlock()
	s.until(t, 0, "the next try works", func(m wire.LinkedPlugin, _ string) bool { return m.Error == "" && m.Source != "" })
}

func TestSourceThatTheServerCannotBuild(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	savePlugin(t, folder, map[string]string{"plugin.json": helloManifest, "index.tsx": "export default () => 1"})
	s := servePluginsOn(t, &pluginServer{bad: "line 1\nit does not work here"}, folder)
	s.until(t, 0, "the app gets the reason", func(m wire.LinkedPlugin, _ string) bool { return m.Error == "line 1\nit does not work here" })
	s.sendList()
	time.Sleep(time.Second)
	if got := s.requests(); got != 2 { // the source and the reason
		t.Errorf("the runner sent %d requests", got)
	}
	s.mu.Lock()
	s.bad = ""
	s.mu.Unlock()
	savePlugin(t, folder, map[string]string{"index.tsx": "export default () => 22"})
	s.until(t, 0, "the next save works", func(m wire.LinkedPlugin, code string) bool { return m.Error == "" && strings.Contains(code, "22") })
}

func TestFolderOfAPlugin(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	savePlugin(t, filepath.Join(dir, "plugin"), map[string]string{"plugin.json": helloManifest})
	if err := os.Symlink("plugin", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, way := range []string{"/plugin", "/plugin/", "/other/../plugin", "/link"} {
		if got, err := findFolder(dir + way); got != dir+"/plugin" || err != nil {
			t.Errorf("%s is %q, with the error %v", way, got, err)
		}
	}
	for folder, want := range map[string]string{
		"plugin":                    "not a full path",
		dir + "/none":               "does not exist",
		dir + "/plugin/plugin.json": "is not a folder",
	} {
		if _, err := findFolder(folder); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", folder, err)
		}
	}
}
