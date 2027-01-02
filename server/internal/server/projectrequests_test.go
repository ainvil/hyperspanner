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

// projectList is the answer of list_projects.
type projectList struct {
	Clone               string
	Projects            []projectForAgent
	Personal            []machineForAgent
	WaitingForThePerson []struct{ Branch, State, Project, Machine string }
	LastAnswers         []personsAnswer
}

func (a *agent) projects() (list projectList) {
	a.t.Helper()
	check(a.t, json.Unmarshal([]byte(a.must("list_projects", args{})), &list))
	return list
}

func (a testApp) followProjectRequests() func() []projectRequest {
	return follow[projectRequest](a, "project_requests")
}

func (a testApp) answersPlace(project, machine string, yes bool) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]any{"project": project, "machine": machine, "yes": yes})
	return a.call("POST", "/api/project-requests/answer", string(body))
}

// posts sends a request as the runner.
func (r *testRunner) posts(path, body string) reply {
	r.s.t.Helper()
	return testApp{s: r.s, token: r.key}.call("POST", path, body)
}

// reads waits until the output that an agent reads has all these texts.
func (a *agent) reads(in args, texts ...string) {
	a.t.Helper()
	last := ""
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		last, _ = a.call("read_project_output", in)
		if !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(last, text) }) {
			return
		}
	}
	a.t.Fatalf("the output for %v is\n%s\nwant %q", in, last, texts)
}

