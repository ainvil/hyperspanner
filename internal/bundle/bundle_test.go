package bundle

import (
	"archive/tar"
	"bytes"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const manifest = `{"name": "Hello", "api": 2, "app": "index.tsx"}`

func save(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	save(t, dir, files)
	return dir
}

func pack(t *testing.T, dir string) *Source {
	t.Helper()
	_, s, err := Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// unpacked builds what another computer gets, after the folder is gone.
func unpacked(t *testing.T, dir string) (*Source, *Build) {
	t.Helper()
	packed := pack(t, dir)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	s, err := Read(packed.Archive())
	if err != nil {
		t.Fatal(err)
	}
	if s.Hash() != packed.Hash() {
		t.Error("the archive has another hash than the source")
	}
	b, err := s.Build()
	if err != nil {
		t.Fatal(err)
	}
	return s, b
}

func TestBuildFromTheArchive(t *testing.T) {
	t.Parallel()
	dir := folder(t, map[string]string{
		"plugin.json": manifest,
		"style.css":   ".hello { color: red }",
		"lib/title.ts": `import { inner } from "inner";
export const title: string = "one" + inner;`,
		"lib/node_modules/inner/index.js": `export const inner = "nested";`,
		"README.md":                       "not in the build",
		".env":                            "TOKEN=secret",
		".git/config":                     "secret",
		"tsconfig.json":                   `{"extends": "/etc/hostname", "compilerOptions": {"jsx": "preserve"}}`,
		"index.tsx": `
import { useState } from "react";
import type { Hyperspanner } from "hyperspanner";
import { Card } from "hyperspanner";
import { exported } from "@scope/exports/deep";
import { main } from "main";
import { sub } from "sub/part";
import { elsewhere } from "stub";
import css from "./style.css";
import { title } from "./lib/title.ts";
export default (app: Hyperspanner) => app.addPanel({ id: css, title, Panel: () => <Card>{useState(exported + main + sub + elsewhere)}</Card> });
`,
		"node_modules/@scope/exports/package.json":           `{"name": "@scope/exports", "exports": {"./deep": {"import": "./esm/x.js"}}}`,
		"node_modules/@scope/exports/esm/x.js":               `export const exported = "by exports";`,
		"node_modules/@scope/exports/unused.js":              `export const unused = 1;`,
		"node_modules/main/package.json":                     `{"main": "dist/main.js", "sideEffects": false}`,
		"node_modules/main/dist/main.js":                     `export { main } from "needed";`,
		"node_modules/main/node_modules/needed/a.js":         `export const main = "by main";`,
		"node_modules/main/node_modules/needed/package.json": `{"module": "a.js"}`,
		"node_modules/sub/package.json":                      `{"main": "index.js"}`,
		"node_modules/sub/part/package.json":                 `{"main": "../dist/part.js"}`,
		"node_modules/sub/dist/part.js":                      `export const sub = "by a folder";`,
		"node_modules/stub/package.json":                     `{"main": "../target/index.js"}`,
		"node_modules/target/index.js":                       `export const elsewhere = "by a stub";`,
		"node_modules/other/index.js":                        `export default "not installed for this";`,
	})
	s, b := unpacked(t, dir)
	for _, want := range []string{`from "react"`, `from "react/jsx-runtime"`, `from "hyperspanner"`, ".hello { color: red }", "nested", "by exports", "by main", "by a folder", "by a stub"} {
		if !strings.Contains(string(b.App), want) {
			t.Errorf("the code lacks %s", want)
		}
	}
	for _, name := range []string{".env", ".git/config", "node_modules/other/index.js", "node_modules/@scope/exports/unused.js"} {
		if _, ok := s.files[name]; ok {
			t.Errorf("the source holds %s", name)
		}
	}
	if _, ok := s.files["README.md"]; !ok {
		t.Error("the source lacks a file of the plugin that the build does not use")
	}
	again, err := s.Build()
	if err != nil || again.Hash != b.Hash || !bytes.Equal(again.App, b.App) {
		t.Errorf("the same source gives another build, or the error %v", err)
	}
}

func TestServerPart(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"plugin.json": `{"name": "Both", "api": 2, "app": "index.tsx", "server": "./server.ts"}`,
		"index.tsx":   `export default () => "the app part"`,
		"server.ts": `import { readFileSync } from "node:fs";
import old from "old";
import type { Program } from "hyperspanner/program";
import * as program from "hyperspanner/program";
export default (() => console.log(readFileSync, old, program)) satisfies Program;`,
		"node_modules/old/package.json": `{"main": "main.js", "browser": "browser.js"}`,
		"node_modules/old/main.js":      `module.exports = require("path").sep + "for Node"`,
		"node_modules/old/browser.js":   `module.exports = "for a browser"`,
	}
	s, both := unpacked(t, folder(t, files))
	for _, want := range []string{"const require =", `from "node:fs"`, `from "hyperspanner/program"`, "for Node"} {
		if !strings.Contains(string(both.Server), want) {
			t.Errorf("the server part lacks %s:\n%s", want, both.Server)
		}
	}
	if app := string(both.App); !strings.Contains(app, "the app part") || strings.Contains(app, "for Node") || strings.Contains(app, "require") {
		t.Errorf("the app part is\n%s", app)
	}
	if _, ok := s.files["node_modules/old/main.js"]; !ok {
		t.Error("the source lacks the package of the server part")
	}

	// A change to one part does not change the other one's hash.
	change := func(name, text string) (*Source, *Build) {
		changed := maps.Clone(files)
		changed[name] = text
		return unpacked(t, folder(t, changed))
	}
	if _, server := change("server.ts", "export default () => {}"); server.Hash != both.Hash || server.ServerHash == both.ServerHash {
		t.Error("the hashes are wrong after a change to the server part")
	}
	before := pack(t, folder(t, files))
	files["server.ts"] = "export default () => {}"
	if before.SameCode(pack(t, folder(t, files))) {
		t.Error("the runner would not notice a change to the server part")
	}
	files["server.ts"] = string(s.files["server.ts"])
	if _, app := change("index.tsx", "export default 1"); app.Hash == both.Hash || app.ServerHash != both.ServerHash {
		t.Error("the hashes are wrong after a change to the app part")
	}
	if _, only := change("plugin.json", `{"name": "One", "api": 2, "server": "server.ts"}`); only.Hash != "" || only.App != nil || only.ServerHash != both.ServerHash {
		t.Error("a plugin without an app part has a build of one")
	}

	// The machine part is built as the server part is.
	files["plugin.json"] = `{"name": "Both", "api": 2, "app": "index.tsx", "server": "server.ts", "machine": "server.ts"}`
	if _, all := unpacked(t, folder(t, files)); all.Hash != both.Hash || all.ServerHash != both.ServerHash || all.MachineHash != all.ServerHash || !bytes.Equal(all.Machine, all.Server) {
		t.Error("the machine part is not built as the same code for the server is")
	}
	if both.MachineHash != "" || both.Machine != nil {
		t.Error("a plugin without a machine part has a build of one")
	}
}

func TestHashes(t *testing.T) {
	t.Parallel()
	files := map[string]string{"plugin.json": manifest, "index.tsx": "export default () => {}", "a": "b"}
	first, build := unpacked(t, folder(t, files))
	for what, change := range map[string]struct {
		files map[string]string
		build bool // the app has to load it again
	}{
		"nothing":        {nil, false},
		"another name":   {map[string]string{"plugin.json": strings.Replace(manifest, "Hello", "Hi", 1)}, true},
		"other code":     {map[string]string{"index.tsx": "export default () => 1"}, true},
		"an unused file": {map[string]string{"notes": ""}, false},
		"moved content":  {map[string]string{"a": "", "ab": "b"}, false},
	} {
		changed := maps.Clone(files)
		maps.Copy(changed, change.files)
		s, b := unpacked(t, folder(t, changed))
		if (s.Hash() != first.Hash()) != (change.files != nil) {
			t.Errorf("%s: the source's hash is wrong", what)
		}
		if (b.Hash != build.Hash) != change.build {
			t.Errorf("%s: the build's hash is wrong", what)
		}
	}
}

// TestOutside checks both ends: Pack, and the build of an archive that Pack has not made.
func TestOutside(t *testing.T) {
	t.Parallel()
	outside := folder(t, map[string]string{"secret.json": `{"token": "the secret"}`, "secret.ts": `export default "the secret"`})
	up := strings.Repeat("../", 30) + strings.TrimPrefix(outside, "/")
	for what, code := range map[string]string{
		"a path with ..":      `import x from "` + up + `/secret.json"; export default x;`,
		"a full path":         `import x from "` + outside + `/secret.json"; export default x;`,
		"a full path as text": `import x from "` + outside + `/secret.json" with { type: "text" }; export default x;`,
		"require":             `export default require("` + outside + `/secret.ts");`,
		"import()":            `export default () => import("` + outside + `/secret.ts");`,
		"a pattern":           "export default (x) => import(`" + up + "/${x}.json`);",
	} {
		files := map[string]string{"plugin.json": manifest, "index.tsx": code}
		want := "is outside of the plugin's folder"
		if what == "a pattern" {
			want = "put together in a way that a plugin cannot use"
		}
		if _, _, err := Pack(folder(t, files)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: packing gives %v", what, err)
		}
		s, err := Read(tarOf(files))
		if err != nil {
			t.Fatal(err)
		}
		if b, err := s.Build(); err == nil {
			t.Errorf("%s: it is built: %s", what, b.App)
		} else if _, ok := err.(*SourceError); !ok || strings.Contains(err.Error(), "the secret") {
			t.Errorf("%s: the error is %v", what, err)
		}
	}

	dir := folder(t, map[string]string{"index.tsx": ""})
	if err := os.Symlink(filepath.Join(folder(t, map[string]string{"plugin.json": manifest}), "plugin.json"), filepath.Join(dir, "plugin.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Pack(dir); err == nil || !strings.Contains(err.Error(), "plugin.json is a link") {
		t.Errorf("a link in place of plugin.json: %v", err)
	}

	// A folder above has a package, as if somebody had installed it in their home folder.
	home := folder(t, map[string]string{
		"node_modules/up/index.js": "export default 1", "hello/plugin.json": manifest, "hello/index.tsx": `import "up"`,
	})
	if _, _, err := Pack(home + "/hello"); err == nil || !strings.Contains(err.Error(), "is outside of") {
		t.Errorf("a package of the folder above: %v", err)
	}

	for what, link := range map[string][2]string{ // from, to
		"a file":              {"x.ts", outside + "/secret.ts"},
		"a folder":            {"x", outside},
		"a file of its own":   {"x.ts", "own.ts"},
		"a package":           {"node_modules/x", outside},
		"a package in pnpm's": {"node_modules/x", ".pnpm/x"},
	} {
		dir := folder(t, map[string]string{
			"plugin.json": manifest, "index.tsx": "export default 1", "own.ts": "",
			"node_modules/.pnpm/x/secret.ts": "",
		})
		if err := os.Symlink(link[1], filepath.Join(dir, link[0])); err != nil {
			t.Fatal(err)
		}
		if _, ok := pack(t, dir).files[link[0]]; ok {
			t.Errorf("%s: the source holds the link", what)
		}
		path := "./x.ts"
		if filepath.Ext(link[0]) == "" {
			path = strings.TrimPrefix("./"+link[0], "./node_modules/") + "/secret.ts"
		}
		save(t, dir, map[string]string{"index.tsx": `import "` + path + `"`})
		if _, _, err := Pack(dir); err == nil || !strings.Contains(err.Error(), link[0]+" is a link") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// TestPatterns has esbuild read no folder outside of the plugin's: it reads all of them before it asks the guard.
func TestPatterns(t *testing.T) {
	t.Parallel()
	for code, ok := range map[string]bool{
		"import(`./lang/${x}.js`)":                       true,
		"import(`./lang/${x.y}/${x}.js`)":                true,
		`require("./lang/" + x + ".js")`:                 true,
		`import("./lang/en.js")`:                         true,
		"import(`./lang/en.js`)":                         true,
		`import(/* a note */ "./lang/en.js")`:            true,
		"require(x)":                                     true,
		`import("other-" + x)`:                           true,
		"import(`https://${x}/../y.js`)":                 true,
		"import(`../${x}.json`)":                         false,
		"import(`./../${x}.json`)":                       false,
		"import(`./lang/../../${x}.json`)":               false,
		"import(`\\x2e\\x2e/${x}.json`)":                 false,
		`import("../" + x)`:                              false,
		`import("." + "./" + x)`:                         false,
		`import("./" + "../" + x)`:                       false,
		`import("./." + "./" + x)`:                       false,
		`import(("../" + x))`:                            false,
		`import(/* a note */ "../" + x)`:                 false,
		"import(// a note\n \"../\" + x)":                false,
		`import("" + "../" + x)`:                         false,
		"import(`${\"\"}../${x}`)":                       false,
		"import(`${\"../\"}${x}`)":                       false,
		"import(`./${`../`}${x}`)":                       false,
		"import(`./${E.Up}${x}`)":                        false,
		"import(`${E.Up}${x}`)":                          false,
		"import(E.Up + x)":                               false,
		`import("./" + E.Up + x)`:                        false,
		`require("../" + x)`:                             false,
		"requ\\u0069re(`../${x}`)":                       false,
		"import(`../${x}.json`, {with: {type: 'json'}})": false,
	} {
		files := map[string]string{
			"plugin.json": manifest, "lang/en.js": "export default 1", "lang/a/b.js": "",
			"index.tsx": "enum E { Up = '../' }\nexport default (x: any) => " + code,
		}
		dir := folder(t, files)
		// Esbuild would name this file if it read the folder above.
		save(t, filepath.Dir(dir), map[string]string{"found.json": "1"})
		_, _, err := Pack(dir)
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "put together in a way that a plugin cannot use") {
			t.Errorf("%s: %v", code, err)
		}
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]struct{ name, err string }{
		"":                              {"", "the folder has no plugin.json"},
		`{"name": `:                     {"", "plugin.json: unexpected end"},
		`{"name": 7}`:                   {"", `the "name" in plugin.json: json: cannot unmarshal number`},
		`{"api": 2, "app": "other.js"}`: {"", `plugin.json has no "name"`},
		`{"name": "two\nlines", "api": 2, "app": "other.js"}`:             {"", `the "name" in plugin.json has to have`},
		`{"name": "D", "app": "other.js"}`:                                {"D", `the "api" in plugin.json has to be 2`},
		`{"name": "E", "api": 1, "app": "other.js"}`:                      {"E", `the "api" in plugin.json has to be 2`},
		`{"name": "F", "api": 2}`:                                         {"F", `plugin.json names no part`},
		`{"name": "G", "api": 2, "app": "index.js"}`:                      {"G", `Could not resolve "./index.js"`},
		`{"name": "H", "api": 2, "app": "other.js", "agent": "../s"}`:     {"H", `the "agent" in plugin.json has to be the path of a folder`},
		`{"name": "S", "api": 2, "server": "../s.ts"}`:                    {"S", `the "server" in plugin.json has to be the path`},
		`{"name": "I", "api": 2, "entry": "other.js"}`:                    {"I", `plugin.json has a field "entry", which`},
		`{"name": "J", "api": 2, "app": "../x.js"}`:                       {"J", `the "app" in plugin.json has to be the path`},
		`{"name": "K", "api": 2, "app": "*.js"}`:                          {"K", `the "app" in plugin.json has to be the path`},
		`{"name": "L", "api": 2, "app": "./other.js", "description": ""}`: {"L", ""},
	} {
		files := map[string]string{"other.js": "export default () => {}"}
		if text != "" {
			files["plugin.json"] = text
		}
		name, s, err := Pack(folder(t, files))
		if name != want.name || (s == nil) != (err != nil) || (err != nil) != (want.err != "") {
			t.Errorf("%s: %q, %v", text, name, err)
		} else if err != nil && !strings.HasPrefix(err.Error(), want.err) {
			t.Errorf("%s: the error is %q", text, err)
		}
	}
	for code, want := range map[string]string{
		"export const title: string = ;": "Unexpected \";\"\n\n    index.tsx:1:29:",
		`import "native"`:                "node_modules/native/x.node is native code, which a plugin cannot use",
		`import "./.env.ts"`:             "the name of .env.ts begins with a dot",
		`import "fs"`:                    `Could not resolve "fs"`,
	} {
		_, _, err := Pack(folder(t, map[string]string{
			"plugin.json": manifest, "index.tsx": code, ".env.ts": "",
			"node_modules/native/index.js": `module.exports = require("./x.node")`, "node_modules/native/x.node": "ELF",
		}))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", code, err)
		}
	}
	_, _, err := Pack(folder(t, map[string]string{"mod.json": "{}"}))
	if err == nil || !strings.Contains(err.Error(), "needs a plugin.json") {
		t.Errorf("a mod gives %v", err)
	}
}

func TestLargeSource(t *testing.T) {
	t.Parallel()
	dir := folder(t, map[string]string{"plugin.json": manifest, "index.tsx": "export default 1", "log": ""})
	for size, want := range map[int64]bool{MaxBytes - 10<<10: true, MaxBytes - 1: false, 1 << 40: false} {
		if err := os.Truncate(filepath.Join(dir, "log"), size); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Pack(dir); (err == nil) != want || err != nil && !strings.Contains(err.Error(), "more than 16 MiB") {
			t.Errorf("with %d bytes: %v", size, err)
		}
	}
}

func tarOf(files map[string]string) []byte {
	s := Source{files: map[string][]byte{}}
	for name, text := range files {
		s.files[name] = []byte(text)
	}
	return s.Archive()
}

func TestBadArchives(t *testing.T) {
	t.Parallel()
	entry := func(h tar.Header, text string) []byte {
		var out bytes.Buffer
		w := tar.NewWriter(&out)
		for name, text := range map[string]string{"plugin.json": manifest, "index.tsx": ""} {
			w.WriteHeader(&tar.Header{Name: name, Size: int64(len(text))})
			fmt.Fprint(w, text)
		}
		h.Size = int64(len(text))
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(w, text)
		w.Close()
		return out.Bytes()
	}
	for what, archive := range map[string][]byte{
		"..":              entry(tar.Header{Name: "../x"}, ""),
		".. inside":       entry(tar.Header{Name: "a/../../x"}, ""),
		"a full path":     entry(tar.Header{Name: "/x"}, ""),
		"a link":          entry(tar.Header{Name: "x", Typeflag: tar.TypeSymlink, Linkname: "/etc"}, ""),
		"a hard link":     entry(tar.Header{Name: "x", Typeflag: tar.TypeLink, Linkname: "index.tsx"}, ""),
		"a long name":     entry(tar.Header{Name: strings.Repeat("a/", 400_000) + "a"}, ""),
		"a folder":        entry(tar.Header{Name: "x/", Typeflag: tar.TypeDir}, ""),
		"twice":           entry(tar.Header{Name: "index.tsx"}, ""),
		"file and folder": entry(tar.Header{Name: "index.tsx/x"}, ""),
		"no manifest":     tarOf(map[string]string{"index.tsx": ""}),
		"no tar":          []byte(strings.Repeat("x", 2000)),
		"cut":             entry(tar.Header{Name: "x"}, strings.Repeat("x", 5000))[:3000],
		"too long":        make([]byte, MaxBytes+1),
	} {
		if _, err := Read(archive); err == nil {
			t.Errorf("%s: it is taken", what)
		}
	}
}

// TestAnyTree packs random folders, whose files import each other, and compares the source with what was saved.
func TestAnyTree(t *testing.T) {
	t.Parallel()
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	parts := []string{"a", "b", ".c", "node_modules", "ü", "@d", strings.Repeat("long", 30)}
	for range 60 {
		files := map[string]string{"plugin.json": manifest}
		var imports []string
		want := map[string]bool{"plugin.json": true, "index.tsx": true}
		for i := range r.IntN(12) {
			dir := ""
			for range r.IntN(4) {
				dir += parts[r.IntN(len(parts))] + "/"
			}
			name := fmt.Sprintf("%sf%d.ts", dir, i)
			files[name] = fmt.Sprintf("export const n%d = %d", i, r.IntN(100))
			inPackages := strings.Contains("/"+name, "/node_modules/")
			before, _, _ := strings.Cut("/"+name, "/node_modules/")
			hidden := strings.Contains(before, "/.")
			used := !hidden && r.IntN(2) == 0
			if used {
				imports = append(imports, fmt.Sprintf("export * from %q;", "./"+name))
			}
			if used || !hidden && !inPackages {
				want[name] = true
			}
		}
		files["index.tsx"] = strings.Join(imports, "\n")
		s, _ := unpacked(t, folder(t, files))
		if got := slices.Sorted(maps.Keys(s.files)); !slices.Equal(got, slices.Sorted(maps.Keys(want))) {
			t.Fatalf("the source holds %q, and not %q", got, slices.Sorted(maps.Keys(want)))
		}
		for name, text := range s.files {
			if string(text) != files[name] {
				t.Fatalf("%s has changed", name)
			}
		}
	}
}
