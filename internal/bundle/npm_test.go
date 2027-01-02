package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeRegistry is an npm registry with these archives, by their paths. It notes what was fetched.
type fakeRegistry struct {
	address  *url.URL
	archives map[string][]byte

	mu      sync.Mutex
	fetched []string
}

func newRegistry(t *testing.T) *fakeRegistry {
	r := &fakeRegistry{archives: map[string][]byte{}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.fetched = append(r.fetched, q.URL.Path)
		if archive, ok := r.archives[q.URL.Path]; ok {
			w.Write(archive)
		} else if q.URL.Path == "/npm/moved/-/moved-1.0.0.tgz" {
			http.Redirect(w, q, "/npm/one/-/one-1.0.0.tgz", http.StatusFound)
		} else {
			http.NotFound(w, q)
		}
	}))
	t.Cleanup(s.Close)
	r.address, _ = url.Parse(s.URL + "/npm")
	return r
}

// add publishes a package in version 1.0.0, and returns its entry for a lock file.
func (r *fakeRegistry) add(name string, files map[string]string) map[string]any {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	w := tar.NewWriter(z)
	for _, file := range slices.Sorted(maps.Keys(files)) {
		w.WriteHeader(&tar.Header{Name: "package/" + file, Size: int64(len(files[file])), Mode: 0o644})
		w.Write([]byte(files[file]))
	}
	w.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "package/link.js", Linkname: "/etc/hostname"})
	w.Close()
	z.Close()
	sum := sha512.Sum512(out.Bytes())
	r.archives["/npm/"+name+"/-/"+name[strings.LastIndex(name, "/")+1:]+"-1.0.0.tgz"] = out.Bytes()
	return map[string]any{
		"version": "1.0.0", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
		"resolved": "http://evil.example/" + name, "hasInstallScript": true,
	}
}

func lockOf(packages map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"lockfileVersion": 3, "packages": packages})
	return b
}

func buildWith(t *testing.T, r *fakeRegistry, code string, lock []byte) (string, error) {
	t.Helper()
	files := map[string][]byte{"plugin.json": []byte(manifest), "index.tsx": []byte(code)}
	if lock != nil {
		files["package-lock.json"] = lock
	}
	s, err := New(files)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.BuildWithPackages(t.Context(), r.address)
	if err != nil {
		return "", err
	}
	return string(b.App), nil
}

func TestPackagesFromTheRegistry(t *testing.T) {
	t.Parallel()
	r := newRegistry(t)
	lock := lockOf(map[string]any{
		"":                 map[string]any{"name": "plugin"},
		"node_modules/one": r.add("one", map[string]string{"index.js": `export { two as one } from "two/lib/two.js"; export { deep } from "@scope/deep";`}),
		// The nearest one counts, as on a machine.
		"node_modules/two":                                     r.add("unused-two", map[string]string{"lib/two.js": `export const two = "the wrong two";`}),
		"node_modules/one/node_modules/two":                    r.add("two", map[string]string{"lib/two.js": `import { inner } from "inner"; export const two = "the right two" + inner;`, "node_modules/inner/index.js": `export const inner = "bundled";`}),
		"node_modules/one/node_modules/two/node_modules/inner": map[string]any{"version": "1.0.0", "inBundle": true},
		"node_modules/@scope/deep":                             r.add("@scope/deep", map[string]string{"package.json": `{"main": "./src/main.js", "scripts": {"install": "exit 1"}}`, "src/main.js": `export const deep = "scoped";`}),
		"node_modules/alias": func() any {
			p := r.add("real", map[string]string{"index.js": `export default "by another name";`})
			p["name"] = "real"
			return p
		}(),
		"node_modules/typescript": r.add("typescript", map[string]string{"index.js": ""}),
		"node_modules/react":      r.add("react", map[string]string{"index.js": ""}),
	})
	code := `import { one, deep } from "one"; import alias from "alias"; import { useState } from "react"; export default () => <p>{one + deep + alias + useState()}</p>;`
	built, err := buildWith(t, r, code, lock)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"the right two", "bundled", "scoped", "by another name", `from "react"`} {
		if !strings.Contains(built, want) {
			t.Errorf("the code lacks %s", want)
		}
	}
	slices.Sort(r.fetched)
	want := []string{"/npm/@scope/deep/-/deep-1.0.0.tgz", "/npm/one/-/one-1.0.0.tgz", "/npm/real/-/real-1.0.0.tgz", "/npm/two/-/two-1.0.0.tgz"}
	if !slices.Equal(r.fetched, want) {
		t.Errorf("the server fetched %v", r.fetched)
	}
}

