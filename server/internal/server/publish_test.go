package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/bundle"
)

// sides is the body of a yes.
func sides(main, to string) string {
	b, _ := json.Marshal(map[string]string{"main": main, "to": to})
	return string(b)
}

func (a testApp) backTo(id, main, to string) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/plugins/"+id+"/back", sides(main, to))
}

// changes returns what the linked folder would change, or an earlier state.
func (a testApp) changes(id, commit string) pluginChanges {
	a.s.t.Helper()
	path := "/api/plugins/" + id + "/changes"
	if commit != "" {
		path += "?commit=" + commit
	}
	res := a.call("GET", path)
	equal(a.s.t, res.StatusCode, http.StatusOK)
	var c pluginChanges
	check(a.s.t, json.Unmarshal([]byte(res.body), &c))
	return c
}

func (a testApp) publishes(id string, c pluginChanges) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/plugins/"+id+"/publish", sides(c.Main, c.To))
}

func (a testApp) history(id string) []pluginState {
	a.s.t.Helper()
	res := a.call("GET", "/api/plugins/"+id+"/history")
	equal(a.s.t, res.StatusCode, http.StatusOK)
	var q struct{ States []pluginState }
	check(a.s.t, json.Unmarshal([]byte(res.body), &q))
	return q.States
}

// summary has one text for each file that changes.
func (c pluginChanges) summary() string {
	var all []string
	for _, f := range c.Files {
		all = append(all, f.Change+" "+f.Path)
	}
	return strings.Join(all, ", ")
}

