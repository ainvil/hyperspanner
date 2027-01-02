package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The runner updates the projects of its machine, and takes one off it.
// To make days pass, a test changes the times in what the runner has written down.

// keptSetup is the part of it that the tests read.
type keptSetup struct {
	Folder string
	Asked  string
	Ran    time.Time
	Failed *struct {
		Attempt string
		At      time.Time
	}
}

func (r *realRunner) keptPath() string { return filepath.Join(r.state, "setups", "kept.json") }

func (r *realRunner) kept() (kept map[string]keptSetup) {
	b, _ := os.ReadFile(r.keptPath())
	json.Unmarshal(b, &kept)
	return kept
}

// age makes what has happened on the machine so many days older. Its runner must not run.
func (r *realRunner) age(days int) {
	r.t.Helper()
	b, err := os.ReadFile(r.keptPath())
	check(r.t, err)
	var kept map[string]map[string]any
	check(r.t, json.Unmarshal(b, &kept))
	older := func(in map[string]any, field string) {
		if text, ok := in[field].(string); ok {
			at, err := time.Parse(time.RFC3339, text)
			check(r.t, err)
			in[field] = at.Add(-time.Duration(days) * 24 * time.Hour)
		}
	}
	for _, k := range kept {
		older(k, "ran")
		if failed, ok := k["failed"].(map[string]any); ok {
			older(failed, "at")
		}
	}
	b, err = json.Marshal(kept)
	check(r.t, err)
	check(r.t, os.WriteFile(r.keptPath(), b, 0o600))
}

// daysPass has the runner find that so many days have passed.
func (r *realRunner) daysPass(days int) {
	r.t.Helper()
	r.stop()
	r.age(days)
	r.start()
}

// runsNext waits until these scripts have run after those before, and checks that no other one does.
func (r *realRunner) runsNext(before *[]string, lines ...string) {
	r.t.Helper()
	*before = append(*before, lines...)
	for deadline := time.Now().Add(20 * time.Second); len(r.ran()) < len(*before) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	time.Sleep(1500 * time.Millisecond) // the runner looks each second
	r.hasRun(*before...)
}

func (a testApp) updates(project string) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/projects/"+project+"/update", "")
}

// updatesEvery sets how often a project updates itself, or the projects without a time of their own if there is no name.
func (a testApp) updatesEvery(project, value string) {
	a.s.t.Helper()
	if project == "" {
		equal(a.s.t, a.call("PATCH", "/api/settings", `{"updateEvery":`+value+`}`).StatusCode, http.StatusOK)
	} else {
		equal(a.s.t, a.call("PATCH", "/api/projects/"+project, `{"updateEvery":`+value+`}`).StatusCode, http.StatusNoContent)
	}
}

// statesOf says for each project how it stands, with a mark if it is out of date or waits for the agents.
func statesOf(projects []Project) map[string]string {
	all := map[string]string{}
	for _, p := range projects {
		if p.Machine == nil || p.Setup == nil {
			continue
		}
		all[p.Name] = p.Setup.State
		if p.Setup.OutOfDate {
			all[p.Name] += " old"
		}
		if p.Setup.WaitsSince != nil {
			all[p.Name] += " waiting"
		}
	}
	return all
}

func stands(t *testing.T, list func() []Project, want map[string]string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !maps.Equal(statesOf(list()), want); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the projects are %v, want %v", statesOf(list()), want)
		}
	}
}

// noting writes a script for each path, which writes down that it has run.
func (g *testGit) noting(paths ...string) {
	g.t.Helper()
	for _, path := range paths {
		g.scripts(map[string]string{path: "echo " + strings.TrimPrefix(path, "projects/") + " >>~/ran\n"})
	}
}

