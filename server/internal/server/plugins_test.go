package server

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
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

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

func (a testApp) followPlugins() func() []Plugin { return follow[Plugin](a, "plugins") }

// follow returns the newest list of this kind that came over a control connection of the app, or nil.
func follow[T any](a testApp, kind string) func() []T {
	a.s.t.Helper()
	conn := a.welcomed(websocket.DialOptions{})
	conn.SetReadLimit(-1)
	var newest atomic.Pointer[[]T]
	go func() {
		for {
			_, record, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var q map[string]json.RawMessage
			var list []T
			if json.Unmarshal(record, &q) == nil && json.Unmarshal(q[kind], &list) == nil && list != nil {
				newest.Store(&list)
			}
		}
	}()
	return func() []T {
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

func pluginIn(t *testing.T, res reply) Plugin {
	t.Helper()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d %s", res.StatusCode, res.body)
	}
	var got struct{ Plugin Plugin }
	check(t, json.Unmarshal([]byte(res.body), &got))
	return got.Plugin
}

func (a testApp) link(machine, folder string) Plugin {
	a.s.t.Helper()
	return pluginIn(a.s.t, a.call("POST", "/api/plugins", placeOf(machine, folder)))
}

func (r *testRunner) put(path string, body io.Reader) reply {
	r.s.t.Helper()
	req, err := http.NewRequest("PUT", r.s.url+path, body)
	check(r.s.t, err)
	req.Header.Set("Authorization", "Bearer "+r.key)
	return do(r.s.t, http.DefaultClient, req)
}

func sourcePath(plugin, folder string) string {
	return "/api/runner/plugins/" + plugin + "/source?" + url.Values{"folder": {folder}}.Encode()
}

// archiveOf packs the files as a runner does, but takes any of them.
func archiveOf(files map[string]string) string {
	var out strings.Builder
	w := tar.NewWriter(&out)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		w.WriteHeader(&tar.Header{Name: name, Size: int64(len(files[name]))})
		io.WriteString(w, files[name])
	}
	w.Close()
	return out.String()
}

// sourceOf is a plugin whose code has this text.
func sourceOf(name, text string) map[string]string {
	return map[string]string{
		"plugin.json": fmt.Sprintf(`{"name": %q, "api": 2, "app": "index.ts"}`, name),
		"index.ts":    fmt.Sprintf("export default %q", text),
	}
}

// hashes returns those of the source and of its build.
func hashes(t *testing.T, files map[string]string) (source, build string) {
	t.Helper()
	s, err := bundle.Read([]byte(archiveOf(files)))
	check(t, err)
	b, err := s.Build()
	check(t, err)
	return s.Hash(), b.Hash
}

func (r *testRunner) sendsSource(plugin, folder string, files map[string]string) reply {
	r.s.t.Helper()
	return r.put(sourcePath(plugin, folder), strings.NewReader(archiveOf(files)))
}

