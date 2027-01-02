package server

import (
	"bytes"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func (a testApp) followRequests() func() []pluginRequest { return follow[pluginRequest](a, "requests") }

// looksAt returns what the yes to a branch would change, as the app shows it.
func (a testApp) looksAt(branch string) (c branchChanges) {
	a.s.t.Helper()
	res := a.call("GET", "/api/repo/changes?"+url.Values{"branch": {branch}}.Encode())
	if res.StatusCode != http.StatusOK {
		a.s.t.Fatalf("the changes of %s: %s", branch, res.body)
	}
	check(a.s.t, json.Unmarshal([]byte(res.body), &c))
	return c
}

func (a testApp) refuses(branch, commit string) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]string{"branch": branch, "commit": commit})
	return a.call("POST", "/api/repo/refuse", string(body))
}

func (a testApp) answersLink(machine, folder string, yes bool) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]any{"machine": machine, "folder": folder, "yes": yes})
	return a.call("POST", "/api/link-requests/answer", string(body))
}

// pluginList is the answer of list_plugins.
type pluginList struct {
	Clone               string
	Plugins             []pluginForAgent
	WaitingForThePerson []requestForAgent
	LastAnswers         []personsAnswer
}

func (a *agent) plugins() (list pluginList) {
	a.t.Helper()
	check(a.t, json.Unmarshal([]byte(a.must("list_plugins", args{})), &list))
	return list
}