// updated is a machine on which the projects a, b and off are set up. The project off does not update itself.
func updated(t *testing.T, app testApp, r *realRunner, id string) (g *testGit, list func() []Project, ran *[]string) {
	t.Helper()
	host := newGitHost(t, "code")
	check(t, os.WriteFile(filepath.Join(filepath.Dir(r.state), ".gitconfig"), fmt.Appendf(nil, "[url %q]\n\tinsteadOf = %s/\n", host.root+"/", host.URL), 0o600))
	g = app.addMachine("git").join().git().clone()
	list = app.followProjects()
	g.noting("personal/setup", "personal/update", "projects/a/setup", "projects/a/update", "projects/b/setup", "projects/off/setup", "projects/off/update")
	files := map[string]string{"shared/file": "one"}
	for _, name := range []string{"a", "b", "off"} {
		files["projects/"+name+"/project.json"] = host.project(0, "code")
	}
	g.commit(files)
	g.accepts(app)
	app.updatesEvery("off", `"never"`)
	for _, name := range []string{"a", "b", "off"} {
		equal(t, app.place(name, id).StatusCode, http.StatusNoContent)
	}
	ran = &[]string{}
	r.runsNext(ran, "personal/setup", "a/setup", "b/setup", "off/setup")
	stands(t, list, map[string]string{"a": "done", "b": "done", "off": "done"})
	return g, list, ran
}

func TestProjectUpdates(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	b := app.newBox("box")
	g, list, ran := updated(t, app, b.realRunner, b.id)
	done := map[string]string{"a": "done", "b": "done", "off": "done"}

	b.daysPass(6)
	b.runsNext(ran)
	b.daysPass(1)
	b.runsNext(ran, "personal/update", "a/update", "b/setup") // b has no script for updates
	b.daysPass(2)
	app.updatesEvery("a", "2")
	b.runsNext(ran, "a/update")
	equal(t, app.call("PATCH", "/api/settings", `{"personalUpdateEvery":1,"updateEvery":3}`).body, `{"sleepAfter":30,"updateEvery":3,"personalUpdateEvery":1}`+"\n")
	b.runsNext(ran, "personal/update")
	equal(t, app.call("PATCH", "/api/settings", `{"personalUpdateEvery":null}`).body, `{"sleepAfter":30,"updateEvery":3,"personalUpdateEvery":null}`+"\n")
	app.updatesEvery("a", "null")

	// A change runs only where updates are on.
	g.commit(map[string]string{"projects/a/new": "1", "projects/off/new": "1"})
	g.accepts(app)
	b.runsNext(ran, "a/setup")
	stands(t, list, map[string]string{"a": "done", "b": "done", "off": "done old"})
	b.daysPass(1)
	b.runsNext(ran, "b/setup")

	// The person's request is for setup after a change, and for update otherwise.
	equal(t, app.updates("off").StatusCode, http.StatusNoContent)
	b.runsNext(ran, "off/setup")
	stands(t, list, done)
	equal(t, app.updates("off").StatusCode, http.StatusNoContent)
	b.runsNext(ran, "off/update")

	// A shared folder can be in use by each project, so all are out of date. But nothing runs before its time.
	g.commit(map[string]string{"shared/file": "two"})
	g.accepts(app)
	b.runsNext(ran)
	stands(t, list, map[string]string{"a": "done old", "b": "done old", "off": "done old"})
	equal(t, app.machine(b.id).Setup.OutOfDate, true)
	equal(t, app.updates("a").StatusCode, http.StatusNoContent)
	b.runsNext(ran, "a/setup")
	equal(t, app.call("POST", "/api/machines/"+b.id+"/personal/update", "").StatusCode, http.StatusNoContent)
	b.runsNext(ran, "personal/setup")
	equal(t, app.machine(b.id).Setup.OutOfDate, false)
	stands(t, list, map[string]string{"a": "done", "b": "done old", "off": "done old"})

	// One that fails is tried again a day later, or at a change.
	g.scripts(map[string]string{"projects/a/update": "echo a/update >>~/ran\necho broken\nexit 4\n"})
	g.commit(nil)
	g.accepts(app)
	b.runsNext(ran, "a/setup")
	equal(t, app.updates("a").StatusCode, http.StatusNoContent)
	setupIs(t, app.setupOf(list, "a"), wire.SetupFailed, wire.StepUpdate, "projects/a/update failed: exit status 4", "broken")
	b.runsNext(ran, "a/update")
	b.daysPass(1)
	b.runsNext(ran, "a/update")
	g.noting("projects/a/update")
	g.commit(nil)
	g.accepts(app)
	b.runsNext(ran, "a/setup")
	stands(t, list, map[string]string{"a": "done", "b": "done old", "off": "done old"})

	equal(t, app.updates("none").refusedWith(), "no_project")
	other := app.addMachine("other").join()
	g.commit(map[string]string{"projects/c/project.json": `{"repos": ["https://example.com/c"]}`})
	g.accepts(app)
	equal(t, app.updates("c").refusedWith(), "on_no_machine")
	equal(t, app.place("c", other.id).StatusCode, http.StatusNoContent)
	equal(t, app.updates("c").refusedWith(), "not_connected")
	for _, value := range []string{"0", "-1", "1.5", "366", `"soon"`, "true"} {
		equal(t, app.call("PATCH", "/api/settings", `{"updateEvery":`+value+`}`).refusedWith(), "bad_update_time")
		equal(t, app.call("PATCH", "/api/settings", `{"personalUpdateEvery":`+value+`}`).refusedWith(), "bad_update_time")
		equal(t, app.call("PATCH", "/api/projects/a", `{"updateEvery":`+value+`}`).refusedWith(), "bad_update_time")
	}
	equal(t, app.call("PATCH", "/api/settings", `{"updateEvery":null}`).refusedWith(), "bad_request")
	equal(t, app.call("PATCH", "/api/projects/a", `{}`).refusedWith(), "bad_request")
	equal(t, app.call("PATCH", "/api/projects/none", `{"updateEvery":1}`).refusedWith(), "no_project")
}