func TestPublishAndGoBack(t *testing.T) {
	s := newServer(t, "ada,alan")
	app, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()
	runs := func(what string, want map[string]string) {
		t.Helper()
		eventually(t, 2*time.Second, what, func() bool { return app.runs(list, want) })
	}
	sends := func(files map[string]string) {
		t.Helper()
		equal(t, box.sendsSource("clock", "/other-name", files).StatusCode, http.StatusNoContent)
	}

	// The first plugin of a person without a repo. Its folder can have another name.
	app.link(box.id, "/clock")
	equal(t, pluginIn(t, app.call("PATCH", "/api/plugins/clock", placeOf(box.id, "/other-name"))).ID, "clock")
	equal(t, app.call("GET", "/api/plugins/clock/changes").refusedWith(), "no_source")
	equal(t, app.publishes("clock", pluginChanges{}).refusedWith(), "no_source")
	equal(t, len(app.history("clock")), 0)
	sends(sourceOf("Clock", "one"))
	first := app.changes("clock", "")
	equal(t, first.summary(), "added index.ts, added plugin.json")
	equal(t, first.Main, "")
	equal(t, first.Files[0].Diff, "--- a\n+++ b\n@@ -0,0 +1 @@\n+export default \"one\"\n\\ No newline at end of file\n")
	equal(t, strings.Join(first.Parts, " "), "app")

	// The yes counts for what the person has seen, and not for a later save.
	sends(sourceOf("Clock", "two"))
	equal(t, app.publishes("clock", first).refusedWith(), "plugin_changed")
	equal(t, alan.publishes("clock", first).refusedWith(), "no_source")
	equal(t, alan.call("GET", "/api/plugins/clock/changes").refusedWith(), "no_plugin")
	equal(t, alan.call("GET", "/api/plugins/clock/history").refusedWith(), "no_plugin")
	equal(t, app.call("POST", "/api/plugins/clock/publish", "{").refusedWith(), "bad_request")

	// The files of another folder are none that the person could mean, although their build goes on running.
	seen := app.changes("clock", "")
	equal(t, app.call("PATCH", "/api/plugins/clock", placeOf(box.id, "/third")).StatusCode, http.StatusOK)
	runs("the last build stays", map[string]string{"clock": "two"})
	equal(t, app.publishes("clock", seen).refusedWith(), "no_source")
	equal(t, app.call("PATCH", "/api/plugins/clock", placeOf(box.id, "/other-name")).StatusCode, http.StatusOK)
	sends(sourceOf("Clock", "two"))
	equal(t, app.publishes("clock", seen).StatusCode, http.StatusNoContent)
	equal(t, app.publishes("clock", app.changes("clock", "")).refusedWith(), "no_change")
	g := box.git().clone()
	equal(t, g.run("ls-tree", "-r", "--name-only", "origin/main"), "plugins/clock/index.ts\nplugins/clock/plugin.json")
	equal(t, g.run("log", "-1", "--format=%an: %s", "origin/main"), "Hyperspanner: Publish the plugin clock")

	// Another plugin comes from a branch, which also gives this one files that the folder cannot show.
	files := pluginFiles("notes", "note")
	files["plugins/clock/.gitignore"] = "node_modules\n"
	files["plugins/clock/lib/old.ts"] = "export const old = 1;"
	files["projects/shop/project.json"] = `{"repos": ["https://github.com/example/shop"]}`
	before := app.changes("clock", "")
	branch := g.commit(files)
	g.run("push", "origin", "HEAD:change")
	equal(t, app.says("change", branch).StatusCode, http.StatusOK)
	runs("both run", map[string]string{"clock": "two", "notes": "note"})
	equal(t, app.place("shop", box.id).StatusCode, http.StatusNoContent)
	projects := app.followProjects()
	stays := func(what string) {
		t.Helper()
		if got := placesOf(projects()); !maps.Equal(got, map[string]string{"shop": box.id}) {
			t.Errorf("the projects %s: %v", what, got)
		}
	}
	eventually(t, 2*time.Second, "the project is on its machine", func() bool { return placesOf(projects())["shop"] == box.id })
	sends(sourceOf("Clock", "three"))
	now := app.changes("clock", "")
	equal(t, now.summary(), "changed index.ts, removed lib/old.ts")
	before.To = now.To
	equal(t, app.publishes("clock", before).refusedWith(), "plugin_changed") // main has moved
	equal(t, app.publishes("clock", now).StatusCode, http.StatusNoContent)
	projects = app.followProjects() // a new list from the server
	eventually(t, 2*time.Second, "the project is still there", func() bool { return len(projects()) == 1 })
	stays("after a publication")
	g.run("fetch", "origin")
	equal(t, g.run("ls-tree", "-r", "--name-only", "origin/main", "plugins/clock"), "plugins/clock/.gitignore\nplugins/clock/index.ts\nplugins/clock/plugin.json")

	// The history has the states of this plugin only.
	states := app.history("clock")
	equal(t, len(states), 3)
	equal(t, states[0].Current, true)
	equal(t, states[1].Author+": "+states[1].Text, "Ada: A change")
	equal(t, states[1].Commit, branch)
	equal(t, states[2].Current, false)
	equal(t, len(app.history("notes")), 1)

	// Going back ends the link, and the other plugin stays as it is.
	old := app.changes("clock", states[2].Commit)
	equal(t, old.summary(), "changed index.ts")
	equal(t, old.State.Commit, old.To)
	equal(t, app.changes("clock", states[0].Commit).State.Current, true)
	for commit, code := range map[string]string{strings.Repeat("1", 40): "no_state", "main": "no_state", states[0].Commit: "no_change"} {
		equal(t, app.backTo("clock", old.Main, commit).refusedWith(), code)
	}
	equal(t, app.backTo("notes", old.Main, states[2].Commit).refusedWith(), "no_state")
	equal(t, app.backTo("none", old.Main, states[2].Commit).refusedWith(), "no_plugin")
	equal(t, app.backTo("clock", branch, old.To).refusedWith(), "plugin_changed")
	equal(t, app.call("GET", "/api/plugins/clock/changes?commit="+strings.Repeat("1", 40)).refusedWith(), "no_state")
	runs("the folder runs", map[string]string{"clock": "three", "notes": "note"})
	equal(t, app.backTo("clock", old.Main, old.To).StatusCode, http.StatusNoContent)
	runs("the earlier state runs", map[string]string{"clock": "two", "notes": "note"})
	projects = app.followProjects()
	eventually(t, 2*time.Second, "the project is there after going back", func() bool { return len(projects()) == 1 })
	stays("after going back")
	eventually(t, time.Second, "the runner hears that the link has ended", func() bool { return box.plugins.Load() != nil && len(*box.plugins.Load()) == 0 })
	equal(t, box.sendsSource("clock", "/other-name", sourceOf("Clock", "four")).refusedWith(), "no_plugin")
	equal(t, len(app.history("clock")), 4)
	equal(t, strings.HasPrefix(app.history("clock")[0].Text, "Take the plugin clock back to how it was on 2"), true)
	g.run("fetch", "origin")
	equal(t, g.run("rev-parse", "origin/main:plugins/clock"), g.run("rev-parse", states[2].Commit+":plugins/clock"))
	equal(t, g.run("rev-parse", "origin/main^"), old.Main)
	g.checkRepo()
}

func TestPublishWithPackages(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	app.link(box.id, "/clock")
	files := sourceOf("Clock", "")
	files["index.ts"] = `import text from "left"; export default text`
	files["node_modules/left/package.json"] = `{"name": "left", "main": "index.js"}`
	files["node_modules/left/index.js"] = `module.exports = "left"`
	send := func() {
		t.Helper()
		equal(t, box.sendsSource("clock", "/clock", files).StatusCode, http.StatusNoContent)
	}
	send()
	c := app.changes("clock", "")
	equal(t, c.summary(), "added index.ts, added plugin.json")
	equal(t, c.Problem, bundle.ErrNoLock.Error())
	res := app.publishes("clock", c)
	equal(t, res.refusedWith(), "bad_source")
	equal(t, strings.Contains(res.body, "package-lock.json"), true)

	files["package-lock.json"] = `{"packages": {"": {"name": "clock"}, "node_modules/left": {"version": "1.0.0"}, "node_modules/a/node_modules/left": {"version": "1.0.0"}}}`
	files["image.png"] = "\x89PNG\x00"
	send()
	c = app.changes("clock", "")
	equal(t, c.Problem, "")
	equal(t, fmt.Sprint(c.Packages), "[{left  1.0.0}]")
	equal(t, c.Files[0], fileChange{Path: "image.png", Change: "added", Hidden: true})
}