// An agent adds a project from nothing but what its tools say, has it put on its machine, and repairs its script. Updates are off, so only what it asks for runs.
func TestAgentAddsAProject(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	app.updatesEvery("", `"never"`)
	requests := app.followProjectRequests()
	host := newGitHost(t, "shop")
	box := app.newBox("box") // which may not reach the others
	check(t, os.WriteFile(filepath.Join(filepath.Dir(box.state), ".gitconfig"), fmt.Appendf(nil, "[url %q]\n\tinsteadOf = %s/\n", host.root+"/", host.URL), 0o600))
	box.open(app, "me")
	me := box.agent("me")
	known := me.projects()
	equal(t, len(known.Projects)+len(known.WaitingForThePerson)+len(known.LastAnswers), 0)
	equal(t, known.Personal[0].Machine+known.Personal[0].Name, box.id+"box")

	g := box.clones(known.Clone)
	g.run("switch", "--create", "shop")
	g.scripts(map[string]string{"projects/shop/setup": "echo shop >>~/ran\necho no-such-tool\nexit 3\n"})
	push := func(text string) {
		t.Helper()
		g.commit(map[string]string{"projects/shop/project.json": strings.Replace(host.project(0, "shop"), "{", `{"description": "The `+text+`", `, 1)})
		if out := g.run("push", "origin", "shop"); !strings.Contains(out, "list_projects") {
			t.Errorf("git prints\n%s", out)
		}
	}
	nothingRuns := func(lines ...string) {
		t.Helper()
		time.Sleep(1500 * time.Millisecond) // the runner looks each second
		if len(lines) == 0 {
			lines = []string{""}
		}
		box.hasRun(lines...)
	}
	push("shop")
	me.refused("no such project", "place_project", args{"project": "shop"})
	waits := me.projects().WaitingForThePerson
	equal(t, fmt.Sprint(waits), "[{shop ahead  }]")
	look := app.looksAt("shop")
	equal(t, fmt.Sprint(look.Projects[0].Scripts), "[{setup added}]")
	equal(t, app.accepts("shop", look.Commit, look.Main).StatusCode, http.StatusOK)
	known = me.projects()
	equal(t, known.LastAnswers[0].Branch, "shop")
	equal(t, known.Projects[0].Description, "The shop")
	equal(t, known.Projects[0].Machine == nil, true)
	me.refused("on no machine", "update_project", args{"project": "shop"})
	me.refused("on no machine", "read_project_output", args{"project": "shop"})

	// Nothing runs while the request waits, and after a no.
	for range 2 {
		equal(t, strings.Contains(me.must("place_project", args{"project": "shop"}), "on the machine “box”. Nothing of it runs"), true)
	}
	eventually(t, 2*time.Second, "the app has the request", func() bool { return len(requests()) == 1 })
	q := requests()[0]
	equal(t, fmt.Sprint(q.Project, q.Machine, q.Name, q.By.Machine, q.By.MachineName, q.By.Session), fmt.Sprint("shop", box.id, "box", box.id, "box", "me"))
	waits = me.projects().WaitingForThePerson
	equal(t, fmt.Sprint(waits), "[{  shop "+box.id+"}]")
	nothingRuns()
	equal(t, app.answersPlace("shop", box.id, false).StatusCode, http.StatusNoContent)
	equal(t, app.answersPlace("shop", box.id, true).refusedWith(), "no_request")
	nothingRuns()
	no := me.projects().LastAnswers[0]
	equal(t, fmt.Sprint(no.Project, no.Place, no.Yes), "shop"+box.id+"false")
	equal(t, len(me.plugins().LastAnswers), 1) // only that to the branch
	me.must("place_project", args{"project": "shop"})
	equal(t, app.answersPlace("shop", box.id, true).StatusCode, http.StatusNoContent)
	equal(t, me.projects().LastAnswers[0].Yes, true)

	me.reads(args{"project": "shop"}, `{"state":"failed","step":"setup","error":"the script projects/shop/setup failed: exit status 3"}`, "The script setup has printed:\nno-such-tool\n")
	box.hasRun("shop")
	known = me.projects()
	equal(t, known.Projects[0].Setup.State+*known.Projects[0].Machine, wire.SetupFailed+box.id)
	equal(t, known.Projects[0].Setup.Error, "")
	equal(t, strings.Contains(me.must("place_project", args{"project": "shop"}), "“box” already"), true)

	// The repaired script runs only after the yes, and then once the agent asks for it.
	g.scripts(map[string]string{"projects/shop/setup": "echo repaired >>~/ran\necho all is there\n"})
	push("repaired shop")
	me.must("update_project", args{"project": "shop"})
	eventually(t, 10*time.Second, "the old script ran", func() bool { return len(box.ran()) == 2 })
	nothingRuns("shop", "shop")
	look = app.looksAt("shop")
	equal(t, app.accepts("shop", look.Commit, look.Main).StatusCode, http.StatusOK)
	nothingRuns("shop", "shop")
	me.must("update_project", args{"project": "shop"})
	me.reads(args{"project": "shop"}, `{"state":"done"}`, "has printed:\nall is there\n")
	box.hasRun("shop", "shop", "repaired")

	// While another script holds up the one that the agent has asked for, it does not take the old result for the new one.
	g.scripts(map[string]string{"personal/setup": "echo personal >>~/ran\nwhile [ ! -e ~/go ]; do sleep 0.1; done\n"})
	g.commit(nil)
	g.accepts(app)
	eventually(t, 10*time.Second, "personal/setup runs", func() bool { return len(box.ran()) == 4 })
	me.must("update_project", args{"project": "shop"})
	me.reads(args{"project": "shop"}, "{\"state\":\"waiting\"}\nThe run that was asked for has not begun yet. In the run before it, the script setup has printed:\nall is there\n")
	check(t, os.WriteFile(filepath.Join(filepath.Dir(box.state), "go"), nil, 0o600))
	me.reads(args{"project": "shop"}, "{\"state\":\"done\"}\nThe script setup has printed:\nall is there\n")
	box.hasRun("shop", "shop", "repaired", "personal", "repaired")
}

