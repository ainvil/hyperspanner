package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// followMods returns the newest list of mods that came over a control connection of the app, or nil.
func (a testApp) followMods() func() []Mod {
	a.s.t.Helper()
	conn := a.welcomed(websocket.DialOptions{})
	conn.SetReadLimit(-1)
	var newest atomic.Pointer[[]Mod]
	go func() {
		for {
			_, record, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var q struct{ Mods []Mod }
			if json.Unmarshal(record, &q) == nil && q.Mods != nil {
				newest.Store(&q.Mods)
			}
		}
	}()
	return func() []Mod {
		if list := newest.Load(); list != nil {
			return *list
		}
		return nil
	}
}

func placeOf(machine, folder string) string {
	b, _ := json.Marshal(place{machine, folder})
	return string(b)
}

func modIn(t *testing.T, res reply) Mod {
	t.Helper()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d %s", res.StatusCode, res.body)
	}
	var got struct{ Mod Mod }
	check(t, json.Unmarshal([]byte(res.body), &got))
	return got.Mod
}

func (a testApp) link(machine, folder string) Mod {
	a.s.t.Helper()
	return modIn(a.s.t, a.call("POST", "/api/mods", placeOf(machine, folder)))
}

func (r *testRunner) put(path string, body io.Reader) reply {
	r.s.t.Helper()
	req, err := http.NewRequest("PUT", r.s.url+path, body)
	check(r.s.t, err)
	req.Header.Set("Authorization", "Bearer "+r.key)
	return do(r.s.t, http.DefaultClient, req)
}

func buildPath(mod, folder, name, hash string) string {
	return "/api/runner/mods/" + mod + "/build?" + url.Values{
		"folder": {folder}, "name": {name}, "api": {"1"}, "hash": {hash},
	}.Encode()
}

func (r *testRunner) build(mod, folder, name, hash, code string) reply {
	r.s.t.Helper()
	return r.put(buildPath(mod, folder, name, hash), strings.NewReader(code))
}

func (r *testRunner) fails(mod, folder, name, problem string) reply {
	r.s.t.Helper()
	body, _ := json.Marshal(map[string]string{"folder": folder, "name": name, "error": problem})
	return r.put("/api/runner/mods/"+mod+"/error", strings.NewReader(string(body)))
}