// The server part gets its own packages too, and those of Node and of its program come from neither npm nor the lock file.
func TestPackagesOfTheServerPart(t *testing.T) {
	t.Parallel()
	r := newRegistry(t)
	s, err := New(map[string][]byte{
		"plugin.json": []byte(`{"name": "Both", "api": 2, "app": "index.ts", "server": "server.ts"}`),
		"index.ts":    []byte(`import one from "one"; export default () => one;`),
		"server.ts":   []byte(`import two from "two"; import { sep } from "node:path"; import "hyperspanner/program"; import react from "react"; export default () => [two, sep, react];`),
		"package-lock.json": lockOf(map[string]any{
			"node_modules/one":   r.add("one", map[string]string{"index.js": `export default "for the app"`}),
			"node_modules/two":   r.add("two", map[string]string{"index.js": `module.exports = require("fs") && "for the server"`}),
			"node_modules/react": r.add("react", map[string]string{"index.js": `export default "its own React"`}),
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.BuildWithPackages(t.Context(), r.address)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b.App), "for the app") || strings.Contains(string(b.App), "for the server") {
		t.Errorf("the app part is\n%s", b.App)
	}
	if !strings.Contains(string(b.Server), "for the server") || !strings.Contains(string(b.Server), "its own React") || b.ServerHash == "" {
		t.Errorf("the server part is\n%s", b.Server)
	}
	if len(r.fetched) != 3 {
		t.Errorf("the server fetched %v", r.fetched)
	}
}

func TestRefusedPackages(t *testing.T) {
	t.Parallel()
	r := newRegistry(t)
	good := r.add("one", map[string]string{"index.js": "export default 1"})
	with := func(field string, value any) any {
		changed := maps.Clone(good)
		changed[field] = value
		return changed
	}
	large := map[string]string{}
	for i := range 5 {
		large[fmt.Sprint(i)] = strings.Repeat("x", maxPackages/4)
	}
	many := map[string]string{}
	for i := range maxPackages/minFile + 1 {
		many[fmt.Sprint(i)] = ""
	}
	other := r.add("other", nil)["integrity"].(string)
	for what, c := range map[string]struct {
		entry any
		want  string
	}{
		"another content":   {with("integrity", other), "the package one from package-lock.json: the archive in the registry is another one"},
		"one hash fits":     {with("integrity", other+" "+good["integrity"].(string)), ""},
		"a weak hash":       {with("integrity", "sha1-"+strings.Repeat("A", 27)+"="), "has no SHA-256"},
		"no hash":           {with("integrity", ""), "has no SHA-256"},
		"no such version":   {with("version", "2.0.0"), "404 Not Found"},
		"a path as version": {with("version", "1/../../x"), "not valid"},
		"a path as name":    {with("name", "../../x"), "not valid"},
		"another scheme":    {with("name", "http://evil.example/x"), "not valid"},
		"a link":            {map[string]any{"link": true, "resolved": "../one"}, "a link to another folder"},
		"another address": {func() any {
			p := r.add("moved", nil)
			p["name"] = "moved"
			delete(r.archives, "/npm/moved/-/moved-1.0.0.tgz")
			return p
		}(), "302 Found"},
		"too large":      {func() any { p := r.add("large", large); p["name"] = "large"; return p }(), "more than 100 MiB"},
		"too many files": {func() any { p := r.add("many", many); p["name"] = "many"; return p }(), "more than 100 MiB"},
		"not an archive": {func() any {
			r.archives["/npm/text/-/text-1.0.0.tgz"] = []byte("text")
			sum := sha512.Sum512([]byte("text"))
			return map[string]any{"name": "text", "version": "1.0.0", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}
		}(), "its archive is damaged"},
	} {
		_, err := buildWith(t, r, `import one from "one"; export default one;`, lockOf(map[string]any{"node_modules/one": c.entry}))
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for lock, want := range map[string]string{
		"":                       "The plugin has no package-lock.json",
		"{":                      "package-lock.json: ",
		`{"dependencies": {}}`:   "npm 7 or newer",
		`{"packages": {"": {}}}`: `Could not resolve "one"`,
	} {
		var text []byte
		if lock != "" {
			text = []byte(lock)
		}
		if _, err := buildWith(t, r, `import one from "one"; export default one;`, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", lock, err)
		}
	}
	// A registry that is down is not an error of the source.
	var registry *RegistryError
	var bad *SourceError
	down := &fakeRegistry{address: &url.URL{Scheme: "http", Host: "127.0.0.1:1"}}
	if _, err := buildWith(t, down, `import one from "one"; export default one;`, lockOf(map[string]any{"node_modules/one": good})); !errors.As(err, &registry) || errors.As(err, &bad) {
		t.Errorf("without a registry: %v", err)
	}
	// A package cannot bring a file from outside of its own folder into the build, as a plugin's own code cannot.
	evil := r.add("evil", map[string]string{"index.js": `export { default } from "../../../../../../../../etc/hostname" with { type: "text" };`})
	if b, err := buildWith(t, r, `import x from "evil"; export default x;`, lockOf(map[string]any{"node_modules/evil": evil})); err == nil {
		t.Errorf("it is built: %s", b)
	}
}