// An agent runs scripts and reads their output on its own machine, and on another one only with the person's permission.
func TestProjectsOfOtherMachines(t *testing.T) {
	s := newServer(t, "ada,alan")
	app, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	a, b := app.newBox("a"), app.newBox("b")
	foreign := alan.addMachine("foreign").join()
	_, list, ran := updated(t, app, b.realRunner, b.id)
	a.open(app, "me")
	b.open(app, "you")
	me, you := a.agent("me"), b.agent("you")
	ofB := []args{{"project": "a"}, {"machine": b.id}}

	you.must("update_project", args{"project": "a"})
	b.runsNext(ran, "a/update")
	you.must("update_project", args{})
	b.runsNext(ran, "personal/update")
	you.reads(args{}, `{"state":"done"}`, "The script update has printed nothing.")
	for _, in := range ofB {
		me.refused("does not allow", "update_project", in)
		me.refused("does not allow", "read_project_output", in)
	}
	b.runsNext(ran)
	equal(t, *me.projects().Projects[0].Machine, b.id)
	me.refused("either a project or a machine", "update_project", args{"project": "a", "machine": b.id})
	me.refused("no such project", "update_project", args{"project": "none"})

	// The permission counts for the scripts, and never for a new place.
	equal(t, app.call("PATCH", "/api/machines/"+a.id, `{"reachesOthers":true}`).StatusCode, http.StatusOK)
	for _, in := range ofB {
		me.reads(in, `{"state":"done"}`)
	}
	me.must("update_project", args{"project": "a"})
	b.runsNext(ran, "a/update")
	for _, tool := range []string{"update_project", "read_project_output"} {
		me.refused("no such machine", tool, args{"machine": foreign.id})
	}
	me.refused("on another machine", "place_project", args{"project": "a"})
	me.refused("no such machine", "place_project", args{"project": "a", "machine": foreign.id})
	app.takeOff("off")
	eventually(t, 20*time.Second, "the project is off", func() bool { return placesOf(list())["off"] == "" })
	me.must("place_project", args{"project": "off", "machine": b.id})
	time.Sleep(time.Second)
	equal(t, placesOf(list())["off"], "")
	equal(t, alan.answersPlace("off", b.id, true).refusedWith(), "no_machine")
	equal(t, app.answersPlace("off", a.id, true).refusedWith(), "no_request")
	equal(t, app.answersPlace("off", b.id, true).StatusCode, http.StatusNoContent)
	equal(t, *me.projects().Projects[2].Machine, b.id)
}