func TestTurnedOff(t *testing.T) {
	s := newServer(t, "ada,alan")
	app, other, alan := s.signIn("ada", "Mac"), s.signIn("ada", "Second Mac"), s.signIn("alan", "Mac")
	box := app.addMachine("box").join().connect()
	lists := []func() []Plugin{app.followPlugins(), other.followPlugins()}
	app.link(box.id, "/clock")
	files := sourceOf("Clock", "one")
	files["plugin.json"] = `{"name": "Clock", "api": 2, "app": "index.ts", "server": "server.ts"}`
	files["server.ts"] = signsAs("clock")
	equal(t, box.sendsSource("clock", "/clock", files).StatusCode, http.StatusNoContent)
	equal(t, app.call("POST", "/api/plugins/clock/server", placeOf(box.id, "/clock")).StatusCode, http.StatusNoContent)
	signs := newSigns(t)
	host := newPluginHost(s, s.pluginHostToken("ada"), signs.env())
	isOff := func(what string, off bool) {
		t.Helper()
		for _, list := range lists {
			eventually(t, 2*time.Second, what, func() bool {
				l := list()
				return len(l) == 1 && l[0].Off == off && (l[0].Hash == nil) == off && (l[0].Server == nil) == off && l[0].Changed != nil
			})
		}
		if !off {
			signs.goesOn(t, "clock")
			return
		}
		eventually(t, 5*time.Second, what+" on the server", func() bool {
			since := time.Now()
			time.Sleep(400 * time.Millisecond)
			return len(signs.of("clock", since)) == 0
		})
	}
	isOff("it runs", false)
	const stored = "/plugins/clock/store/value?key=alarm"
	equal(t, s.asPluginHost(host.pluginKeyOnceJoined(), "PUT", stored, `"7:30"`).StatusCode, http.StatusNoContent)
	keepsStore := func() {
		t.Helper()
		equal(t, s.asPluginHost(host.pluginKey(), "GET", stored, "").body, `{"value":"7:30"}`)
	}
	shown := lists[0]()[0]
	code := "/api/plugins/clock/" + *shown.Hash
	equal(t, app.call("GET", code).StatusCode, http.StatusOK)

	equal(t, alan.call("POST", "/api/plugins/clock/off").refusedWith(), "no_plugin")
	equal(t, app.call("POST", "/api/plugins/clock/off").StatusCode, http.StatusNoContent)
	equal(t, app.call("POST", "/api/plugins/clock/off").StatusCode, http.StatusNoContent)
	isOff("it is off", true)
	equal(t, app.call("GET", code).refusedWith(), "no_plugin")
	equal(t, app.callsPart(shown, "echo", "[]"), "no_server_part")

	// Neither a new build nor a publication turns it on.
	files["index.ts"] = `export default "two"`
	equal(t, box.sendsSource("clock", "/clock", files).StatusCode, http.StatusNoContent)
	equal(t, app.publishes("clock", app.changes("clock", "")).StatusCode, http.StatusNoContent)
	isOff("it is still off", true)
	equal(t, app.call("DELETE", "/api/plugins/clock/link").StatusCode, http.StatusNoContent)
	isOff("it is off without the link too", true)
	equal(t, app.call("POST", "/api/plugins/clock/on").StatusCode, http.StatusNoContent)
	isOff("it runs again", false)
	keepsStore()

	// Going back ends the link, and the plugin keeps its store too.
	app.link(box.id, "/clock")
	files["index.ts"] = `export default "three"`
	equal(t, box.sendsSource("clock", "/clock", files).StatusCode, http.StatusNoContent)
	now := app.changes("clock", "")
	equal(t, app.publishes("clock", now).StatusCode, http.StatusNoContent)
	states := app.history("clock")
	equal(t, app.backTo("clock", states[0].Commit, states[1].Commit).StatusCode, http.StatusNoContent)
	isOff("the earlier state runs", false)
	equal(t, lists[0]()[0].Folder == nil, true)
	keepsStore()

	// A page does the same.
	pages := s.openPages("ada")
	pages.signIn("ada")
	pages.open("/plugins", "Clock", "Turned on")
	pages.goes("/plugins", "/plugins/clock/off")
	pages.open("/plugins", "Turned off")
	isOff("the page has turned it off", true)
	pages.refuses(refusedNoPlugin, "/plugins/none/off")

	// A plugin that the person has removed and installs again is on.
	equal(t, app.call("DELETE", "/api/plugins/clock").StatusCode, http.StatusNoContent)
	app.link(box.id, "/clock")
	eventually(t, time.Second, "it is on", func() bool { l := lists[0](); return len(l) == 1 && !l[0].Off })
}
