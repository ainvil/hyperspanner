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
	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// followPlugins returns the newest list of plugins that came over a control connection of the app, or nil.
func (a testApp) followPlugins() func() []Plugin {
	a.s.t.Helper()
	conn := a.welcomed(websocket.DialOptions{})
	conn.SetReadLimit(-1)
	var newest atomic.Pointer[[]Plugin]
	go func() {
		for {
			_, record, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var q struct{ Plugins []Plugin }
			if json.Unmarshal(record, &q) == nil && q.Plugins != nil {
				newest.Store(&q.Plugins)
			}
		}
	}()
	return func() []Plugin {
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
	equal(t, plugin.Folder, "/home/ada/plugins/hello")
	equal(t, plugin.Name, "hello")
	equal(t, plugin.Linked, true)
	both := func(what string, ok func(Plugin) bool) {
		t.Helper()
		eventually(t, time.Second, what, func() bool {
			a, b := atAda(), atOther()
			return len(a) == 1 && len(b) == 1 && ok(a[0]) && ok(b[0])
		})
	}
	both("both apps have the plugin", func(m Plugin) bool { return m.Hash == nil && m.Changed == nil })
	eventually(t, time.Second, "the runner has the plugin", func() bool {
		return reflect.DeepEqual(box.plugins.Load(), &[]wire.LinkedPlugin{{ID: plugin.ID, Folder: plugin.Folder}})
	})

	evil := sourceOf("Evil", "evil")
	// Only the runner on whose machine the folder is linked can send a source, and only for that folder.
	for who, res := range map[string]reply{
		"another machine":      second.sendsSource(plugin.ID, plugin.Folder, evil),
		"another person":       foreign.sendsSource(plugin.ID, plugin.Folder, evil),
		"another folder":       box.sendsSource(plugin.ID, "/home/ada/plugins", evil),
		"no plugin":            box.sendsSource("none", plugin.Folder, evil),
		"an error of a plugin": second.fails(plugin.ID, plugin.Folder, "Evil", "evil"),
	} {
		if res.refusedWith() != "no_plugin" {
			t.Errorf("%s: %d %s", who, res.StatusCode, res.body)
		}
	}
	equal(t, box.put("/api/runner/plugins/"+plugin.ID+"/error", strings.NewReader("{}")).refusedWith(), "bad_request")
	one, two, three := sourceOf("Hello", "one"), sourceOf("Hello", "two"), sourceOf("Hello", "three")
	one["large.txt"] = strings.Repeat("x", bundle.MaxBytes)
	equal(t, box.sendsSource(plugin.ID, plugin.Folder, one).refusedWith(), "bad_request")
	one["large.txt"] = strings.Repeat("x", bundle.MaxBytes-10<<10)
	source1, hash1 := hashes(t, one)
	source2, hash2 := hashes(t, two)

	equal(t, box.sendsSource(plugin.ID, plugin.Folder, one).StatusCode, http.StatusNoContent)
	both("the first build is there", func(p Plugin) bool { return p.Name == "Hello" && p.API == 2 && text(p.Hash) == hash1 })
	first := atAda()[0].Changed
	equal(t, strings.Contains(ada.call("GET", "/api/plugins/"+plugin.ID+"/"+hash1).body, `"one"`), true)
	equal(t, alan.call("GET", "/api/plugins/"+plugin.ID+"/"+hash1).refusedWith(), "no_plugin")
	eventually(t, time.Second, "the runner knows", func() bool { return (*box.plugins.Load())[0].Source == source1 })

	equal(t, box.sendsSource(plugin.ID, plugin.Folder, two).StatusCode, http.StatusNoContent)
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
		if res := box.sendsSource(plugin.ID, plugin.Folder, bad); res.refusedWith() != wire.BadSource || !strings.Contains(res.body, what) {
			t.Errorf("%s: %d %s", what, res.StatusCode, res.body)
		}
	}
	equal(t, box.fails(plugin.ID, plugin.Folder, "Other", "line 1\nline 2").StatusCode, http.StatusNoContent)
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

	// After the link ends, the last build stays, and the same folder is the same plugin.
	equal(t, ada.call("DELETE", "/api/plugins/"+plugin.ID+"/link").StatusCode, http.StatusNoContent)
	both("the plugin is not linked", func(m Plugin) bool { return !m.Linked && m.Error == nil && text(m.Hash) == hash2 })
	equal(t, box.sendsSource(plugin.ID, plugin.Folder, three).refusedWith(), "no_plugin")
	equal(t, strings.Contains(ada.call("GET", "/api/plugins/"+plugin.ID+"/"+hash2).body, `"two"`), true)
	equal(t, ada.link(box.id, "/home/ada/plugins/hello").ID, plugin.ID)

	// A plugin that moves keeps its build, and the runner before it can send nothing more.
	moved := pluginIn(t, ada.call("PATCH", "/api/plugins/"+plugin.ID, placeOf(second.id, "/srv/hello")))
	equal(t, text(moved.Hash), hash2)
	equal(t, moved.Machine, second.id)
	equal(t, box.sendsSource(plugin.ID, plugin.Folder, three).refusedWith(), "no_plugin")
	eventually(t, time.Second, "both runners know", func() bool {
		return len(*box.plugins.Load()) == 0 && reflect.DeepEqual(*second.plugins.Load(), []wire.LinkedPlugin{{ID: plugin.ID, Folder: "/srv/hello", Source: source2}})
	})
	another := ada.link(second.id, "/srv/another")
	equal(t, ada.call("PATCH", "/api/plugins/"+another.ID, placeOf(second.id, "/srv/hello")).refusedWith(), "folder_taken")

	// The plugins of a machine that is removed stay.
	equal(t, ada.call("DELETE", "/api/machines/"+second.id).StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the plugins stay", func() bool {
		list := atOther()
		return len(list) == 2 && !list[0].Linked && !list[1].Linked && text(list[0].Hash) == hash2
	})
	equal(t, strings.Contains(ada.call("GET", "/api/plugins/"+plugin.ID+"/"+hash2).body, `"two"`), true)

	for _, id := range []string{plugin.ID, another.ID} {
		equal(t, ada.call("DELETE", "/api/plugins/"+id).StatusCode, http.StatusNoContent)
	}
	eventually(t, time.Second, "the plugins are gone", func() bool { return len(atAda()) == 0 && len(atOther()) == 0 })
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
	equal(t, box.put(sourcePath(plugin.ID, plugin.Folder), in).StatusCode, http.StatusNoContent)
	_, hash := hashes(t, files)
	equal(t, app.call("GET", "/api/plugins/"+plugin.ID+"/"+hash).StatusCode, http.StatusOK)
}