// clones runs the command of list_plugins in a shell, as an agent does, on a machine where nobody has logged in.
func (b *box) clones(command string) *testGit {
	b.t.Helper()
	home := b.t.TempDir()
	check(b.t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n\tname = Agent\n\temail = agent@example.com\n"), 0o600))
	g := &testGit{t: b.t, runner: &testRunner{key: b.key()}, home: home, dir: filepath.Join(home, "repo")}
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	if out, err := cmd.CombinedOutput(); err != nil {
		b.t.Fatalf("%s: %v\n%s", command, err, out)
	}
	return g
}

// saysOnMachine is the code of a machine part with the function "text".
func saysOnMachine(text string) string {
	return fmt.Sprintf(`import { addFunction } from "hyperspanner/program";
export default () => addFunction("text", () => %q);`, text)
}

// An agent changes a plugin whose first machine is gone, and nothing of its branch runs before the yes.
func TestAgentChangesAPlugin(t *testing.T) {
	s := newServer(t, "ada")
	app, seen := s.signIn("ada", "Mac"), newSigns(t)
	list, requests := app.followPlugins(), app.followRequests()
	host := newPluginHost(s, s.pluginHostToken("ada"), seen.env())
	eventually(t, 5*time.Second, "the plugin host is there", func() bool { return strings.Contains(host.log.String(), "connected to the server") })
	files := func(text string) map[string]string {
		return inRepo("clock", map[string]string{
			"plugin.json": `{"name": "Clock", "api": 2, "app": "index.ts", "server": "server.ts", "machine": "machine.ts"}`,
			"index.ts":    fmt.Sprintf("export default %q", text),
			"server.ts":   signsAs(text),
			"machine.ts":  saysOnMachine(text),
		})
	}
	first := app.addMachine("first").join()
	g := first.git().clone()
	g.commit(files("one"))
	g.accepts(app)
	seen.goesOn(t, "one")
	equal(t, app.call("DELETE", "/api/machines/"+first.id).StatusCode, http.StatusNoContent)

	box := app.newBox("box") // which may not reach the others
	box.open(app, "me")
	me := box.agent("me")
	known := me.plugins()
	equal(t, fmt.Sprint(known.Plugins), "[{clock Clock true false   false}]")
	equal(t, len(known.WaitingForThePerson), 0)
	equal(t, fmt.Sprint(known.LastAnswers[0].Branch, known.LastAnswers[0].Yes), "changetrue")
	if strings.Contains(known.Clone, box.key()) {
		t.Error("the command has the key")
	}

	g = box.clones(known.Clone)
	g.run("switch", "--create", "two")
	push := func(text string) string {
		t.Helper()
		commit := g.commit(files(text))
		out := serverText.ReplaceAllString(g.run("push", "origin", "two")+"\n", "$1\n")
		if !strings.Contains(out, "The person has to agree: their app now shows them the branch “two”.") || !strings.Contains(out, "list_plugins") {
			t.Errorf("git prints\n%s", out)
		}
		eventually(t, 2*time.Second, "the app has the request", func() bool { return len(requests()) == 1 && requests()[0].Commit == commit })
		q := requests()[0]
		equal(t, q.Branch, "two")
		equal(t, q.Machine, box.id)
		equal(t, q.MachineName, "box")
		return commit
	}
	// still checks that only this version runs, in the app, on the server and on the machine.
	still := func(text string, others ...string) {
		t.Helper()
		seen.goesOn(t, text)
		for _, other := range others {
			equal(t, len(seen.of(other, time.Time{})), 0)
		}
		if !app.runs(list, map[string]string{"clock": text}) {
			t.Errorf("the app does not run %s", text)
		}
		equal(t, app.callsOn(Plugin{ID: "clock"}, box.id, "text", "[]"), fmt.Sprintf(`{"value":%q}`, text))
	}
	two := push("two")
	look := app.looksAt("two")
	equal(t, look.Commit, two)
	three := push("three") // while the first request waits
	still("one", "two", "three")
	waiting := me.plugins().WaitingForThePerson
	equal(t, len(waiting), 1)
	equal(t, waiting[0].Branch+waiting[0].Commit+waiting[0].State, "two"+three+branchAhead)

	// Neither answer counts for a commit that the person has not seen.
	equal(t, app.accepts("two", look.Commit, look.Main).refusedWith(), "other_commit")
	equal(t, app.refuses("two", look.Commit).refusedWith(), "other_commit")
	equal(t, app.refuses("two", three).StatusCode, http.StatusNoContent)
	equal(t, app.refuses("two", three).StatusCode, http.StatusNoContent) // as in another app
	eventually(t, 2*time.Second, "the request has gone", func() bool { return len(requests()) == 0 })
	still("one", "two", "three")
	known = me.plugins()
	equal(t, len(known.WaitingForThePerson), 0)
	equal(t, len(known.LastAnswers), 2)
	equal(t, known.LastAnswers[0].Commit, three)
	equal(t, known.LastAnswers[0].Yes, false)

	// The agent can go on with the branch, which then asks again.
	four := push("four")
	look = app.looksAt("two")
	equal(t, app.accepts("two", look.Commit, look.Main).StatusCode, http.StatusOK)
	eventually(t, 2*time.Second, "the app runs it", func() bool { return app.runs(list, map[string]string{"clock": "four"}) })
	seen.goesOn(t, "four", "one")
	still("four", "two", "three")
	known = me.plugins()
	equal(t, known.LastAnswers[0].Commit, four)
	equal(t, known.LastAnswers[0].Yes, true)

	// It can also take a request back.
	push("five")
	g.run("push", "origin", "--delete", "two")
	eventually(t, 2*time.Second, "the request has gone", func() bool { return len(requests()) == 0 })
	equal(t, len(me.plugins().LastAnswers), 3)

	// Nor does a machine part run that main has never had.
	g.commit(inRepo("fresh", map[string]string{"plugin.json": `{"name": "Fresh", "api": 2, "machine": "machine.ts"}`, "machine.ts": saysOnMachine("fresh")}))
	g.run("push", "origin", "HEAD:fresh")
	fresh := func() string { return app.callsOn(Plugin{ID: "fresh"}, box.id, "text", "[]") }
	equal(t, fresh(), "no_machine_part")
	look = app.looksAt("fresh")
	equal(t, app.accepts("fresh", look.Commit, look.Main).StatusCode, http.StatusOK)
	equal(t, fresh(), `{"value":"fresh"}`)
}

// What the person sees has all that the yes changes.
func TestWholeDifference(t *testing.T) {
	archive := packedPackage(`module.exports = "left"`)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(archive) }))
	defer registry.Close()
	sum := sha512.Sum512(archive)
	s := newServerWith(t, "ada,alan", map[string]string{"HYPERSPANNER_NPM_REGISTRY": registry.URL})
	app := s.signIn("ada", "Mac")
	g := app.addMachine("box").join().git().clone()
	g.commit(pluginFiles("clock", "one"))
	g.commit(pluginFiles("notes", "one"))
	g.commit(map[string]string{"projects/shop/project.json": `{"repos": ["https://example.com/shop.git"]}`, "personal/a.md": "a\n", "run.sh": "echo\n"})
	g.accepts(app)
	main := g.run("rev-parse", "HEAD")
	g.run("rm", "-r", "--quiet", "plugins/notes")
	g.commit(pluginFiles("clock", "two"))
	g.commit(inRepo("new", map[string]string{
		"plugin.json":       `{"name": "New", "api": 2, "app": "index.ts", "server": "server.ts", "machine": "machine.ts"}`,
		"index.ts":          "export default 1",
		"machine.ts":        "export default () => {}",
		"server.ts":         "export default () => {}",
		"package-lock.json": `{"packages": {"": {"name": "new"}, "node_modules/left": {"version": "1.0.0", "resolved": "https://registry.npmjs.org/left/-/left-1.0.0.tgz", "integrity": "sha512-` + base64.StdEncoding.EncodeToString(sum[:]) + `"}}}`,
		".env":              "A=1\n",
	}))
	check(t, os.Chmod(filepath.Join(g.dir, "run.sh"), 0o700))
	check(t, os.Symlink("/etc/passwd", filepath.Join(g.dir, "personal/link")))
	last := g.commit(map[string]string{
		"projects/shop/project.json": `{"repos": ["https://example.com/other.git"]}`,
		"projects/site/notes.md":     "x", "projects/site/project.json": `{"repos": ["https://example.com/site.git"]}`,
		"image.png": "\x89PNG\x00", "empty": "",
	})
	g.run("push", "origin", "HEAD:all")
	c := app.looksAt("all")
	equal(t, c.Commit, last)
	equal(t, c.Main, main)
	equal(t, c.Machine, "box")
	equal(t, c.Problem, "")
	var files, hidden []string
	diffs := map[string]string{}
	for _, f := range c.Files {
		if f.Hidden {
			hidden = append(hidden, f.Path)
		}
		files = append(files, strings.TrimSpace(f.Path+" "+f.Change+" "+f.Kind))
		diffs[f.Path] = f.Diff
	}
	equal(t, strings.Join(files, "\n"), strings.Join([]string{
		"empty added", "image.png added", "personal/link added link", "plugins/clock/index.ts changed",
		"plugins/new/.env added", "plugins/new/index.ts added", "plugins/new/machine.ts added", "plugins/new/package-lock.json added", "plugins/new/plugin.json added", "plugins/new/server.ts added",
		"plugins/notes/index.ts removed", "plugins/notes/plugin.json removed",
		"projects/shop/project.json changed", "projects/site/notes.md added", "projects/site/project.json added", "run.sh changed file → program",
	}, "\n"))
	equal(t, diffs["image.png"], "")
	equal(t, strings.Join(hidden, " "), "image.png")
	equal(t, strings.Contains(diffs["personal/link"], "+/etc/passwd"), true)
	equal(t, strings.Contains(diffs["plugins/new/.env"], "+A=1"), true)
	equal(t, fmt.Sprint(c.Plugins), "[{clock changed [app] []} {new added [app server machine] [{left  1.0.0}]} {notes removed [] []}]")
	equal(t, len(c.Projects), 2)
	equal(t, fmt.Sprint(c.Projects[0].Name, c.Projects[0].Change, strings.Contains(strings.Join(c.Projects[0].Repos, " "), "other.git")), "shopchangedtrue")
	equal(t, c.Projects[1].Change, "added")

	equal(t, app.call("GET", "/api/repo/changes?branch=none").refusedWith(), "no_branch")
	equal(t, s.signIn("alan", "Mac").call("GET", "/api/repo/changes?branch=all").refusedWith(), "no_branch")
}