// A machine that sleeps is not woken for an update, and does not go back to sleep before it. An agent on the machine is not disturbed.
func TestProjectUpdatesWait(t *testing.T) {
	_, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	g, list, ran := updated(t, app, m.realRunner, m.id)
	done := map[string]string{"a": "done", "b": "done", "off": "done"}

	m.sleeps()
	m.age(7)
	g.commit(map[string]string{"projects/a/new": "1", "projects/b/new": "1", "projects/off/new": "1"})
	g.accepts(app)
	f.rounds(10)
	equal(t, *app.machine(m.id).Wanted, stateStopped)
	m.hasRun(*ran...)
	stands(t, list, map[string]string{"a": "done old", "b": "done old", "off": "done old"})
	app.sleepsAfter(m.id, "1")
	app.must(m.id, "start")
	*ran = append(*ran, "personal/update", "a/setup", "b/setup")
	eventually(t, 20*time.Second, "what was due has run", func() bool { return slices.Equal(m.ran(), *ran) })
	m.sleeps()
	m.hasRun(*ran...)

	// A request wakes it.
	equal(t, app.updates("off").StatusCode, http.StatusNoContent)
	m.runsNext(ran, "off/setup")
	stands(t, list, done)

	m.open(app, "one")
	l := m.attached("one")
	m.toSession(l, "one", says("long"))
	m.needed("agent")
	g.commit(map[string]string{"projects/a/new": "2", "projects/b/new": "2"})
	g.accepts(app)
	stands(t, list, map[string]string{"a": "done old waiting", "b": "done old waiting", "off": "done"})
	m.runsNext(ran)
	m.needed("script", "agent")
	equal(t, app.updates("b").StatusCode, http.StatusNoContent)
	m.runsNext(ran, "b/setup")
	stands(t, list, map[string]string{"a": "done old waiting", "b": "done", "off": "done"})
	m.toSession(l, "one", `"op":"abort"`)
	m.runsNext(ran, "a/setup")
	stands(t, list, done)
	m.needed()
}

// leavesAt waits until the project is at this step of its way off its machine.
func (a testApp) leavesAt(list func() []Project, project, step string) *Leaving {
	a.s.t.Helper()
	var l *Leaving
	eventually(a.s.t, 30*time.Second, project+" is at the step "+step, func() bool { l = a.leaving(list, project); return l != nil && l.Step == step })
	return l
}

func (a testApp) isOff(list func() []Project, project string) {
	a.s.t.Helper()
	eventually(a.s.t, 30*time.Second, project+" is on no machine", func() bool { return placesOf(list())[project] == "" })
}

