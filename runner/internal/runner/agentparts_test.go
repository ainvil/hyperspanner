package runner

import (
	"archive/tar"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The whole way from a plugin to pi is in a test of the server (TestPartsForAgents).
func TestAgentPartsOnDisk(t *testing.T) {
	r := &Runner{Config: Config{StateDir: t.TempDir()}}
	folder := filepath.Join(r.StateDir, agentPartsFolder("one"))
	var mu sync.Mutex
	parts := map[string]string{} // the text of each plugin's only file, which is its hash too
	listed := func() {}          // runs after each list
	broken := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.Split(strings.TrimPrefix(q.URL.Path, "/api/runner/agent-parts"), "/")
		if broken || q.Header.Get("Authorization") != "Bearer the-key" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if len(path) == 1 {
			list := []wire.Part{}
			for _, id := range slices.Sorted(maps.Keys(parts)) {
				list = append(list, wire.Part{ID: id, Hash: parts[id]})
			}
			json.NewEncoder(w).Encode(map[string]any{"parts": list})
			listed()
			return
		}
		if text, ok := parts[path[1]]; !ok || text != path[2] {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		out := tar.NewWriter(w)
		out.WriteHeader(&tar.Header{Name: "skills/x/SKILL.md", Size: int64(len(path[2]))})
		io.WriteString(out, path[2])
		out.Close()
	}))
	defer server.Close()
	change := func(do func()) {
		mu.Lock()
		defer mu.Unlock()
		do()
	}
	has := func(what string, fails bool, want map[string]string) {
		t.Helper()
		if err := r.replaceAgentParts(t.Context(), folder); (err != nil) != fails {
			t.Errorf("%s: the error is %v", what, err)
		}
		got := map[string]string{}
		entries, _ := os.ReadDir(folder)
		for _, e := range entries {
			got[e.Name()] = read(t, filepath.Join(folder, e.Name(), "skills", "x", "SKILL.md"))
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: the folder has %v, and not %v", what, got, want)
		}
		if exists(folder + ".new") {
			t.Errorf("%s: the folder of a new version is left", what)
		}
	}

	has("without a server", false, map[string]string{})
	joined, _ := json.Marshal(savedServer{Address: server.URL, Key: "the-key"})
	write(t, r.serverPath(), string(joined))
	has("no part", false, map[string]string{})
	change(func() { parts["a"], parts["b"] = "a1", "b1" })
	has("two parts", false, map[string]string{"a": "a1", "b": "b1"})
	change(func() { parts["a"] = "a2"; delete(parts, "b") })
	has("another version", false, map[string]string{"a": "a2"})

	// A plugin changes after the list, and another one goes.
	change(func() {
		parts["b"], parts["c"] = "b1", "c1"
		listed = func() { parts["b"] = "b2"; delete(parts, "c") }
	})
	has("a change meanwhile", false, map[string]string{"a": "a2", "b": "b2"})

	change(func() { broken = true })
	has("the server is out of reach", true, map[string]string{"a": "a2", "b": "b2"})
	check := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	check(os.Remove(r.serverPath()))
	has("the machine has left its server", false, map[string]string{})
}