// TestDiffRoom has more text than one answer holds, and counts what it leaves out.
func TestDiffRoom(t *testing.T) {
	long := bytes.Repeat([]byte("line\n"), 100_000)
	room := newDiffRoom()
	var shown, hidden int
	for range 1000 {
		if f := compareFile("x", nil, long, false, true, room); f.Hidden {
			hidden++
		} else {
			shown++
		}
	}
	if shown == 0 || hidden == 0 || room.diffs < 0 || shown*len(long) > maxDiffs {
		t.Errorf("%d files show, and %d do not", shown, hidden)
	}
	equal(t, compareFile("y", nil, []byte("a\n"), false, true, newDiffRoom()).Hidden, false)
	equal(t, compareFile("y", nil, []byte("a\n"), false, true, room).Hidden, true)
	equal(t, compareFile("y", []byte("a"), []byte("a"), true, true, room).Hidden, false)
}

// Main can move in a way that changes what a branch would do, so the yes names both commits.
func TestBranchThatMainHasLeft(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.newBox("box")
	box.open(app, "me")
	me, runner := box.agent("me"), &testRunner{s: s, id: box.id, key: box.key()}
	early, g := runner.git().clone(), runner.git().clone()
	g.commit(pluginFiles("clock", "one"))
	g.run("push", "origin", "HEAD:first")
	old := early.commit(pluginFiles("notes", "one"))
	early.run("push", "origin", "HEAD:early")
	look := app.looksAt("early")
	equal(t, look.Problem, "")
	equal(t, app.says("first", g.run("rev-parse", "HEAD")).StatusCode, http.StatusOK)
	equal(t, app.accepts("early", old, look.Main).refusedWith(), "other_main")
	look = app.looksAt("early")
	equal(t, strings.Contains(look.Problem, "--allow-unrelated-histories"), true)
	equal(t, look.Plugins[0].ID+look.Plugins[0].Change, "clockremoved")
	equal(t, app.accepts("early", old, look.Main).refusedWith(), "behind_main")
	equal(t, me.plugins().WaitingForThePerson[0].State, branchBehind)

	// The advice works.
	early.run("fetch", "origin")
	early.run("merge", "--allow-unrelated-histories", "--no-edit", "origin/main")
	early.run("push", "origin", "HEAD:early")
	look = app.looksAt("early")
	equal(t, look.Problem, "")
	equal(t, app.accepts("early", look.Commit, look.Main).StatusCode, http.StatusOK)
	g.run("push", "origin", "HEAD:late")
	equal(t, app.looksAt("late").Problem, "The branch main has all of this branch already.")
	equal(t, me.plugins().WaitingForThePerson[0].State, branchOnMain)
}