func (a testApp) confirmsLeaving(project string, l *Leaving, more string) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/projects/"+project+"/leaving", `{"confirm":"`+l.ID+`"`+more+`}`)
}

func TestTakingOffWithTeardown(t *testing.T) {
	s, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	g, list, ran := updated(t, app, m.realRunner, m.id)
	projects := filepath.Join(filepath.Dir(m.state), "projects")
	isThere := func(name string) bool { _, err := os.Stat(filepath.Join(projects, name)); return err == nil }
	g.scripts(map[string]string{"projects/a/teardown": "test -e \"$HYPERSPANNER_PROJECT_DIR/code/code\"\necho \"$HYPERSPANNER_PROJECT/teardown\" >>~/ran\n"})
	g.commit(nil)
	g.accepts(app)
	m.runsNext(ran, "a/setup")

	// Without work that would be lost, one request is enough, and it wakes the machine.
	m.sleeps()
	equal(t, app.takeOff("a").StatusCode, http.StatusNoContent)
	app.isOff(list, "a")
	m.runsNext(ran, "a/teardown")
	equal(t, isThere("a"), false)
	equal(t, isThere("b"), true)
	equal(t, app.place("a", m.id).StatusCode, http.StatusNoContent) // it is set up anew
	m.runsNext(ran, "a/setup")

	// The person learns what would be lost: work in a clone, a file beside the clones, and that of a session.
	clone := filepath.Join(projects, "a", "code")
	m.open(app, "elsewhere")
	m.local(`"op":"start","session":"one","folder":` + fmt.Sprintf("%q", clone))
	m.local(`"op":"create_worktree","session":"one","repo":` + fmt.Sprintf("%q", clone) + `,"branch":"fix-y"`)
	check(t, os.WriteFile(filepath.Join(clone, "secret-file"), nil, 0o600))
	check(t, os.WriteFile(filepath.Join(projects, "a", "secret-beside"), nil, 0o600))
	check(t, os.Mkdir(filepath.Join(projects, "a", "data"), 0o700))
	check(t, os.WriteFile(filepath.Join(projects, "a", "data", "secret-too"), nil, 0o600))
	m.git(clone, "clone", "--quiet", m.git(clone, "remote", "get-url", "origin"), filepath.Join(projects, "a", "data", "tool"))
	equal(t, app.takeOff("a").StatusCode, http.StatusNoContent)
	l := app.leavesAt(list, "a", wire.LeavingAsks)
	equal(t, l.Loss.Unchecked, "")
	places := map[string]string{}
	for _, r := range l.Loss.Repos {
		places[r.Path] = fmt.Sprint(r.Changes)
	}
	if want := map[string]string{clone: "[?? secret-file]", filepath.Join(projects, "a"): "[?? data/secret-too ?? secret-beside]"}; !maps.Equal(places, want) {
		t.Fatalf("the loss is %+v, want %v", l.Loss, want)
	}
	if slices.ContainsFunc(l.Loss.Sessions, func(s LostSession) bool { return s.ID != "one" }) {
		t.Errorf("the loss has %+v", l.Loss.Sessions)
	}

	// The project stays in use until the person says yes, and only the newest answer can be confirmed.
	g.commit(map[string]string{"projects/a/new": "1"})
	g.accepts(app)
	m.runsNext(ran, "a/setup")
	equal(t, app.call("POST", "/api/projects/a/leaving", `{"confirm":"nonsense"}`).refusedWith(), "other_loss")
	check(t, os.WriteFile(filepath.Join(clone, "secret-newer"), nil, 0o600))
	equal(t, app.confirmsLeaving("a", l, "").StatusCode, http.StatusNoContent)
	first := l
	eventually(t, 30*time.Second, "the server asks again", func() bool {
		l = app.leaving(list, "a")
		return l != nil && l.Step == wire.LeavingAsks && l.ID != first.ID
	})
	m.runsNext(ran, "a/teardown")
	equal(t, app.confirmsLeaving("a", first, "").refusedWith(), "other_loss")
	equal(t, isThere("a"), true)

	// If it stays, it is set up again.
	equal(t, app.call("DELETE", "/api/projects/a/leaving", "").StatusCode, http.StatusNoContent)
	m.runsNext(ran, "a/setup")
	stands(t, list, map[string]string{"a": "done", "b": "done", "off": "done"})

	// A teardown that fails leaves the project, and the person can have it gone without.
	g.scripts(map[string]string{"projects/a/teardown": "echo a/teardown >>~/ran\necho broken\nfalse\n"})
	g.commit(nil)
	g.accepts(app)
	m.runsNext(ran, "a/setup")
	equal(t, app.takeOff("a").StatusCode, http.StatusNoContent)
	l = app.leavesAt(list, "a", wire.LeavingAsks)
	equal(t, app.confirmsLeaving("a", l, "").StatusCode, http.StatusNoContent)
	l = app.leavesAt(list, "a", wire.LeavingFailed)
	equal(t, strings.Contains(l.Error, "projects/a/teardown failed: exit status 1") && strings.Contains(l.Error, "broken"), true)
	equal(t, app.updates("a").refusedWith(), "leaving")
	m.runsNext(ran, "a/teardown")
	equal(t, app.call("POST", "/api/projects/a/leaving", `{"skip":true}`).StatusCode, http.StatusNoContent)
	eventually(t, 30*time.Second, "the server asks", func() bool {
		now := app.leaving(list, "a")
		ok := now != nil && now.Step == wire.LeavingAsks && now.ID != l.ID
		if ok {
			l = now
		}
		return ok
	})
	equal(t, app.confirmsLeaving("a", l, `,"skip":true`).StatusCode, http.StatusNoContent)
	app.isOff(list, "a")
	m.runsNext(ran)
	equal(t, isThere("a"), false)
	eventually(t, 20*time.Second, "its session is closed and has no worktree, and the other one goes on", func() bool {
		open := map[string]bool{}
		worktrees := 0
		for _, s := range app.sessionList(m.id).Sessions {
			open[s.ID] = s.Open
			worktrees += len(s.Worktrees)
		}
		return maps.Equal(open, map[string]bool{"one": false, "elsewhere": true}) && worktrees == 0
	})

	// The person can also go without a teardown that hangs.
	g.scripts(map[string]string{"projects/b/teardown": "echo b/teardown >>~/ran\nsleep 1000\n"})
	g.commit(nil)
	g.accepts(app)
	m.runsNext(ran, "b/setup")
	terminals := app.lines(m.id)
	terminals.openTerminal("home", "~")
	terminals.openTerminal("there", "~/projects/b")
	// A session has a worktree of the project's repo in another project, where its first worktree is.
	for _, project := range []string{"off", "b"} {
		m.local(`"op":"create_worktree","session":"elsewhere","repo":` + fmt.Sprintf("%q", filepath.Join(projects, project, "code")) + `,"branch":"fix-z"`)
	}
	worktree := ""
	eventually(t, 10*time.Second, "the worktree is there", func() bool {
		for _, s := range app.sessionList(m.id).Sessions {
			for _, w := range s.Worktrees {
				if strings.HasPrefix(w.Checkout, filepath.Join(projects, "b")+"/") {
					worktree = w.Path
				}
			}
		}
		return worktree != ""
	})
	equal(t, strings.HasPrefix(worktree, filepath.Join(projects, "off")+"/"), true)
	terminals.openTerminal("worktree", worktree)
	equal(t, app.takeOff("b").StatusCode, http.StatusNoContent)
	m.runsNext(ran, "b/teardown")
	setupIs(t, app.setupOf(list, "b"), wire.SetupRuns, wire.StepTeardown)

	// Its terminals have ended by now, those elsewhere go on, and none can start there.
	terminals.ended("there", "worktree")
	terminals.typed("home", "echo sti''ll\r", "still")
	terminals.send(`{"rec":{"t":"req","id":"late","op":"open_terminal","terminal":"late","folder":"~/projects/b"}}`)
	terminals.until(`"id":"late"`, `leaves the machine`)
	equal(t, app.call("POST", "/api/projects/b/leaving", `{"skip":true}`).StatusCode, http.StatusNoContent)
	app.isOff(list, "b")
	equal(t, isThere("b"), false)
	if strings.Contains(s.log.String(), "secret") || strings.Contains(m.log.String(), "secret") {
		t.Error("a log has the name of a file")
	}
}