// TestPluginsInAnyOrder compares the lists of the apps and runners with a model, after calls in random orders.
func TestPluginsInAnyOrder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runners := []*testRunner{app.addMachine("a").join().connect(), app.addMachine("b").join().connect()}
	lists := []func() []Plugin{app.followPlugins(), app.followPlugins()}
	type state struct {
		id, folder, hash, problem string
		runner                    int
		linked                    bool
	}
	var sources []map[string]string
	sourceHash := map[string]string{"": ""} // by the hash of the build
	var builds []string
	for i := range 5 {
		files := sourceOf("Plugin", fmt.Sprint(i))
		source, build := hashes(t, files)
		sources, builds, sourceHash[build] = append(sources, files), append(builds, build), source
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
		runner, folder := r.IntN(2), fmt.Sprintf("/plugin%d", r.IntN(4))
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
			equal(t, app.call("DELETE", "/api/plugins/"+m.id+"/link").StatusCode, http.StatusNoContent)
			m.linked, m.problem = false, ""
		case 1:
			if r.IntN(2) == 0 {
				equal(t, app.call("DELETE", "/api/plugins/"+m.id).StatusCode, http.StatusNoContent)
				model = slices.DeleteFunc(model, func(other *state) bool { return other == m })
			}
		case 2:
			res := app.call("PATCH", "/api/plugins/"+m.id, placeOf(runners[runner].id, folder))
			if other := at(runner, folder); other != nil && other != m {
				equal(t, res.refusedWith(), "folder_taken")
			} else {
				equal(t, res.StatusCode, http.StatusOK)
				m.runner, m.folder, m.linked, m.problem = runner, folder, true, ""
			}
		default:
			which, problem := r.IntN(5), ""
			var res reply
			if r.IntN(3) == 0 {
				problem = fmt.Sprintf("error %d", step)
				res = runners[runner].fails(m.id, folder, "", problem)
			} else {
				res = runners[runner].sendsSource(m.id, folder, sources[which])
			}
			if !m.linked || m.runner != runner || m.folder != folder {
				equal(t, res.refusedWith(), "no_plugin")
				break
			}
			equal(t, res.StatusCode, http.StatusNoContent)
			m.problem = problem
			if problem == "" {
				m.hash = builds[which]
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
				want := []wire.LinkedPlugin{}
				for _, m := range model {
					if m.linked && m.runner == i {
						want = append(want, wire.LinkedPlugin{ID: m.id, Folder: m.folder, Source: sourceHash[m.hash], Error: m.problem})
					}
				}
				if got := runner.plugins.Load(); got == nil || !slices.Equal(*got, want) {
					return false
				}
			}
			return true
		})
	}
}