func hashOf(n int) string { return fmt.Sprintf("%016x", n) }

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestLinkedMod(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, other, alan := s.signIn("ada", "Mac"), s.signIn("ada", "Second Mac"), s.signIn("alan", "Mac")
	box, second := ada.addMachine("box").join().connect(), ada.addMachine("second").join().connect()
	foreign := alan.addMachine("box").join().connect()
	atAda, atOther, atAlan := ada.followMods(), other.followMods(), alan.followMods()

	mod := ada.link(box.id, "~/mods/hello")
	equal(t, mod.Folder, "/home/ada/mods/hello")
	equal(t, mod.Name, "hello")
	equal(t, mod.Linked, true)
	both := func(what string, ok func(Mod) bool) {
		t.Helper()
		eventually(t, time.Second, what, func() bool {
			a, b := atAda(), atOther()
			return len(a) == 1 && len(b) == 1 && ok(a[0]) && ok(b[0])
		})
	}
	both("both apps have the mod", func(m Mod) bool { return m.Hash == nil && m.Changed == nil })
	eventually(t, time.Second, "the runner has the mod", func() bool {
		return reflect.DeepEqual(box.mods.Load(), &[]wire.LinkedMod{{ID: mod.ID, Folder: mod.Folder}})
	})

	// Only the runner on whose machine the folder is linked can send a build, and only for that folder.
	for who, res := range map[string]reply{
		"another machine":   second.build(mod.ID, mod.Folder, "Evil", hashOf(1), "evil"),
		"another person":    foreign.build(mod.ID, mod.Folder, "Evil", hashOf(1), "evil"),
		"another folder":    box.build(mod.ID, "/home/ada/mods", "Evil", hashOf(1), "evil"),
		"no mod":            box.build("none", mod.Folder, "Evil", hashOf(1), "evil"),
		"an error of a mod": second.fails(mod.ID, mod.Folder, "Evil", "evil"),
	} {
		if res.refusedWith() != "no_mod" {
			t.Errorf("%s: %d %s", who, res.StatusCode, res.body)
		}
	}
	for what, path := range map[string]string{
		"hash":  buildPath(mod.ID, mod.Folder, "Hello", "../../etc"),
		"name":  buildPath(mod.ID, mod.Folder, "two\nlines", hashOf(1)),
		"api":   strings.Replace(buildPath(mod.ID, mod.Folder, "Hello", hashOf(1)), "api=1", "api=x", 1),
		"error": "/api/runner/mods/" + mod.ID + "/error",
	} {
		if res := box.put(path, strings.NewReader("{}")); res.refusedWith() != "bad_request" {
			t.Errorf("a bad %s: %d %s", what, res.StatusCode, res.body)
		}
	}
	large := strings.Repeat("x", wire.MaxModBytes)
	equal(t, box.build(mod.ID, mod.Folder, "Hello", hashOf(1), large+"x").refusedWith(), "bad_request")

	equal(t, box.build(mod.ID, mod.Folder, "Hello", hashOf(1), large).StatusCode, http.StatusNoContent)
	both("the first build is there", func(m Mod) bool { return m.Name == "Hello" && m.API == 1 && text(m.Hash) == hashOf(1) })
	first := atAda()[0].Changed
	equal(t, ada.call("GET", "/api/mods/"+mod.ID+"/"+hashOf(1)).body == large, true)
	equal(t, alan.call("GET", "/api/mods/"+mod.ID+"/"+hashOf(1)).refusedWith(), "no_mod")

	equal(t, box.build(mod.ID, mod.Folder, "Hello", hashOf(2), "two").StatusCode, http.StatusNoContent)
	both("the second build is there", func(m Mod) bool { return text(m.Hash) == hashOf(2) && m.Changed.After(*first) })
	equal(t, ada.call("GET", "/api/mods/"+mod.ID+"/"+hashOf(1)).refusedWith(), "no_mod")

	equal(t, box.fails(mod.ID, mod.Folder, "Other", "line 1\nline 2").StatusCode, http.StatusNoContent)
	both("the error is there, and the last build stays", func(m Mod) bool {
		return text(m.Error) == "line 1\nline 2" && text(m.Hash) == hashOf(2) && m.Name == "Hello"
	})

	// Another person's app can do nothing with the mod or the machine.
	for _, res := range []reply{
		alan.call("DELETE", "/api/mods/"+mod.ID), alan.call("DELETE", "/api/mods/"+mod.ID+"/link"),
		alan.call("PATCH", "/api/mods/"+mod.ID, placeOf(foreign.id, "/x")),
	} {
		equal(t, res.refusedWith(), "no_mod")
	}
	equal(t, alan.call("POST", "/api/mods", placeOf(box.id, "/x")).refusedWith(), "no_machine")
	equal(t, ada.call("PATCH", "/api/mods/"+mod.ID, placeOf(foreign.id, "/x")).refusedWith(), "no_machine")
	equal(t, len(atAlan()), 0)

	// After the link ends, the last build stays, and the same folder is the same mod.
	equal(t, ada.call("DELETE", "/api/mods/"+mod.ID+"/link").StatusCode, http.StatusNoContent)
	both("the mod is not linked", func(m Mod) bool { return !m.Linked && m.Error == nil && text(m.Hash) == hashOf(2) })
	equal(t, box.build(mod.ID, mod.Folder, "Hello", hashOf(3), "three").refusedWith(), "no_mod")
	equal(t, ada.call("GET", "/api/mods/"+mod.ID+"/"+hashOf(2)).body, "two")
	equal(t, ada.link(box.id, "/home/ada/mods/hello").ID, mod.ID)

	// A mod that moves keeps its build, and the runner before it can send nothing more.
	moved := modIn(t, ada.call("PATCH", "/api/mods/"+mod.ID, placeOf(second.id, "/srv/hello")))
	equal(t, text(moved.Hash), hashOf(2))
	equal(t, moved.Machine, second.id)
	equal(t, box.build(mod.ID, mod.Folder, "Hello", hashOf(3), "three").refusedWith(), "no_mod")
	eventually(t, time.Second, "both runners know", func() bool {
		return len(*box.mods.Load()) == 0 && reflect.DeepEqual(*second.mods.Load(), []wire.LinkedMod{{ID: mod.ID, Folder: "/srv/hello", Hash: hashOf(2)}})
	})
	another := ada.link(second.id, "/srv/another")
	equal(t, ada.call("PATCH", "/api/mods/"+another.ID, placeOf(second.id, "/srv/hello")).refusedWith(), "folder_taken")

	// The mods of a machine that is removed stay.
	equal(t, ada.call("DELETE", "/api/machines/"+second.id).StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the mods stay", func() bool {
		list := atOther()
		return len(list) == 2 && !list[0].Linked && !list[1].Linked && text(list[0].Hash) == hashOf(2)
	})
	equal(t, ada.call("GET", "/api/mods/"+mod.ID+"/"+hashOf(2)).body, "two")

	for _, id := range []string{mod.ID, another.ID} {
		equal(t, ada.call("DELETE", "/api/mods/"+id).StatusCode, http.StatusNoContent)
	}
	eventually(t, time.Second, "the mods are gone", func() bool { return len(atAda()) == 0 && len(atOther()) == 0 })
}