func TestAgentAsksForALink(t *testing.T) {
	s := newServer(t, "ada,alan")
	app, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	list, requests := app.followPlugins(), app.followRequests()
	box, other := app.newBox("box"), app.newBox("other")
	box.open(app, "me")
	other.open(app, "you")
	me, you := box.agent("me"), other.agent("you")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	write := func(name string) string {
		folder := filepath.Join(dir, name)
		check(t, os.MkdirAll(folder, 0o700))
		for file, text := range sourceOf(name, name) {
			check(t, os.WriteFile(filepath.Join(folder, file), []byte(text), 0o600))
		}
		return folder
	}
	clock := write("clock")
	check(t, os.Symlink(clock, filepath.Join(dir, "short")))
	me.refused("not a full path", "link_plugin", args{"folder": "clock"})
	me.refused("plugin.json", "link_plugin", args{"folder": dir})
	check(t, os.WriteFile(filepath.Join(dir, "plugin.json"), nil, 0o600))

	// The person sees the folder itself, whatever way to it the agent names.
	for range 2 {
		equal(t, strings.Contains(me.must("link_plugin", args{"folder": filepath.Join(dir, "short")}), "whether to link "+clock+"."), true)
	}
	eventually(t, 2*time.Second, "the app has the request", func() bool { return len(requests()) == 1 })
	q := requests()[0]
	equal(t, q.Folder, clock)
	equal(t, q.Machine+q.Session, box.id+"me")
	time.Sleep(time.Second)
	equal(t, len(list()), 0)
	equal(t, me.plugins().WaitingForThePerson[0].Folder, clock)
	equal(t, len(you.plugins().WaitingForThePerson), 0) // its folders are not for other machines

	equal(t, alan.answersLink(box.id, clock, true).refusedWith(), "no_machine")
	equal(t, app.answersLink(other.id, clock, true).refusedWith(), "no_request")
	equal(t, app.answersLink(box.id, clock+"/more", true).refusedWith(), "no_request")
	equal(t, app.answersLink(box.id, clock, false).StatusCode, http.StatusNoContent)
	equal(t, app.answersLink(box.id, clock, true).refusedWith(), "no_request")
	equal(t, len(list()), 0)
	said := me.plugins().LastAnswers
	equal(t, said[0].Folder, clock)
	equal(t, said[0].Yes, false)
	equal(t, len(you.plugins().LastAnswers), 0)

	me.must("link_plugin", args{"folder": clock})
	equal(t, app.answersLink(box.id, clock, true).StatusCode, http.StatusNoContent)
	eventually(t, 20*time.Second, "the plugin runs", func() bool { return app.runs(list, map[string]string{"clock": "clock"}) })
	equal(t, strings.Contains(me.must("link_plugin", args{"folder": clock}), "linked already"), true)
	known := me.plugins()
	equal(t, known.Plugins[0].Folder, clock)
	equal(t, known.LastAnswers[0].Yes, true)
	equal(t, you.plugins().Plugins[0].Folder, "")
	equal(t, you.plugins().Plugins[0].Linked, true)
	check(t, os.Mkdir(filepath.Join(dir, "two"), 0o700))
	check(t, os.Rename(write("clock2"), filepath.Join(dir, "two", "clock")))
	me.refused("linked", "link_plugin", args{"folder": filepath.Join(dir, "two", "clock")})

	// The person can link the folder by themselves, and can remove a machine that asks.
	notes := write("notes")
	me.must("link_plugin", args{"folder": notes})
	app.link(box.id, notes)
	equal(t, me.plugins().LastAnswers[0].Folder, notes)
	eventually(t, 2*time.Second, "nothing waits", func() bool { return len(requests()) == 0 })
	you.must("link_plugin", args{"folder": write("third")})
	eventually(t, 2*time.Second, "the other machine asks", func() bool { return len(requests()) == 1 })
	equal(t, app.call("DELETE", "/api/machines/"+other.id).StatusCode, http.StatusNoContent)
	eventually(t, 2*time.Second, "its request has gone", func() bool { return len(requests()) == 0 })

	for n := range maxLinkRequests {
		me.must("link_plugin", args{"folder": write(fmt.Sprintf("many%d", n))})
	}
	me.refused("has not answered", "link_plugin", args{"folder": write("toomany")})
}