// TestVersions saves, ends the link and links again in random orders, and compares the versions with a model.
func TestVersions(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	plugin := app.link(box.id, "/hello")
	type version struct {
		number int
		text   string
	}
	var model []version
	linked, draft, current := true, 0, version{}
	hashOf := map[string]string{}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for step := range 250 {
		switch {
		case !linked:
			app.link(box.id, "/hello")
			linked = true
		case r.IntN(2) == 0:
			equal(t, app.call("DELETE", "/api/plugins/"+plugin.ID+"/link").StatusCode, http.StatusNoContent)
			linked, draft = false, 0
		default:
			text := fmt.Sprint(r.IntN(30))
			files := sourceOf("Hello", text)
			if hashOf[text] == "" {
				hashOf[text], _ = hashes(t, files)
			}
			equal(t, box.sendsSource(plugin.ID, plugin.Folder, files).StatusCode, http.StatusNoContent)
			same := slices.IndexFunc(model, func(v version) bool { return v.text == text })
			switch {
			case same >= 0 && model[same].number == draft:
			case same >= 0:
				current = model[same]
				model = slices.DeleteFunc(model, func(v version) bool { return v.number == draft })
				draft = 0
			case draft > 0:
				model[len(model)-1].text = text // the draft is the newest one
				current = model[len(model)-1]
			default:
				draft = 1
				if len(model) > 0 {
					draft = model[len(model)-1].number + 1
				}
				current = version{draft, text}
				model = append(model, current)
			}
			if len(model) > 10 {
				oldest := 0
				if model[0] == current {
					oldest = 1
				}
				model = slices.Delete(model, oldest, oldest+1)
			}
		}
		rows, err := s.db.Query(t.Context(), `SELECT number, hash FROM versions ORDER BY number`)
		check(t, err)
		got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
			Number int
			Hash   string
		}])
		check(t, err)
		right := len(got) == len(model)
		for i := 0; right && i < len(got); i++ {
			right = got[i].Number == model[i].number && got[i].Hash == hashOf[model[i].text]
		}
		if !right {
			t.Fatalf("after step %d, the versions are %v and not %v", step, got, model)
		}
		if current.number > 0 {
			var number int
			check(t, s.db.QueryRow(t.Context(), `SELECT version FROM plugins`).Scan(&number))
			equal(t, number, current.number)
		}
	}
	// What the server keeps is enough for the same build.
	var archive []byte
	var hash string
	check(t, s.db.QueryRow(t.Context(), `SELECT source, plugins.hash FROM versions JOIN plugins ON version = number`).Scan(&archive, &hash))
	source, err := bundle.Read(archive)
	check(t, err)
	built, err := source.Build()
	check(t, err)
	equal(t, built.Hash, hash)
	equal(t, app.call("GET", "/api/plugins/"+plugin.ID+"/"+hash).body, string(built.App))
}

// TestModBecomesAPlugin has a database from before there were plugins.
func TestModBecomesAPlugin(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	s.stop()
	s.sql(`DROP TABLE versions`)
	s.sql(`ALTER TABLE plugins DROP version, DROP draft`)
	s.sql(`ALTER TABLE plugins RENAME TO mods`)
	s.sql(`DROP TABLE plugin_hosts`)
	s.sql(`ALTER TABLE mods DROP server_hash, DROP server_code, DROP server_yes`)
	s.sql(`DELETE FROM schema_version WHERE version >= 12`)
	s.sql(`INSERT INTO mods (owner, name, machine, folder, api, hash, code, changed, error)
		SELECT owner, 'Clock', id, '/clock', 1, '0123456789abcdef', 'the old build', now(), 'broken' FROM machines`)
	s.start()
	check(t, box.tryConnect())
	plugins := app.followPlugins()
	eventually(t, 5*time.Second, "the mod is there without its link", func() bool {
		list := plugins()
		return len(list) == 1 && !list[0].Linked && list[0].Error == nil && list[0].API == 1 &&
			box.plugins.Load() != nil && len(*box.plugins.Load()) == 0
	})
	id := plugins()[0].ID
	equal(t, app.call("GET", "/api/plugins/"+id+"/0123456789abcdef").body, "the old build")

	// The person links its folder again, which has a plugin.json by then.
	equal(t, app.link(box.id, "/clock").ID, id)
	equal(t, box.sendsSource(id, "/clock", sourceOf("Clock", "new")).StatusCode, http.StatusNoContent)
	eventually(t, time.Second, "the same plugin is new", func() bool { return plugins()[0].API == 2 && plugins()[0].Linked })
}

// TestManyPlugins has lists that are longer than what a runner takes in one record.
func TestManyPlugins(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	s.sql(`INSERT INTO plugins (owner, name, machine, folder, error)
		SELECT owner, 'm', id, '/' || n, repeat('x', 8000) FROM machines, generate_series(1, 100) n`)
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
	equal(t, plugin.Folder, folder)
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

	// A failed build keeps the last one, and linking again brings the error again.
	save("index.ts", "export default (")
	plugins = app.followPlugins()
	failed := func() bool {
		list := plugins()
		return len(list) == 1 && list[0].Linked && strings.Contains(text(list[0].Error), "index.ts:1:16") && list[0].Hash != nil
	}
	eventually(t, 5*time.Second, "the error", failed)
	equal(t, app.call("DELETE", "/api/plugins/"+plugin.ID+"/link").StatusCode, http.StatusNoContent)
	app.link(m.id, "~/hello")
	eventually(t, 5*time.Second, "the error after the next link", failed)

	check(t, os.RemoveAll(folder))
	eventually(t, 5*time.Second, "the folder is gone", func() bool {
		list := plugins()
		return len(list) == 1 && strings.Contains(text(list[0].Error), "does not exist") && list[0].Hash != nil
	})
	if strings.Count(r.log.String(), "could not send") > 1 { // while the server was down
		t.Error("the runner had requests that failed")
	}
}
