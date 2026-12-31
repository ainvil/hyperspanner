package runner

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const helloManifest = `{"name": "Hello", "api": 1, "entry": "index.tsx"}`

func (s *service) writeMod(path, text string) {
	s.t.Helper()
	path = filepath.Join(s.home, ".config/hyperspanner/mods", path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.t.Fatal(err)
	}
	write(s.t, path, text)
}

// mods returns the newest list of mods, or nil if none has come.
func (a *app) mods() []modEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range slices.Backward(a.own) {
		if r["t"] == "mods" {
			b, _ := json.Marshal(r["mods"])
			list := []modEntry{}
			json.Unmarshal(b, &list)
			return list
		}
	}
	return nil
}

func (a *app) modsAre(what string, ok func([]modEntry) bool) []modEntry {
	a.s.t.Helper()
	var list []modEntry
	defer func() {
		if a.s.t.Failed() {
			a.s.t.Logf("the mods: %+v", list)
		}
	}()
	a.s.eventually(what, func() bool {
		list = a.mods()
		return list != nil && ok(list)
	})
	return list
}

// code reads a mod's code in pieces, and fails with the runner's error.
func (a *app) code(mod, hash string) (code string, pieces int, err string) {
	a.s.t.Helper()
	for {
		a.ids++
		id := a.ids
		a.send(map[string]any{"rec": map[string]any{
			"t": "req", "id": id, "op": "mod_code", "mod": mod, "hash": hash, "offset": len(code),
		}})
		res := a.find("mod_code is answered", func(r map[string]any) bool { return r["t"] == "res" && r["id"] == float64(id) })
		if res["ok"] != true {
			return "", pieces, res["error"].(string)
		}
		data := res["data"].(map[string]any)
		piece, _ := base64.StdEncoding.DecodeString(data["code"].(string))
		code += string(piece)
		pieces++
		if len(code) >= int(data["bytes"].(float64)) {
			return code, pieces, ""
		}
	}
}

func TestModsAreBuiltOnSave(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.modsAre("an empty list", func(l []modEntry) bool { return len(l) == 0 })

	s.writeMod("hello/mod.json", helloManifest)
	s.writeMod("hello/style.css", ".hello { color: red }")
	s.writeMod("hello/title.ts", `export const title: string = "one";`)
	s.writeMod("hello/node_modules/big/index.js", `export const big = "`+strings.Repeat("x", 600_000)+`";`)
	s.writeMod("hello/index.tsx", `
import { useState } from "react";
import type { Hyperspanner } from "hyperspanner";
import { Card } from "hyperspanner";
import { big } from "big";
import css from "./style.css";
import { title } from "./title.ts";
export default (app: Hyperspanner) => app.addPanel({ id: css, title, Panel: () => <Card>{useState(big)}</Card> });
`)
	first := a.modsAre("the mod is built", func(l []modEntry) bool { return len(l) == 1 && l[0].Hash != nil })[0]
	if first.ID != "hello" || first.Name != "Hello" || first.API != 1 || first.Error != nil {
		t.Errorf("the mod's entry is %+v", first)
	}
	code, pieces, err := a.code("hello", *first.Hash)
	if err != "" || pieces != 3 {
		t.Errorf("the code came in %d pieces, with the error %q", pieces, err)
	}
	for _, want := range []string{`from "react"`, `from "react/jsx-runtime"`, `from "hyperspanner"`, ".hello { color: red }", `x"`} {
		if !strings.Contains(code, want) {
			t.Errorf("the code lacks %s", want)
		}
	}

	saved := time.Now()
	s.writeMod("hello/title.ts", `export const title: string = "two";`)
	second := a.modsAre("the change is built", func(l []modEntry) bool { return *l[0].Hash != *first.Hash })[0]
	if took := time.Since(saved); took > 1500*time.Millisecond {
		t.Errorf("the change took %v", took)
	}
	if _, _, err := a.code("hello", *first.Hash); err == "" {
		t.Error("the runner still has the first build")
	}

	// A broken mod keeps its last build, also for a runner that starts later.
	s.writeMod("hello/title.ts", `export const title: string = ;`)
	broken := func(l []modEntry) bool {
		return len(l) == 1 && l[0].Error != nil && l[0].Hash != nil && *l[0].Hash == *second.Hash
	}
	e := a.modsAre("the error comes", broken)[0]
	if !strings.HasPrefix(*e.Error, "Unexpected \";\"\n\n    title.ts:1:29:") {
		t.Errorf("the error is %q", *e.Error)
	}
	s.stop()
	s.start()
	b := s.connect()
	// An app that has lost its connection asks on, before this runner has looked at the mods.
	if _, _, err := b.code("hello", *second.Hash); err != "" {
		t.Errorf("the next runner has no code at once: %q", err)
	}
	b.modsAre("the error comes from the next runner", broken)
	if code, _, err := b.code("hello", *second.Hash); err != "" || !strings.Contains(code, `"two"`) {
		t.Errorf("the next runner has no code of the last build: %q", err)
	}

	s.writeMod("hello/title.ts", `export const title: string = "two";`)
	b.modsAre("the mod works again", func(l []modEntry) bool { return l[0].Error == nil && *l[0].Hash == *second.Hash })

	s.writeMod("hello/mod.json", `{"name": `)
	e = b.modsAre("the manifest is broken", broken)[0]
	if e.Name != "Hello" {
		t.Errorf("the broken mod's name is %q", e.Name)
	}

	if err := os.RemoveAll(filepath.Join(s.home, ".config/hyperspanner/mods/hello")); err != nil {
		t.Fatal(err)
	}
	b.modsAre("the mod is gone", func(l []modEntry) bool { return len(l) == 0 })
	if left, _ := os.ReadDir(filepath.Join(s.StateDir, "mods")); len(left) > 0 {
		t.Errorf("the build of a removed mod is still there: %v", left)
	}
}