func (r *testRunner) fails(plugin, folder, name, problem string) reply {
	r.s.t.Helper()
	body, _ := json.Marshal(map[string]string{"folder": folder, "name": name, "error": problem})
	return r.put("/api/runner/plugins/"+plugin+"/error", strings.NewReader(string(body)))
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestLinkedPlugin(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, other, alan := s.signIn("ada", "Mac"), s.signIn("ada", "Second Mac"), s.signIn("alan", "Mac")
	box, second := ada.addMachine("box").join().connect(), ada.addMachine("second").join().connect()
	foreign := alan.addMachine("box").join().connect()
	atAda, atOther, atAlan := ada.followPlugins(), other.followPlugins(), alan.followPlugins()

	plugin := ada.link(box.id, "~/plugins/hello")
	folder := "/home/ada/plugins/hello"
	equal(t, *plugin.Folder, folder)
	equal(t, plugin.ID, "hello")
	equal(t, plugin.Name, "hello")
	equal(t, plugin.Stays, false)
	both := func(what string, ok func(Plugin) bool) {
		t.Helper()
		eventually(t, time.Second, what, func() bool {
			a, b := atAda(), atOther()
			return len(a) == 1 && len(b) == 1 && ok(a[0]) && ok(b[0])
		})
	}
	both("both apps have the plugin", func(m Plugin) bool { return m.Hash == nil && m.Changed == nil })
	eventually(t, time.Second, "the runner has the plugin", func() bool {
		return reflect.DeepEqual(box.plugins.Load(), &[]wire.LinkedPlugin{{ID: plugin.ID, Folder: folder}})
	})

	evil := sourceOf("Evil", "evil")
	// Only the runner on whose machine the folder is linked can send a source, and only for that folder.
	for who, res := range map[string]reply{
		"another machine":      second.sendsSource(plugin.ID, folder, evil),
		"another person":       foreign.sendsSource(plugin.ID, folder, evil),
		"another folder":       box.sendsSource(plugin.ID, "/home/ada/plugins", evil),
		"no plugin":            box.sendsSource("none", folder, evil),
		"an error of a plugin": second.fails(plugin.ID, folder, "Evil", "evil"),
	} {
		if res.refusedWith() != "no_plugin" {
			t.Errorf("%s: %d %s", who, res.StatusCode, res.body)
		}
	}
	equal(t, box.put("/api/runner/plugins/"+plugin.ID+"/error", strings.NewReader("{}")).refusedWith(), "bad_request")
	one, two, three := sourceOf("Hello", "one"), sourceOf("Hello", "two"), sourceOf("Hello", "three")
	one["large.txt"] = strings.Repeat("x", bundle.MaxBytes)
	equal(t, box.sendsSource(plugin.ID, folder, one).refusedWith(), "bad_request")
	one["large.txt"] = strings.Repeat("x", bundle.MaxBytes-10<<10)
	source1, hash1 := hashes(t, one)
	_, hash2 := hashes(t, two)

	equal(t, box.sendsSource(plugin.ID, folder, one).StatusCode, http.StatusNoContent)
	both("the first build is there", func(p Plugin) bool { return p.Name == "Hello" && p.API == 2 && text(p.Hash) == hash1 })
	first := atAda()[0].Changed
	equal(t, strings.Contains(ada.call("GET", "/api/plugins/"+plugin.ID+"/"+hash1).body, `"one"`), true)
	equal(t, alan.call("GET", "/api/plugins/"+plugin.ID+"/"+hash1).refusedWith(), "no_plugin")
	eventually(t, time.Second, "the runner knows", func() bool { return (*box.plugins.Load())[0].Source == source1 })

	equal(t, box.sendsSource(plugin.ID, folder, two).StatusCode, http.StatusNoContent)
	both("the second build is there", func(p Plugin) bool { return text(p.Hash) == hash2 && p.Changed.After(*first) })
	equal(t, ada.call("GET", "/api/plugins/"+plugin.ID+"/"+hash1).refusedWith(), "no_plugin")
	both("nothing has an error", func(p Plugin) bool { return p.Error == nil })

	// A source that cannot be built changes nothing, and the runner gets the reason.
	for what, files := range map[string]map[string]string{
		"is outside of the plugin's folder":            {"index.ts": `import x from "/etc/hosts"; export default x`},
		"whose path is not one in the plugin's folder": {"../x.ts": ""},
		"index.ts:1:16": {"index.ts": "export default ("},
		"no part":       {"plugin.json": `{"name": "Hello", "api": 2}`},
	} {
		bad := maps.Clone(two)
		maps.Copy(bad, files)
		if res := box.sendsSource(plugin.ID, folder, bad); res.refusedWith() != wire.BadSource || !strings.Contains(res.body, what) {
			t.Errorf("%s: %d %s", what, res.StatusCode, res.body)
		}
	}
	equal(t, box.fails(plugin.ID, folder, "Other", "line 1\nline 2").StatusCode, http.StatusNoContent)
	both("the error is there, and the last build stays", func(p Plugin) bool {
		return text(p.Error) == "line 1\nline 2" && text(p.Hash) == hash2 && p.Name == "Hello"
	})

	// Another person's app can do nothing with the plugin or the machine.
	for _, res := range []reply{
		alan.call("DELETE", "/api/plugins/"+plugin.ID), alan.call("DELETE", "/api/plugins/"+plugin.ID+"/link"),
		alan.call("PATCH", "/api/plugins/"+plugin.ID, placeOf(foreign.id, "/x")),
	} {
		equal(t, res.refusedWith(), "no_plugin")
	}
	equal(t, alan.call("POST", "/api/plugins", placeOf(box.id, "/x")).refusedWith(), "no_machine")
	equal(t, ada.call("PATCH", "/api/plugins/"+plugin.ID, placeOf(foreign.id, "/x")).refusedWith(), "no_machine")
	equal(t, len(atAlan()), 0)

	// A plugin that moves keeps its build, and the runner before it can send nothing more. The new one has to send its source, also if it is the same.
	moved := pluginIn(t, ada.call("PATCH", "/api/plugins/"+plugin.ID, placeOf(second.id, "/srv/Any name")))
	equal(t, text(moved.Hash), hash2)
	equal(t, *moved.Machine, second.id)
	equal(t, box.sendsSource(plugin.ID, folder, three).refusedWith(), "no_plugin")
	eventually(t, time.Second, "both runners know", func() bool {
		return len(*box.plugins.Load()) == 0 && reflect.DeepEqual(*second.plugins.Load(), []wire.LinkedPlugin{{ID: plugin.ID, Folder: "/srv/Any name"}})
	})
	another := ada.link(second.id, "/srv/another")
	equal(t, ada.call("PATCH", "/api/plugins/"+another.ID, placeOf(second.id, "/srv/Any name")).refusedWith(), "folder_taken")
	// Another folder of the same name does not take the place of the one that is linked.
	equal(t, ada.call("POST", "/api/plugins", placeOf(box.id, folder)).refusedWith(), "linked")
	equal(t, ada.call("PATCH", "/api/plugins/none", placeOf(box.id, folder)).refusedWith(), "no_plugin")

	// Main has neither plugin, so each stops once its link ends, also because the machine goes.
	equal(t, ada.call("DELETE", "/api/plugins/"+another.ID+"/link").StatusCode, http.StatusNoContent)
	both("the other plugin is gone", func(p Plugin) bool { return p.ID == plugin.ID })
	equal(t, ada.call("DELETE", "/api/machines/"+second.id).StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the plugin is gone", func() bool { return len(atAda()) == 0 && len(atOther()) == 0 })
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
		placeOf(box.id, "/My clock"):                   "bad_plugin",
		placeOf(box.id, "/"):                           "bad_plugin",
		placeOf(box.id, "/"+strings.Repeat("x", 1000)): "bad_folder",
		placeOf(off.id, "/x"):                          "not_connected",
		placeOf("none", "/x"):                          "no_machine",
		"{":                                            "bad_request",
	} {
		if res := app.call("POST", "/api/plugins", body); res.refusedWith() != want {
			t.Errorf("%.60q: %d %s", body, res.StatusCode, res.body)
		}
	}
	if res := app.call("POST", "/api/plugins", placeOf(box.id, "/none")); !strings.Contains(res.body, "the folder /none does not exist") {
		t.Errorf("the answer is %s", res.body)
	}
	equal(t, len(app.followPlugins()()), 0)
}

// TestSlowSource has a source that takes longer to arrive than the server's limit for other requests.
func TestSlowSource(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	plugin := app.link(box.id, "/hello")
	files := sourceOf("Hello", strings.Repeat("slow", 10_000))
	archive := archiveOf(files)
	in, out := io.Pipe()
	go func() {
		for piece := range slices.Chunk([]byte(archive), len(archive)/32+1) {
			out.Write(piece)
			time.Sleep(time.Second)
		}
		out.Close()
	}()
	equal(t, box.put(sourcePath(plugin.ID, *plugin.Folder), in).StatusCode, http.StatusNoContent)
	_, hash := hashes(t, files)
	equal(t, app.call("GET", "/api/plugins/"+plugin.ID+"/"+hash).StatusCode, http.StatusOK)
}

// TestPluginsInAnyOrder compares the lists of the apps and runners with a model, after calls in random orders.
func TestPluginsInAnyOrder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runners := []*testRunner{app.addMachine("a").join().connect(), app.addMachine("b").join().connect()}
	type state struct {
		id     string
		stays  bool
		off    bool
		runner int // -1 without a link
		folder string
		// Of the linked folder, or else of the build that stays.
		hash, problem string
		source        string // that the server has of the folder
	}
	var sources []map[string]string
	sourceHash := map[string]string{"": "", "old": ""} // by the hash of the build
	var builds []string
	for i := range 5 {
		files := sourceOf("Plugin", fmt.Sprint(i))
		source, build := hashes(t, files)
		sources, builds, sourceHash[build] = append(sources, files), append(builds, build), source
	}
	model := map[string]*state{}
	off := map[string]bool{} // also for a plugin that has gone with its link
	// Two of the four have a build that stays, until the person removes the plugin.
	for _, id := range []string{"plugin0", "plugin1"} {
		s.sql(`INSERT INTO plugins (owner, id, name, api, hash, code, changed) SELECT owner, $1, '', 1, 'old', '', now() FROM machines LIMIT 1`, id)
		model[id] = &state{id: id, stays: true, runner: -1, hash: "old"}
	}
	lists := []func() []Plugin{app.followPlugins(), app.followPlugins()}
	holder := func(runner int, folder string) *state {
		for _, m := range model {
			if m.runner == runner && m.folder == folder {
				return m
			}
		}
		return nil
	}
	link := func(m *state, runner int, folder string) {
		if m.runner < 0 {
			m.hash = map[bool]string{true: "old"}[m.stays]
		}
		if m.runner != runner || m.folder != folder {
			m.source = ""
		}
		m.runner, m.folder, m.problem = runner, folder, ""
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for step := range 400 {
		runner, id := r.IntN(2), fmt.Sprintf("plugin%d", r.IntN(4))
		folder := fmt.Sprintf("/%c/plugin%d", 'a'+r.IntN(2), r.IntN(4))
		m := model[id]
		switch action := r.IntN(14); {
		case action > 11:
			turn := r.IntN(2) == 0
			res := app.call("POST", "/api/plugins/"+id+map[bool]string{true: "/off", false: "/on"}[turn])
			if m == nil {
				equal(t, res.refusedWith(), "no_plugin")
				break
			}
			equal(t, res.StatusCode, http.StatusNoContent)
			off[id] = turn
		case action < 2:
			id = folder[3:]
			m = model[id]
			res, other := app.call("POST", "/api/plugins", placeOf(runners[runner].id, folder)), holder(runner, folder)
			switch {
			case m != nil && m.runner >= 0 && other != m:
				if code := res.refusedWith(); code != "linked" && (other == nil || code != "folder_taken") {
					t.Fatalf("step %d: %d %s", step, res.StatusCode, res.body)
				}
			case other == m && m != nil:
				equal(t, pluginIn(t, res).ID, id)
			case other != nil:
				equal(t, res.refusedWith(), "folder_taken")
			default:
				equal(t, pluginIn(t, res).ID, id)
				if m == nil {
					m = &state{id: id, runner: -1}
					model[id] = m
				}
				link(m, runner, folder)
			}
		case m == nil:
			equal(t, app.call("PATCH", "/api/plugins/"+id, placeOf(runners[runner].id, folder)).refusedWith(), "no_plugin")
			equal(t, app.call("DELETE", "/api/plugins/"+id).refusedWith(), "no_plugin")
			equal(t, app.call("DELETE", "/api/plugins/"+id+"/link").refusedWith(), "no_plugin")
		case action == 2:
			res := app.call("DELETE", "/api/plugins/"+id+"/link")
			if m.runner < 0 {
				equal(t, res.refusedWith(), "no_plugin")
				break
			}
			equal(t, res.StatusCode, http.StatusNoContent)
			if m.stays {
				model[id] = &state{id: id, stays: true, runner: -1, hash: "old"}
			} else {
				delete(model, id)
			}
		case action == 3:
			if r.IntN(3) == 0 {
				equal(t, app.call("DELETE", "/api/plugins/"+id).StatusCode, http.StatusNoContent)
				delete(model, id)
				delete(off, id)
			}
		case action < 6:
			res := app.call("PATCH", "/api/plugins/"+id, placeOf(runners[runner].id, folder))
			if other := holder(runner, folder); other != nil && other != m {
				equal(t, res.refusedWith(), "folder_taken")
			} else {
				equal(t, res.StatusCode, http.StatusOK)
				link(m, runner, folder)
			}
		default:
			if r.IntN(3) > 0 && m.runner >= 0 {
				runner, folder = m.runner, m.folder
			}
			which, problem := r.IntN(5), ""
			var res reply
			if r.IntN(3) == 0 {
				problem = fmt.Sprintf("error %d", step)
				res = runners[runner].fails(id, folder, "", problem)
			} else {
				res = runners[runner].sendsSource(id, folder, sources[which])
			}
			if m.runner != runner || m.folder != folder {
				equal(t, res.refusedWith(), "no_plugin")
				break
			}
			equal(t, res.StatusCode, http.StatusNoContent)
			m.problem = problem
			if problem == "" {
				m.hash, m.source = builds[which], sourceHash[builds[which]]
			}
		}
		if step%10 != 0 {
			continue
		}
		byID := func(a, b state) int { return strings.Compare(a.id, b.id) }
		want := []state{}
		for _, m := range model {
			shown := *m
			shown.source = "" // only the runner hears of it
			if shown.off = off[m.id]; shown.off {
				shown.hash = "" // what an app loads
			}
			want = append(want, shown)
		}
		slices.SortFunc(want, byID)
		var got []state
		eventually(t, 5*time.Second, fmt.Sprintf("all lists are right after step %d", step), func() bool {
			for _, list := range lists {
				got = nil
				plugins := list()
				if !slices.IsSortedFunc(plugins, func(a, b Plugin) int { return a.Created.Compare(b.Created) }) {
					return false
				}
				for _, p := range plugins {
					at := slices.IndexFunc(runners, func(r *testRunner) bool { return r.id == text(p.Machine) })
					got = append(got, state{p.ID, p.Stays, p.Off, at, text(p.Folder), text(p.Hash), text(p.Error), ""})
				}
				slices.SortFunc(got, byID)
				if !slices.Equal(got, want) {
					return false
				}
			}
			for i, runner := range runners {
				var wanted []wire.LinkedPlugin
				for _, m := range want {
					if m.runner == i {
						wanted = append(wanted, wire.LinkedPlugin{ID: m.id, Folder: m.folder, Source: model[m.id].source, Error: m.problem})
					}
				}
				got := runner.plugins.Load()
				if got == nil {
					return false
				}
				sorted := slices.Clone(*got)
				slices.SortFunc(sorted, func(a, b wire.LinkedPlugin) int { return strings.Compare(a.ID, b.ID) })
				if !slices.Equal(sorted, wanted) {
					return false
				}
			}
			return true
		})
	}
}

// TestModBecomesAPlugin has a database from before the repo.
func TestModBecomesAPlugin(t *testing.T) {
	s := newServer(t, "ada")
	s.signIn("ada", "Mac")
	s.stop()
	s.sql(`DROP SCHEMA public CASCADE; CREATE SCHEMA public; CREATE TABLE schema_version (version integer NOT NULL)`)
	for version := range 13 {
		sql, err := schema.ReadFile(fmt.Sprintf("schema/%d.sql", version+1))
		check(t, err)
		s.sql(string(sql))
		s.sql(`INSERT INTO schema_version VALUES ($1)`, version+1)
	}
	s.sql(`INSERT INTO people (issuer, sub) VALUES ($1, 'ada')`, issuer)
	s.sql(`INSERT INTO machines (owner, name) SELECT id, 'box' FROM people`)
	for i, folder := range []string{"/home/ada/mods/My Clock_", "/a/twice", "/b/Twice", "/c/…", "/never/built"} {
		s.sql(`INSERT INTO plugins (owner, name, machine, folder, api, linked, hash, code, changed, created)
			SELECT owner, 'Mod ' || $1::int, id, $2, 1, false, '0123456789abcdef', convert_to('old build ' || $1, 'UTF8'), now(), now() + $1 * interval '1 second' FROM machines`, i, folder)
	}
	s.sql(`UPDATE plugins SET hash = NULL, code = NULL, changed = NULL, linked = true WHERE folder = '/never/built'`)
	// One has only a server part, to which the person has said yes for as long as the link lasts.
	s.sql(`UPDATE plugins SET hash = NULL, code = NULL, server_hash = 'the server part', server_code = 'code', server_yes = 'link', linked = true WHERE folder = '/c/…'`)
	s.start()
	app := s.signIn("ada", "Mac")
	list := app.followPlugins()
	eventually(t, 5*time.Second, "the mods are there", func() bool { return len(list()) == 4 })
	for i, p := range list() {
		if p.Name != fmt.Sprint("Mod ", i) || p.API != 1 || !p.Stays || p.Folder != nil || (p.ID == "my-clock") != (i == 0) || (len(p.ID) == 36) != (i > 0) {
			t.Errorf("mod %d is %+v", i, p)
		}
		if (p.Server != nil) != (i == 3) || p.Server != nil && p.Server.State != partNoHost {
			t.Errorf("mod %d has the server part %+v", i, p.Server)
		}
		if i < 3 {
			equal(t, app.call("GET", "/api/plugins/"+p.ID+"/0123456789abcdef").body, fmt.Sprint("old build ", i))
		}
	}

	// The person links its folder again, which has a plugin.json by then. After the link, the old build runs again.
	box := app.addMachine("new box").join().connect()
	equal(t, pluginIn(t, app.call("PATCH", "/api/plugins/my-clock", placeOf(box.id, "/clock"))).Name, "Mod 0")
	equal(t, box.sendsSource("my-clock", "/clock", sourceOf("Clock", "new")).StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the same plugin is new", func() bool { return list()[0].API == 2 && list()[0].Name == "Clock" })
	equal(t, app.call("DELETE", "/api/plugins/my-clock/link").StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the mod is back", func() bool { return list()[0].API == 1 && list()[0].Name == "Mod 0" })
	equal(t, app.call("DELETE", "/api/plugins/my-clock").StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the mod is gone", func() bool { return len(list()) == 3 })
}

// TestManyPlugins has lists that are longer than what a runner takes in one record.
func TestManyPlugins(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	s.sql(`INSERT INTO linked_folders (owner, plugin, name, machine, folder, error)
		SELECT owner, n, 'm', id, '/' || n, repeat('x', 8000) FROM machines, generate_series(1, 100) n`)
	check(t, box.tryConnect())
	plugins := app.followPlugins()
	eventually(t, 5*time.Second, "both have the lists", func() bool {
		return len(plugins()) == 100 && box.plugins.Load() != nil && len(*box.plugins.Load()) == 100
	})
}

// TestRealRunnerSendsSources goes through a restart of the server and of the runner.
func TestRealRunnerSendsSources(t *testing.T) {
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
	save("plugin.json", `{"name": "Hello", "api": 2, "app": "index.ts"}`)
	save("index.ts", `export default () => console.log("one");`)

	plugins := app.followPlugins()
	plugin := app.link(m.id, "~/hello")
	equal(t, *plugin.Folder, folder)
	hasCode := func(plugins func() []Plugin, code string) {
		t.Helper()
		eventually(t, 15*time.Second, "the build with "+code, func() bool {
			list := plugins()
			return len(list) == 1 && list[0].Hash != nil && list[0].Error == nil &&
				strings.Contains(app.call("GET", "/api/plugins/"+plugin.ID+"/"+*list[0].Hash).body, code)
		})
	}
	hasCode(plugins, `"one"`)
	saved := time.Now()
	save("index.ts", `export default () => console.log("two");`)
	hasCode(plugins, `"two"`)
	if took := time.Since(saved); took > 1500*time.Millisecond {
		t.Errorf("the change took %v", took)
	}

	// A change that is saved while the server is down arrives afterwards.
	s.stop()
	save("index.ts", `export default () => console.log("three");`)
	time.Sleep(time.Second)
	s.start()
	hasCode(app.followPlugins(), `"three"`)

	// So does one that is saved while the runner is down.
	r.stop()
	save("index.ts", `export default () => console.log("four");`)
	r.start()
	hasCode(app.followPlugins(), `"four"`)

	// A failed build keeps the last one. After the next link, there is only the error.
	save("index.ts", "export default (")
	plugins = app.followPlugins()
	failed := func(built bool) func() bool {
		return func() bool {
			list := plugins()
			return len(list) == 1 && strings.Contains(text(list[0].Error), "index.ts:1:16") && (list[0].Hash != nil) == built
		}
	}
	eventually(t, 5*time.Second, "the error", failed(true))
	equal(t, app.call("DELETE", "/api/plugins/"+plugin.ID+"/link").StatusCode, http.StatusNoContent)
	app.link(m.id, "~/hello")
	eventually(t, 5*time.Second, "the error after the next link", failed(false))

	check(t, os.RemoveAll(folder))
	eventually(t, 5*time.Second, "the folder is gone", func() bool {
		list := plugins()
		return len(list) == 1 && strings.Contains(text(list[0].Error), "does not exist")
	})
	if strings.Count(r.log.String(), "could not send") > 1 { // while the server was down
		t.Error("the runner had requests that failed")
	}
}