func TestLinkNeedsAFolder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box, off := app.addMachine("box").join().connect(), app.addMachine("off")
	for body, want := range map[string]string{
		placeOf(box.id, "/none"):                       "bad_folder",
		placeOf(box.id, "/a\nb"):                       "bad_folder",
		placeOf(box.id, "/a\u202eb"):                   "bad_folder",
		placeOf(box.id, ""):                            "bad_folder",
		placeOf(box.id, "/"+strings.Repeat("x", 1000)): "bad_folder",
		placeOf(off.id, "/x"):                          "not_connected",
		placeOf("none", "/x"):                          "no_machine",
		"{":                                            "bad_request",
	} {
		if res := app.call("POST", "/api/mods", body); res.refusedWith() != want {
			t.Errorf("%.60q: %d %s", body, res.StatusCode, res.body)
		}
	}
	if res := app.call("POST", "/api/mods", placeOf(box.id, "/none")); !strings.Contains(res.body, "the folder /none does not exist") {
		t.Errorf("the answer is %s", res.body)
	}
	equal(t, len(app.followMods()()), 0)
}

// TestSlowBuild has a build that takes longer to arrive than the server's limit for other requests.
func TestSlowBuild(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	mod := app.link(box.id, "/hello")
	in, out := io.Pipe()
	go func() {
		for range 32 {
			fmt.Fprintln(out, "// a line")
			time.Sleep(time.Second)
		}
		out.Close()
	}()
	equal(t, box.put(buildPath(mod.ID, mod.Folder, "Hello", hashOf(1)), in).StatusCode, http.StatusNoContent)
	equal(t, app.call("GET", "/api/mods/"+mod.ID+"/"+hashOf(1)).body, strings.Repeat("// a line\n", 32))
}

// TestModsInAnyOrder compares the lists of the apps and runners with a model, after calls in random orders.
func TestModsInAnyOrder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runners := []*testRunner{app.addMachine("a").join().connect(), app.addMachine("b").join().connect()}
	lists := []func() []Mod{app.followMods(), app.followMods()}
	type state struct {
		id, folder, hash, problem string
		runner                    int
		linked                    bool
	}
	var model []*state
	at := func(runner int, folder string) *state {
		for _, m := range model {
			if m.runner == runner && m.folder == folder {
				return m
			}
		}
		return nil
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for step := range 300 {
		runner, folder := r.IntN(2), fmt.Sprintf("/mod%d", r.IntN(4))
		if r.IntN(6) == 0 || len(model) == 0 {
			got := app.link(runners[runner].id, folder)
			m := at(runner, folder)
			if m == nil {
				m = &state{id: got.ID, folder: folder, runner: runner}
				model = append(model, m)
			}
			equal(t, got.ID, m.id)
			m.linked = true
			continue
		}
		m := model[r.IntN(len(model))]
		switch r.IntN(6) {
		case 0:
			equal(t, app.call("DELETE", "/api/mods/"+m.id+"/link").StatusCode, http.StatusNoContent)
			m.linked, m.problem = false, ""
		case 1:
			if r.IntN(2) == 0 {
				equal(t, app.call("DELETE", "/api/mods/"+m.id).StatusCode, http.StatusNoContent)
				model = slices.DeleteFunc(model, func(other *state) bool { return other == m })
			}
		case 2:
			res := app.call("PATCH", "/api/mods/"+m.id, placeOf(runners[runner].id, folder))
			if other := at(runner, folder); other != nil && other != m {
				equal(t, res.refusedWith(), "folder_taken")
			} else {
				equal(t, res.StatusCode, http.StatusOK)
				m.runner, m.folder, m.linked, m.problem = runner, folder, true, ""
			}
		default:
			hash, problem := hashOf(r.IntN(5)), ""
			var res reply
			if r.IntN(3) == 0 {
				problem = fmt.Sprintf("error %d", step)
				res = runners[runner].fails(m.id, folder, "", problem)
			} else {
				res = runners[runner].build(m.id, folder, "Mod", hash, hash)
			}
			if !m.linked || m.runner != runner || m.folder != folder {
				equal(t, res.refusedWith(), "no_mod")
				break
			}
			equal(t, res.StatusCode, http.StatusNoContent)
			m.problem = problem
			if problem == "" {
				m.hash = hash
			}
		}
		if step%10 != 0 {
			continue
		}
		eventually(t, 5*time.Second, fmt.Sprintf("all lists are right after step %d", step), func() bool {
			for _, list := range lists {
				got := []state{}
				for _, m := range list() {
					got = append(got, state{m.ID, m.Folder, text(m.Hash), text(m.Error), slices.IndexFunc(runners, func(r *testRunner) bool { return r.id == m.Machine }), m.Linked})
				}
				want := []state{}
				for _, m := range model {
					want = append(want, *m)
				}
				if !slices.Equal(got, want) {
					return false
				}
			}
			for i, runner := range runners {
				want := []wire.LinkedMod{}
				for _, m := range model {
					if m.linked && m.runner == i {
						want = append(want, wire.LinkedMod{ID: m.id, Folder: m.folder, Hash: m.hash, Error: m.problem})
					}
				}
				if got := runner.mods.Load(); got == nil || !slices.Equal(*got, want) {
					return false
				}
			}
			return true
		})
	}
}

