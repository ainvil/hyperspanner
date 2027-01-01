package runner

import (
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

	"github.com/ainvil/hyperspanner/internal/wire"
)

const helloManifest = `{"name": "Hello", "api": 1, "entry": "index.tsx"}`

// saveMod writes files of a mod, by their paths in its folder.
func saveMod(t *testing.T, folder string, files map[string]string) {
	t.Helper()
	for path, text := range files {
		path = filepath.Join(folder, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
	}
}

// modServer takes the builds and errors, as the real server does.
type modServer struct {
	savedServer
	changed chan struct{}

	mu     sync.Mutex
	mods   []wire.LinkedMod
	code   map[string]string
	got    int           // the requests
	broken bool          // it refuses them all
	full   bool          // it refuses the builds
	slow   chan struct{} // the builds of the first mod wait for this, if there is one
}

// serveMods starts a server with these folders linked, and the part of the runner that builds them.
func serveMods(t *testing.T, folders ...string) *modServer {
	t.Helper()
	return serveModsOn(t, &modServer{}, folders...)
}

func serveModsOn(t *testing.T, s *modServer, folders ...string) *modServer {
	t.Helper()
	s.changed, s.code = make(chan struct{}, 1), map[string]string{}
	for i, folder := range folders {
		s.mods = append(s.mods, wire.LinkedMod{ID: fmt.Sprint(i), Folder: folder})
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.savedServer = savedServer{Address: server.URL, Key: "the-key"}
	go buildMods(t.Context(), s.savedServer, s.changed)
	s.sendList()
	return s
}

func (s *modServer) sendList() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *modServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if s.slow != nil && strings.HasSuffix(r.URL.Path, "/0/build") {
		<-s.slow
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodGet && !s.broken {
		json.NewEncoder(w).Encode(map[string]any{"mods": s.mods})
		return
	}
	if r.Method == http.MethodGet {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	s.got++
	parts := strings.Split(r.URL.Path, "/") // /api/runner/mods/<id>/<build or error>
	var i int
	fmt.Sscan(parts[4], &i)
	m := &s.mods[i]
	q := r.URL.Query()
	var failed struct{ Folder, Name, Error string }
	json.Unmarshal(body, &failed)
	switch {
	case s.broken || r.Header.Get("Authorization") != "Bearer the-key":
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	case parts[5] == "build" && s.full:
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	case parts[5] == "build" && q.Get("folder") == m.Folder:
		m.Hash, m.Error, s.code[m.ID] = q.Get("hash"), "", string(body)
	case parts[5] == "error" && failed.Folder == m.Folder:
		m.Error = failed.Error
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// until waits for a state of the mod.
func (s *modServer) until(t *testing.T, mod int, what string, ok func(m wire.LinkedMod, code string) bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		m, code := s.mods[mod], s.code[fmt.Sprint(mod)]
		s.mu.Unlock()
		if ok(m, code) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("timed out: %s: %+v", what, m)
		}
	}
}

func (s *modServer) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got
}

func TestBuildOfAMod(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	saveMod(t, folder, map[string]string{
		"mod.json":                  helloManifest,
		"style.css":                 ".hello { color: red }",
		"title.ts":                  `export const title: string = "one";`,
		"node_modules/big/index.js": `export const big = "a package";`,
		"index.tsx": `
import { useState } from "react";
import type { Hyperspanner } from "hyperspanner";
import { Card } from "hyperspanner";
import { big } from "big";
import css from "./style.css";
import { title } from "./title.ts";
export default (app: Hyperspanner) => app.addPanel({ id: css, title, Panel: () => <Card>{useState(big)}</Card> });
`})
	name, first, err := buildMod(folder)
	if err != nil || name != "Hello" || first.API != 1 {
		t.Fatalf("the build is %q %+v, with the error %v", name, first, err)
	}
	for _, want := range []string{`from "react"`, `from "react/jsx-runtime"`, `from "hyperspanner"`, ".hello { color: red }", "a package"} {
		if !strings.Contains(string(first.Code), want) {
			t.Errorf("the code lacks %s", want)
		}
	}
	saveMod(t, folder, map[string]string{"mod.json": strings.Replace(helloManifest, "Hello", "Hi", 1)})
	if _, second, err := buildMod(folder); err != nil || second.Hash == first.Hash {
		t.Errorf("another name gives the same hash, or the error %v", err)
	}
	saveMod(t, folder, map[string]string{"title.ts": `export const title: string = ;`})
	name, _, err = buildMod(folder)
	if name != "Hi" || err == nil || !strings.HasPrefix(err.Error(), "Unexpected \";\"\n\n    title.ts:1:29:") {
		t.Errorf("the mod %q has the error %v", name, err)
	}
}

func TestModsWithoutABuildSayWhy(t *testing.T) {
	t.Parallel()
	for manifest, want := range map[string]struct{ name, err string }{
		"":                                {"", "the folder has no mod.json"},
		`{"name": `:                       {"", "mod.json: unexpected end"},
		`{"name": 7}`:                     {"", "mod.json: json: cannot unmarshal number"},
		`{"api": 1, "entry": "index.js"}`: {"", `mod.json has no "name"`},
		`{"name": "two\nlines", "api": 1, "entry": "index.js"}`: {"", `the "name" in mod.json has to have`},
		`{"name": "D", "entry": "index.js"}`:                    {"D", `mod.json has no "api"`},
		`{"name": "E", "api": 1}`:                               {"E", `mod.json has no "entry"`},
		`{"name": "F", "api": 1, "entry": "index.js"}`:          {"F", `Could not resolve "index.js"`},
		`{"name": "G", "api": 2, "entry": "other.js"}`:          {"G", ""}, // the app judges the version
	} {
		folder := t.TempDir()
		saveMod(t, folder, map[string]string{"other.js": "export default () => {}"})
		if manifest != "" {
			saveMod(t, folder, map[string]string{"mod.json": manifest})
		}
		name, b, err := buildMod(folder)
		if name != want.name || (b == nil) != (err != nil) || (err != nil) != (want.err != "") {
			t.Errorf("%s: %q, %v", manifest, name, err)
		} else if err != nil && !strings.HasPrefix(err.Error(), want.err) {
			t.Errorf("%s: the error is %q", manifest, err)
		}
	}
	if _, _, err := buildMod("/none"); err == nil || !strings.Contains(err.Error(), "the folder /none does not exist") {
		t.Errorf("the error is %v", err)
	}
}

func TestModsAreSentAfterASave(t *testing.T) {
	t.Parallel()
	calm, busy, plain := t.TempDir(), t.TempDir(), t.TempDir()
	saveMod(t, calm, map[string]string{"mod.json": helloManifest, "index.tsx": `import "later"; export default () => {}`})
	saveMod(t, busy, map[string]string{"mod.json": helloManifest, "index.tsx": "export default () => {}"})
	var writing sync.WaitGroup
	writing.Go(func() { // as a program that writes a log
		for i := 0; t.Context().Err() == nil; i++ {
			os.WriteFile(filepath.Join(busy, "log"), []byte(strings.Repeat("x", i)), 0o600)
			time.Sleep(20 * time.Millisecond)
		}
	})
	t.Cleanup(writing.Wait)
	s := serveMods(t, calm, busy, plain)
	s.until(t, 0, "the calm mod lacks a package", func(m wire.LinkedMod, _ string) bool {
		return strings.Contains(m.Error, `Could not resolve "later"`) && m.Hash == ""
	})
	s.until(t, 1, "the busy mod is built too", func(m wire.LinkedMod, _ string) bool { return m.Hash != "" })
	s.until(t, 2, "the folder has no mod", func(m wire.LinkedMod, _ string) bool { return m.Error == "the folder has no mod.json" })
	saveMod(t, calm, map[string]string{"node_modules/later/index.js": ""})
	s.until(t, 0, "an installed package mends the build", func(m wire.LinkedMod, _ string) bool { return m.Hash != "" && m.Error == "" })
}

// TestModsReachTheServer saves and breaks a mod in random orders, while the server refuses requests and sends lists.
func TestModsReachTheServer(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	saveMod(t, folder, map[string]string{"mod.json": helloManifest, "index.tsx": "export default () => {}"})
	s := serveMods(t, folder)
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
				saveMod(t, folder, map[string]string{"index.tsx": "export default (" + strings.Repeat(" ", r.IntN(3))})
			case 3:
				saveMod(t, folder, map[string]string{"index.tsx": fmt.Sprintf("export default () => %d;", r.IntN(3))})
			}
			time.Sleep(time.Duration(r.IntN(600)) * time.Millisecond)
		}
		s.mu.Lock()
		s.broken = false
		s.mu.Unlock()
		_, want, err := buildMod(folder)
		s.until(t, 0, fmt.Sprintf("the last save of round %d, with the error %v", round, err), func(m wire.LinkedMod, code string) bool {
			if err != nil {
				return m.Error == errorText(err)
			}
			return m.Error == "" && m.Hash == want.Hash && code == string(want.Code)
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

func TestSlowUploadDoesNotHoldUpOtherMods(t *testing.T) {
	t.Parallel()
	large, small := t.TempDir(), t.TempDir()
	for _, folder := range []string{large, small} {
		saveMod(t, folder, map[string]string{"mod.json": helloManifest, "index.tsx": "export default () => 1"})
	}
	slow := make(chan struct{})
	s := serveModsOn(t, &modServer{slow: slow}, large, small)
	s.until(t, 1, "the small mod comes", func(_ wire.LinkedMod, code string) bool { return code != "" })
	saveMod(t, small, map[string]string{"index.tsx": "export default () => 22"})
	saveMod(t, large, map[string]string{"index.tsx": "export default () => 333"})
	s.until(t, 1, "its saved change too", func(_ wire.LinkedMod, code string) bool { return strings.Contains(code, "22") })
	s.until(t, 0, "the large one is on its way", func(m wire.LinkedMod, _ string) bool { return m.Hash == "" })
	close(slow)
	s.until(t, 0, "its newest build comes", func(_ wire.LinkedMod, code string) bool { return strings.Contains(code, "333") })
}

func TestPersonHearsOfABuildThatTheServerDoesNotTake(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	saveMod(t, folder, map[string]string{"mod.json": helloManifest, "index.tsx": "export default () => 1"})
	s := serveModsOn(t, &modServer{full: true}, folder)
	s.until(t, 0, "the app gets the reason", func(m wire.LinkedMod, _ string) bool {
		return strings.Contains(m.Error, "the server did not take it") && strings.Contains(m.Error, "413") && m.Hash == ""
	})
	s.mu.Lock()
	s.full = false
	s.mu.Unlock()
	s.until(t, 0, "the next try works", func(m wire.LinkedMod, _ string) bool { return m.Error == "" && m.Hash != "" })
}

func TestFolderOfAMod(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saveMod(t, filepath.Join(dir, "mod"), map[string]string{"mod.json": helloManifest})
	if err := os.Symlink("mod", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, way := range []string{"/mod", "/mod/", "/other/../mod", "/link"} {
		if got, err := findFolder(dir + way); got != dir+"/mod" || err != nil {
			t.Errorf("%s is %q, with the error %v", way, got, err)
		}
	}
	for folder, want := range map[string]string{
		"mod":                 "not a full path",
		dir + "/none":         "does not exist",
		dir + "/mod/mod.json": "is not a folder",
	} {
		if _, err := findFolder(folder); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", folder, err)
		}
	}
}