// A machine that does not come back does not keep its projects for good.
func TestTakingOffWithoutTheMachine(t *testing.T) {
	_, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	_, list, _ := updated(t, app, m.realRunner, m.id)
	m.sleeps()
	f.write("fault", "start begun fail always")
	equal(t, app.takeOff("a").StatusCode, http.StatusNoContent)
	l := app.leavesAt(list, "a", wire.LeavingAsks)
	equal(t, l.Loss.Unchecked != "", true)
	equal(t, app.confirmsLeaving("a", l, "").StatusCode, http.StatusNoContent)
	app.isOff(list, "a")
}

// folderModel is what the model knows of a folder with scripts on the machine.
type folderModel struct {
	folder, shared int // what setup has worked with last, or 0
	ran            int // the day
	failed         string
	failedAt       int
	asked          bool
}

// TestProjectUpdatesInAnyOrder compares which scripts run, and how all projects stand, with a model.
// Changes, requests, settings, placements, days, restarts, sleep and a working agent come in random orders.
func TestProjectUpdatesInAnyOrder(t *testing.T) {
	_, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	host := newGitHost(t, "code")
	check(t, os.WriteFile(filepath.Join(filepath.Dir(m.state), ".gitconfig"), fmt.Appendf(nil, "[url %q]\n\tinsteadOf = %s/\n", host.root+"/", host.URL), 0o600))
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))

	// The scripts of a folder by its version. The project z gets a new version in each step.
	const teardownFails, setupFails, updateFails, noUpdate = 2, 3, 4, 5
	names := []string{"a", "b", "c", "z"}
	versions, shared := map[string]int{}, 1
	every, standard, ofPersonal := map[string]int{}, 7, -1 // -1 is for the setting above it, and 0 for never
	on := map[string]*folderModel{}                        // what has ever run on the machine
	placed := map[string]bool{}
	day, works := 0, false
	var want, done []string
	before, began := 0, time.Now() // the number of scripts that had run before the step, and when it began

	change := func(name string, version int) {
		versions[name] = version
		path := "projects/" + name
		if name == personalName {
			path = name
		} else {
			g.write(map[string]string{path + "/project.json": host.project(0, "code")})
		}
		for _, script := range []string{"setup", "update", "teardown"} {
			at := filepath.Join(g.dir, path, script)
			if script == "update" && version == noUpdate || script == "teardown" && name == personalName {
				os.Remove(at)
				continue
			}
			code := 0
			if script == "setup" && version == setupFails || script == "update" && version == updateFails || script == "teardown" && version == teardownFails {
				code = 1
			}
			g.scripts(map[string]string{path + "/" + script: fmt.Sprintf("echo %s %s %d >>~/ran\nsleep 0.1\nexit %d\n", name, script, version, code)})
		}
	}
	runs := func(name string, k *folderModel) string {
		if k.folder == versions[name] && k.shared == shared && versions[name] != noUpdate {
			return "update"
		}
		return "setup"
	}
	daysOf := func(name string) int {
		days := every[name]
		if name == personalName {
			days = ofPersonal
		}
		if days < 0 {
			days = standard
		}
		return days
	}
	attempt := func(name string) string {
		if p := on[personalName]; name != personalName && p != nil {
			return fmt.Sprint(versions[name], p.folder)
		}
		return fmt.Sprint(versions[name])
	}
	// settle is the model of what runs by now, and returns how the projects stand.
	settle := func() map[string]string {
		states := map[string]string{}
		for _, name := range append([]string{personalName}, names...) {
			if name != personalName && !placed[name] {
				continue
			}
			k := on[name]
			if k == nil {
				k = &folderModel{}
			}
			can := name == personalName || on[personalName].folder != 0
			changed := k.folder != versions[name]
			if k.failed != "" {
				changed = k.failed != attempt(name) || day-k.failedAt >= 1
			}
			now := can && (k.folder == 0 && k.failed == "" || k.asked)
			byPlan := can && !now && daysOf(name) > 0 && (changed || k.failed == "" && day-k.ran >= daysOf(name))
			if now || byPlan && !works {
				on[name] = k
				script := runs(name, k)
				want = append(want, fmt.Sprintf("%s %s %d", name, script, versions[name]))
				k.asked, k.failed, byPlan = false, "", false
				if script == "setup" && versions[name] == setupFails || script == "update" && versions[name] == updateFails {
					if script == "setup" {
						k.folder, k.shared = 0, 0
					}
					k.failed, k.failedAt = attempt(name), day
				} else {
					k.folder, k.shared, k.ran = versions[name], shared, day
				}
			}
			state := wire.SetupWaits
			if k.failed != "" {
				state = wire.SetupFailed
			} else if k.folder != 0 {
				state = wire.SetupDone
			}
			if k.folder != 0 && (k.folder != versions[name] || k.shared != shared) {
				state += " old"
			}
			if byPlan {
				state += " waiting"
			}
			states[name] = state
		}
		return states
	}
	// noted says whether the runner has written down each setup and update of this step.
	// If it was stopped just before that, the script has run, and runs again.
	noted := func() bool {
		kept := m.kept()
		for _, line := range want[before:] {
			what := strings.Fields(line)
			name := what[0]
			path := "projects/" + name
			if name == personalName {
				path = name
			} else if what[1] == "teardown" || !placed[name] {
				continue
			}
			if k := kept[path]; !k.Ran.After(began) && (k.Failed == nil || !k.Failed.At.After(began)) {
				return false
			}
		}
		return true
	}
	settles := func(step int, states map[string]string, cut bool) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			got := statesOf(list())
			if s := app.machine(m.id).Setup; s != nil {
				got[personalName] = statesOf([]Project{{Machine: &m.id, Setup: s}})[""]
			}
			right := maps.Equal(got, states) && noted() // before the look at what ran, which is complete then
			ran := m.ran()
			if right && slices.Equal(ran, want) {
				return
			}
			// A script that was cut off runs again, maybe after one that has become due meanwhile.
			if right && cut && slices.Equal(distinct(ran[min(before, len(ran)):]), distinct(want[before:])) {
				want = ran
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("step %d, after %q: the states are %v, want %v\nthese ran: %q\nwant:      %q", step, done, got, states, ran, want)
			}
		}
	}

	change(personalName, 1)
	for _, name := range names {
		change(name, 1)
		every[name] = -1
	}
	g.commit(map[string]string{"shared/version": "1"})
	g.accepts(app)
	equal(t, app.place("z", m.id).StatusCode, http.StatusNoContent)
	placed["z"] = true
	settles(0, settle(), false)
	m.open(app, "one")
	l := m.attached("one")
	for step := 1; step <= 40; step++ {
		before, began = len(want), time.Now()
		name := names[r.IntN(len(names))]
		switch action := r.IntN(20); {
		case action < 5:
			done = append(done, "change")
			for _, name := range append([]string{personalName}, names...) {
				if r.IntN(3) == 0 {
					change(name, 1+r.IntN(5))
				}
			}
			if r.IntN(3) == 0 {
				shared++
				g.write(map[string]string{"shared/version": fmt.Sprint(shared)})
			}
			g.commit(map[string]string{"step": fmt.Sprint(step)})
			g.accepts(app)
		case action < 8:
			if !placed[name] {
				done = append(done, "place "+name)
				equal(t, app.place(name, m.id).StatusCode, http.StatusNoContent)
				placed[name] = true
				break
			}
			// With work that would be lost, the person decides, and can have the project stay.
			lost := filepath.Join(filepath.Dir(m.state), "projects", name, "lost")
			asks := r.IntN(2) == 0 && on[name] != nil
			if asks {
				check(t, os.WriteFile(lost, nil, 0o600))
			}
			done = append(done, fmt.Sprintf("take off %s, asks %v", name, asks))
			equal(t, app.takeOff(name).StatusCode, http.StatusNoContent)
			stay := func() {
				done = append(done, "but it stays")
				if asks {
					check(t, os.Remove(lost))
				}
				equal(t, app.call("DELETE", "/api/projects/"+name+"/leaving", "").StatusCode, http.StatusNoContent)
			}
			if asks {
				l := app.leavesAt(list, name, wire.LeavingAsks)
				if r.IntN(2) == 0 {
					stay()
					break
				}
				equal(t, app.confirmsLeaving(name, l, "").StatusCode, http.StatusNoContent)
			}
			if on[name] != nil {
				want = append(want, fmt.Sprintf("%s teardown %d", name, versions[name]))
				if versions[name] == teardownFails {
					app.leavesAt(list, name, wire.LeavingFailed)
					*on[name] = folderModel{}
					if r.IntN(2) == 0 {
						stay()
						break
					}
					done = append(done, "without teardown")
					equal(t, app.call("POST", "/api/projects/"+name+"/leaving", `{"skip":true}`).StatusCode, http.StatusNoContent)
					if asks {
						l := app.leavesAt(list, name, wire.LeavingAsks)
						equal(t, app.confirmsLeaving(name, l, `,"skip":true`).StatusCode, http.StatusNoContent)
					}
				}
			}
			app.isOff(list, name)
			delete(on, name)
			delete(placed, name)
		case action < 11:
			if placed[name] {
				done = append(done, "ask for "+name)
				equal(t, app.updates(name).StatusCode, http.StatusNoContent)
				if on[name] != nil {
					on[name].asked = true
				}
			} else {
				done = append(done, "ask for personal")
				equal(t, app.call("POST", "/api/machines/"+m.id+"/personal/update", "").StatusCode, http.StatusNoContent)
				on[personalName].asked = true
			}
		case action < 14:
			days := []int{-1, 0, 1, 3, 7}[r.IntN(5)]
			value := map[int]string{-1: "null", 0: `"never"`}[days]
			if value == "" {
				value = fmt.Sprint(days)
			}
			done = append(done, "every "+value+" for "+name)
			if r.IntN(4) > 0 {
				every[name] = days
				app.updatesEvery(name, value)
			} else {
				ofPersonal = days
				equal(t, app.call("PATCH", "/api/settings", `{"personalUpdateEvery":`+value+`}`).StatusCode, http.StatusOK)
			}
		case action < 15:
			standard = r.IntN(4)
			value := fmt.Sprint(standard)
			if standard == 0 {
				value = `"never"`
			}
			done = append(done, "every "+value)
			app.updatesEvery("", value)
		case action < 18: // days pass while the runner is off, or the machine
			days := r.IntN(5)
			if r.IntN(2) == 0 || works {
				done = append(done, fmt.Sprintf("restart after %d days", days))
				m.daysPass(days)
			} else {
				done = append(done, fmt.Sprintf("sleep for %d days", days))
				m.sleeps()
				m.age(days)
				app.must(m.id, "start")
				app.reaches(m.id, stateRunning)
			}
			day += days
			eventually(t, 20*time.Second, "the runner is back", func() bool { return app.connected(m.id) })
			m.open(app, "one")
			l = m.attached("one")
		default:
			if works = !works; works {
				done = append(done, "an agent works")
				m.toSession(l, "one", says("long"))
				m.needs("agent", true)
			} else {
				done = append(done, "no agent works")
				m.toSession(l, "one", `"op":"abort"`)
				m.needs("agent", false)
			}
		}
		cut := r.IntN(3) == 0
		if cut { // in the middle of what runs now, if something does
			time.Sleep(time.Duration(r.IntN(400)) * time.Millisecond)
			done = append(done, "restart")
			m.stop()
			m.start()
			eventually(t, 20*time.Second, "the runner is back", func() bool { return app.connected(m.id) })
			l = m.attached("one")
		}
		settles(step, settle(), cut)
	}
}

func distinct(lines []string) []string { return slices.Compact(slices.Sorted(slices.Values(lines))) }

// needs waits until something of this kind needs the machine, or nothing does.
func (s *sleepBox) needs(kind string, want bool) {
	s.t.Helper()
	eventually(s.t, 20*time.Second, "what needs the machine is right", func() bool {
		return want == slices.ContainsFunc(s.a.machine(s.id).Needs, func(n need) bool { return n.Kind == kind })
	})
}