// TestManyMods has lists that are longer than what one record of the library takes.
func TestManyMods(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	s.sql(`INSERT INTO mods (owner, name, machine, folder, error)
		SELECT owner, 'm', id, '/' || n, repeat('x', 8000) FROM machines, generate_series(1, 100) n`)
	check(t, box.tryConnect())
	mods := app.followMods()
	eventually(t, 5*time.Second, "both have the lists", func() bool {
		return len(mods()) == 100 && box.mods.Load() != nil && len(*box.mods.Load()) == 100
	})
}

// TestRealRunnerBuildsMods goes through a restart of the server and of the runner.
func TestRealRunnerBuildsMods(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	m := app.addMachine("box")
	r := newRunner(t)
	r.mustJoin(m)
	eventually(t, 5*time.Second, "the runner is connected", func() bool { return app.connected(m.id) })
	folder := filepath.Join(filepath.Dir(r.state), "hello")
	save := func(name, text string) {
		t.Helper()
		check(t, os.MkdirAll(folder, 0o700))
		check(t, os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600))
	}
	save("mod.json", `{"name": "Hello", "api": 1, "entry": "index.ts"}`)
	save("index.ts", `export default () => console.log("one");`)

	mods := app.followMods()
	mod := app.link(m.id, "~/hello")
	equal(t, mod.Folder, folder)
	hasCode := func(mods func() []Mod, code string) {
		t.Helper()
		eventually(t, 15*time.Second, "the build with "+code, func() bool {
			list := mods()
			return len(list) == 1 && list[0].Hash != nil && list[0].Error == nil &&
				strings.Contains(app.call("GET", "/api/mods/"+mod.ID+"/"+*list[0].Hash).body, code)
		})
	}
	hasCode(mods, `"one"`)
	saved := time.Now()
	save("index.ts", `export default () => console.log("two");`)
	hasCode(mods, `"two"`)
	if took := time.Since(saved); took > 1500*time.Millisecond {
		t.Errorf("the change took %v", took)
	}

	// A change that is saved while the server is down arrives afterwards.
	s.stop()
	save("index.ts", `export default () => console.log("three");`)
	time.Sleep(time.Second)
	s.start()
	hasCode(app.followMods(), `"three"`)

	// So does one that is saved while the runner is down.
	r.stop()
	save("index.ts", `export default () => console.log("four");`)
	r.start()
	hasCode(app.followMods(), `"four"`)

	// A failed build keeps the last one, and linking again brings the error again.
	save("index.ts", "export default (")
	mods = app.followMods()
	failed := func() bool {
		list := mods()
		return len(list) == 1 && list[0].Linked && strings.Contains(text(list[0].Error), "index.ts:1:16") && list[0].Hash != nil
	}
	eventually(t, 5*time.Second, "the error", failed)
	equal(t, app.call("DELETE", "/api/mods/"+mod.ID+"/link").StatusCode, http.StatusNoContent)
	app.link(m.id, "~/hello")
	eventually(t, 5*time.Second, "the error after the next link", failed)

	check(t, os.RemoveAll(folder))
	eventually(t, 5*time.Second, "the folder is gone", func() bool {
		list := mods()
		return len(list) == 1 && strings.Contains(text(list[0].Error), "does not exist") && list[0].Hash != nil
	})
	if strings.Count(r.log.String(), "could not send") > 1 { // while the server was down
		t.Error("the runner had requests that failed")
	}
}