// TestRandomAnswers compares the requests and the answers with a model, over pushes, deletions, links and answers in any order.
func TestRandomAnswers(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	boxes := []*testRunner{app.addMachine("a").join(), app.addMachine("b").join()}
	var gits []*testGit
	for _, b := range boxes {
		gits = append(gits, b.git().clone())
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("the seed is %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	type at struct{ machine, commit string }
	branches, waits := map[string]at{}, map[string]bool{}
	folders := []map[string]bool{{}, {}} // that wait, by machine
	linked := map[string]string{}        // the folders, by plugin
	main := ""
	var answers []string // the newest one first
	said := func(machine int, what string, yes bool) {
		answers = slices.Insert(answers, 0, fmt.Sprintf("%s%v%d", what, yes, machine))
	}
	index := func(id string) int { return slices.IndexFunc(boxes, func(b *testRunner) bool { return b.id == id }) }
	for step := range 120 {
		m, branch := r.IntN(2), fmt.Sprintf("branch%d", r.IntN(3))
		id := fmt.Sprintf("plugin%d", r.IntN(4))
		folder := fmt.Sprintf("/%d/%s", r.IntN(2), id)
		g, was := gits[m], branches[branch]
		switch action := r.IntN(9); {
		case action < 3: // a push, sometimes from an old main
			if r.IntN(3) > 0 && main != "" {
				g.run("fetch", "origin")
				g.run("switch", "--detach", "--quiet", "origin/main")
			}
			commit := g.commit(map[string]string{"notes.md": fmt.Sprint(step)})
			g.run("push", "--force", "origin", "HEAD:refs/heads/"+branch)
			branches[branch], waits[branch] = at{boxes[m].id, commit}, true
		case action == 3 && was.commit != "" && r.IntN(2) == 0:
			g.run("push", "origin", "--delete", branch)
			delete(branches, branch)
			delete(waits, branch)
		case action == 4:
			code := app.refuses(branch, strings.Repeat("1", 40)).refusedWith()
			if was.commit == "" {
				equal(t, code, "no_branch")
				break
			}
			equal(t, code, "other_commit")
			equal(t, app.refuses(branch, was.commit).StatusCode, http.StatusNoContent)
			if waits[branch] {
				said(index(was.machine), branch+was.commit, false)
			}
			delete(waits, branch)
		case action == 5 && was.commit != "":
			look := app.looksAt(branch)
			equal(t, look.Main, main)
			code := app.accepts(branch, look.Commit, look.Main).refusedWith()
			equal(t, code == "", look.Problem == "")
			if code == "" {
				said(index(was.machine), branch+was.commit, true)
				main = was.commit
				delete(branches, branch)
				delete(waits, branch)
			}
		case action == 6:
			body, _ := json.Marshal(map[string]any{"by": map[string]string{"session": "me"}, "folder": folder})
			res := testApp{s: s, token: boxes[m].key}.call("POST", "/api/runner/link-requests", string(body))
			mine := fmt.Sprint(m, folder)
			switch linked[id] {
			case "":
				equal(t, res.body, `{"linked":false}`+"\n")
				folders[m][folder] = true
			case mine:
				equal(t, res.body, `{"linked":true}`+"\n")
			default:
				equal(t, res.StatusCode, http.StatusConflict)
			}
		case action == 7:
			yes := r.IntN(2) == 0
			code := app.answersLink(boxes[m].id, folder, yes).refusedWith()
			switch {
			case !folders[m][folder]:
				equal(t, code, "no_request")
			case yes && linked[id] != "": // another folder of this name was linked since
				equal(t, code == "", false)
			default:
				equal(t, code, "")
				said(m, folder, yes)
				delete(folders[m], folder)
				if yes {
					linked[id] = fmt.Sprint(m, folder)
				}
			}
		case action == 8 && linked[id] != "":
			equal(t, app.call("DELETE", "/api/plugins/"+id).StatusCode, http.StatusNoContent)
			delete(linked, id)
		}
		answers = answers[:min(len(answers), keptAnswers)]

		for i, b := range boxes {
			var got struct {
				Plugins  []pluginForAgent
				Requests []requestForAgent
				Answers  []personsAnswer
			}
			res := testApp{s: s, token: b.key}.call("GET", "/api/runner/all-plugins")
			check(t, json.Unmarshal([]byte(res.body), &got))
			var have, want []string
			for _, q := range got.Requests {
				have = append(have, q.Branch+q.Commit+q.Folder)
			}
			for name := range waits {
				want = append(want, name+branches[name].commit)
			}
			for f := range folders[i] {
				want = append(want, f)
			}
			slices.Sort(have)
			slices.Sort(want)
			equal(t, strings.Join(have, " "), strings.Join(want, " "))
			have, want = nil, nil
			for _, a := range got.Answers {
				have = append(have, fmt.Sprint(a.Branch+a.Commit+a.Folder, a.Yes))
			}
			for _, a := range answers {
				what, machine := a[:len(a)-1], a[len(a)-1:]
				if what[0] != '/' || machine == fmt.Sprint(i) {
					want = append(want, what)
				}
			}
			equal(t, strings.Join(have, "\n"), strings.Join(want, "\n"))
			equal(t, len(got.Plugins), len(linked))
			if t.Failed() {
				t.Fatalf("after step %d", step)
			}
		}
	}
}