func TestModsThatChangeWithoutRest(t *testing.T) {
	s := newService(t)
	s.writeMod("calm/mod.json", helloManifest)
	s.writeMod("calm/index.tsx", `import "later"; export default () => {}`)
	s.writeMod("busy/mod.json", helloManifest)
	s.writeMod("busy/index.tsx", "export default () => {}")
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				os.WriteFile(filepath.Join(s.home, ".config/hyperspanner/mods/busy/log"), []byte(strings.Repeat("x", i)), 0o600)
			}
		}
	}()
	defer func() { close(done); <-stopped }()
	a := s.connect()
	a.modsAre("the busy mod is built too", func(l []modEntry) bool {
		return len(l) == 2 && l[0].Hash != nil && l[1].Error != nil
	})
	s.writeMod("calm/node_modules/later/index.js", "")
	a.modsAre("an installed package mends the build", func(l []modEntry) bool { return l[1].Error == nil && l[1].Hash != nil })
}

func TestModsWithoutABuildSayWhy(t *testing.T) {
	s := newService(t)
	s.writeMod("a/index.js", "")
	s.writeMod("b/mod.json", `{"name": 7}`)
	s.writeMod("c/mod.json", `{"api": 1, "entry": "index.js"}`)
	s.writeMod("d/mod.json", `{"name": "D", "entry": "index.js"}`)
	s.writeMod("e/mod.json", `{"name": "E", "api": 1}`)
	s.writeMod("f/mod.json", `{"name": "F", "api": 1, "entry": "index.js"}`)
	s.writeMod(".hidden/mod.json", "")
	s.writeMod("README.md", "")
	// Another version of the API is the app's to judge.
	s.writeMod("g/mod.json", `{"name": "G", "api": 2, "entry": "index.js"}`)
	s.writeMod("g/index.js", "export default () => {}")
	// The person can keep a mod elsewhere.
	elsewhere := s.folder("elsewhere")
	write(t, filepath.Join(elsewhere, "mod.json"), helloManifest)
	write(t, filepath.Join(elsewhere, "index.tsx"), "export default () => {}")
	if err := os.Symlink(elsewhere, filepath.Join(s.home, ".config/hyperspanner/mods/h")); err != nil {
		t.Fatal(err)
	}

	list := s.connect().modsAre("the list", func([]modEntry) bool { return true })
	want := []struct{ id, name, err string }{
		{"a", "a", "the folder has no mod.json"},
		{"b", "b", "mod.json: json: cannot unmarshal number"},
		{"c", "c", `mod.json has no "name"`},
		{"d", "D", `mod.json has no "api"`},
		{"e", "E", `mod.json has no "entry"`},
		{"f", "F", `Could not resolve "index.js"`},
		{"g", "G", ""},
		{"h", "Hello", ""},
	}
	if len(list) != len(want) {
		t.Fatalf("the mods are %+v", list)
	}
	for i, w := range want {
		e := list[i]
		if e.ID != w.id || e.Name != w.name || (e.Hash != nil) != (w.err == "") || (e.Error != nil) != (w.err != "") {
			t.Errorf("%s is %+v", w.id, e)
		} else if e.Error != nil && !strings.HasPrefix(*e.Error, w.err) {
			t.Errorf("the error of %s is %q, not %q", w.id, *e.Error, w.err)
		}
	}
}