// TestRandomPlaces compares the requests, the places and the answers with a model, over requests, answers, and what the person does by themselves, in any order.
func TestRandomPlaces(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	requests := app.followProjectRequests()
	reader := app.addMachine("git").join()
	g := reader.git().clone()
	names := []string{"a", "b", "c"}
	text := func(name string) map[string]string {
		return map[string]string{"projects/" + name + "/project.json": `{"repos": ["https://example.com/` + name + `"]}`}
	}
	for _, name := range names {
		g.commit(text(name))
	}
	g.accepts(app)
	var boxes []*testRunner
	for i := range 3 {
		boxes = append(boxes, app.addMachine(fmt.Sprint(i)).join())
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("the seed is %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	type request struct {
		project string
		to      int
	}
	waits, places := map[request]int{}, map[string]int{} // with the one that asks
	there := map[string]bool{"a": true, "b": true, "c": true}
	gone := map[int]bool{}
	answers := []string{"change"} // the newest one first
	said := func(q request, yes bool) {
		answers = slices.Insert(answers, 0, fmt.Sprint(q.project, boxes[q.to].id, yes))
	}
	placed := func(q request) {
		places[q.project] = q.to
		if _, asked := waits[q]; asked {
			said(q, true)
		}
		maps.DeleteFunc(waits, func(other request, _ int) bool { return other.project == q.project })
	}
	for step := range 150 {
		q, by := request{names[r.IntN(len(names))], r.IntN(len(boxes))}, r.IntN(len(boxes))
		to := boxes[q.to].id
		place, isPlaced := places[q.project]
		_, asked := waits[q]
		want := ""
		switch {
		case gone[q.to]:
			want = "no_machine"
		case !there[q.project]:
			want = "no_project"
		case isPlaced && place != q.to:
			want = "on_machine"
		}
		what := r.IntN(12)
		got := ""
		switch {
		case what < 5: // an agent asks
			if gone[by] {
				continue
			}
			got = boxes[by].posts("/api/runner/project-requests", fmt.Sprintf(`{"by":{"session":"s","title":"T"},"project":%q,"machine":%q}`, q.project, to)).refusedWith()
			if want == "" && !isPlaced && !asked {
				waits[q] = by
			}
		case what < 7: // the person says no
			got = app.answersPlace(q.project, to, false).refusedWith()
			if want != "no_machine" && !asked {
				want = "no_request"
			} else if asked {
				want = ""
				said(q, false)
				delete(waits, q)
			}
		case what < 8: // or yes
			got = app.answersPlace(q.project, to, true).refusedWith()
			if want == "" && !asked {
				want = "no_request"
			} else if want == "" {
				placed(q)
			}
		case what < 9: // or puts it there without having been asked
			got = app.place(q.project, to).refusedWith()
			if want == "" {
				placed(q)
			}
		case what < 11: // the project goes from its machine, or from main, or comes back
			want = ""
			if isPlaced {
				s.sql(`DELETE FROM project_machines WHERE name = $1`, q.project)
				delete(places, q.project)
			} else if there[q.project] {
				g.run("rm", "-r", "--quiet", "projects/"+q.project)
				g.commit(nil)
				g.accepts(app)
				maps.DeleteFunc(waits, func(other request, _ int) bool { return other.project == q.project })
				there[q.project] = false
				answers = slices.Insert(answers, 0, "change")
			} else {
				g.commit(text(q.project))
				g.accepts(app)
				there[q.project] = true
				answers = slices.Insert(answers, 0, "change")
			}
		case step > 75 && len(gone) == 0: // a machine is removed, with the requests from it and for it
			want = ""
			equal(t, app.call("DELETE", "/api/machines/"+to).StatusCode, http.StatusNoContent)
			gone[q.to] = true
			maps.DeleteFunc(waits, func(other request, by int) bool { return other.to == q.to || by == q.to })
			maps.DeleteFunc(places, func(_ string, at int) bool { return at == q.to })
		default:
			continue
		}
		if got != want {
			t.Fatalf("step %d, action %d of %v: %q, want %q", step, what, q, got, want)
		}
		var asks []string
		for q, by := range waits {
			asks = append(asks, q.project+boxes[q.to].id+boxes[by].id)
		}
		slices.Sort(asks)
		var now []string
		eventually(t, 2*time.Second, fmt.Sprintf("the app has the requests %v after step %d", asks, step), func() bool {
			now = nil
			for _, q := range requests() {
				now = append(now, q.Project+q.Machine+q.By.Machine)
			}
			slices.Sort(now)
			return slices.Equal(now, asks)
		})
		var known struct {
			Projects []projectForAgent
			Answers  []personsAnswer
		}
		res := testApp{s: s, token: reader.key}.call("GET", "/api/runner/all-projects")
		check(t, json.Unmarshal([]byte(res.body), &known))
		at := map[string]int{}
		for _, p := range known.Projects {
			if p.Machine != nil {
				at[p.Name] = slices.IndexFunc(boxes, func(b *testRunner) bool { return b.id == *p.Machine })
			}
		}
		equal(t, fmt.Sprint(step, at), fmt.Sprint(step, places))
		var kept []string
		for _, a := range known.Answers {
			if a.Branch != "" {
				kept = append(kept, a.Branch)
			} else {
				kept = append(kept, fmt.Sprint(a.Project, a.Place, a.Yes))
			}
		}
		last := min(len(answers), 20)
		equal(t, fmt.Sprint(step, kept[:last]), fmt.Sprint(step, answers[:last]))
	}
}

func TestManyPlaceRequests(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	g := box.git().clone()
	files := map[string]string{}
	for n := range maxRequests + 1 {
		files[fmt.Sprintf("projects/p%d/project.json", n)] = `{"repos": ["https://example.com/p"]}`
	}
	g.commit(files)
	g.accepts(app)
	ask := func(n int) string {
		return box.posts("/api/runner/project-requests", fmt.Sprintf(`{"by":{"session":"s"},"project":"p%d"}`, n)).refusedWith()
	}
	for n := range maxRequests {
		equal(t, ask(n), "")
	}
	equal(t, ask(maxRequests), "many_requests")
	equal(t, ask(0), "") // the same as before
	equal(t, app.answersPlace("p0", box.id, false).StatusCode, http.StatusNoContent)
	equal(t, ask(maxRequests), "")
}
