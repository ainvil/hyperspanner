package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

func (a testApp) followProjects() func() []Project { return follow[Project](a, "projects") }

func (a testApp) place(project, machine string) reply {
	a.s.t.Helper()
	return a.call("PUT", "/api/projects/"+project+"/machine", fmt.Sprintf(`{"machine":%q}`, machine))
}

func (a testApp) takeOff(project string) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/projects/"+project+"/leaving", `{}`)
}

// leaving returns how far a project is on its way off its machine, or nil.
func (a testApp) leaving(list func() []Project, project string) *Leaving {
	for _, p := range list() {
		if p.Name == project {
			return p.Leaving
		}
	}
	return nil
}

// forgoes takes a project off a machine whose runner is not connected, so that the person has to do without a look at what would be lost.
func (a testApp) forgoes(list func() []Project, project string) {
	t := a.s.t
	t.Helper()
	equal(t, a.takeOff(project).StatusCode, http.StatusNoContent)
	var l *Leaving
	eventually(t, 5*time.Second, "the server asks", func() bool { l = a.leaving(list, project); return l != nil && l.Step == wire.LeavingAsks })
	equal(t, l.Loss.Unchecked != "", true)
	equal(t, a.call("POST", "/api/projects/"+project+"/leaving", `{"confirm":"`+l.ID+`"}`).StatusCode, http.StatusNoContent)
}

// accepts has the person say yes to what the clone has now.
func (g *testGit) accepts(app testApp) {
	g.t.Helper()
	g.run("push", "origin", "HEAD:change")
	equal(g.t, app.says("change", g.run("rev-parse", "HEAD")).StatusCode, http.StatusOK)
}

// placesOf returns the machine of each project, or an empty text.
func placesOf(projects []Project) map[string]string {
	places := map[string]string{}
	for _, p := range projects {
		places[p.Name] = ""
		if p.Machine != nil {
			places[p.Name] = *p.Machine
		}
	}
	return places
}

func TestProjectsOnMachines(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, other, alan := s.signIn("ada", "Mac"), s.signIn("ada", "Second Mac"), s.signIn("alan", "Mac")
	box := ada.addMachine("box").join()
	second, foreign := ada.addMachine("second"), alan.addMachine("box")
	atAda, atOther, atAlan := ada.followProjects(), other.followProjects(), alan.followProjects()
	both := func(what string, want map[string]string) {
		t.Helper()
		eventually(t, 2*time.Second, what, func() bool { return maps.Equal(placesOf(atAda()), want) && maps.Equal(placesOf(atOther()), want) })
	}

	g := box.git().clone()
	g.commit(map[string]string{
		"projects/README.md": "My projects",
		"projects/shop/project.json": `{"description": "The shop \u0000 and its API", "repos": ["https://github.com/example/shop.git", "git@github.com:example/shop-api.git"],
			"size": {"cpus": 2}, "timeout": 90}`,
		"projects/shop/setup":        "#!/bin/sh\n",
		"projects/blog/project.json": `{"repos": ["https://github.com/example/blog"]}`,
		"personal/setup":             "#!/bin/sh\n",
	})
	g.run("push", "origin", "HEAD:change")
	equal(t, ada.place("shop", box.id).refusedWith(), "no_project") // before the yes
	g.accepts(ada)
	both("both projects are on no machine", map[string]string{"shop": "", "blog": ""})
	minutes := 90
	if want := []Project{
		{Name: "blog", projectFile: projectFile{Repos: []string{"https://github.com/example/blog"}}, Folders: []string{"blog"}, Machines: []string{}},
		{Name: "shop", projectFile: projectFile{"The shop \x00 and its API", []string{"https://github.com/example/shop.git", "git@github.com:example/shop-api.git"}, &Size{2, 8192, 40}, &minutes}, Folders: []string{"shop", "shop-api"}, Machines: []string{}},
	}; !reflect.DeepEqual(atAda(), want) {
		t.Errorf("got %+v", atAda())
	}

	// Two projects on one machine, each of which is on one machine at a time.
	equal(t, ada.place("shop", box.id).StatusCode, http.StatusNoContent)
	equal(t, ada.place("blog", box.id).StatusCode, http.StatusNoContent)
	equal(t, ada.place("blog", box.id).StatusCode, http.StatusNoContent)
	equal(t, ada.place("blog", second.id).refusedWith(), "on_machine")
	both("both are on the box", map[string]string{"shop": box.id, "blog": box.id})
	ada.forgoes(atAda, "blog")
	both("one is off", map[string]string{"shop": box.id, "blog": ""})
	equal(t, ada.takeOff("blog").StatusCode, http.StatusNoContent)
	equal(t, ada.place("blog", second.id).StatusCode, http.StatusNoContent)

	equal(t, ada.place("none", box.id).refusedWith(), "no_project")
	equal(t, ada.takeOff("none").refusedWith(), "no_project")
	equal(t, ada.place("shop", foreign.id).refusedWith(), "no_machine")
	equal(t, ada.place("shop", "").refusedWith(), "no_machine")
	equal(t, alan.place("shop", foreign.id).refusedWith(), "no_project")
	equal(t, alan.takeOff("shop").refusedWith(), "no_project")
	equal(t, len(atAlan()), 0)
	both("nothing has changed", map[string]string{"shop": box.id, "blog": second.id})
	equal(t, fmt.Sprint(atAda()[0].Machines, atAda()[1].Machines), fmt.Sprint([]string{box.id, second.id}, []string{box.id}))

	// A change of main keeps the machine of a project that stays. One leaves main only after its machine, and is a new one if it comes back.
	g.run("rm", "-r", "--quiet", "projects/blog")
	g.commit(map[string]string{"projects/shop/project.json": `{"repos": ["https://github.com/example/new"]}`})
	g.run("push", "origin", "HEAD:change")
	equal(t, ada.says("change", g.run("rev-parse", "HEAD")).refusedWith(), "project_on_machine")
	both("nothing has changed", map[string]string{"shop": box.id, "blog": second.id})
	equal(t, ada.looksAt("change").Problem, "The branch no longer has the project “blog”, which is on a machine. Take the project off its machine first.")
	ada.forgoes(atAda, "blog")
	equal(t, ada.looksAt("change").Problem, "")
	both("it is off", map[string]string{"shop": box.id, "blog": ""})
	g.accepts(ada)
	both("one is gone", map[string]string{"shop": box.id})
	equal(t, atAda()[0].Repos[0], "https://github.com/example/new")
	g.commit(map[string]string{"projects/blog/project.json": `{"repos": ["https://github.com/example/blog"]}`})
	g.accepts(ada)
	both("it is back, and on no machine", map[string]string{"shop": box.id, "blog": ""})
	equal(t, len(atAda()[0].Machines), 0)

	// A machine that joined with a command is removed, and not deleted.
	equal(t, ada.call("DELETE", "/api/machines/"+box.id).StatusCode, http.StatusNoContent)
	both("none is on a machine", map[string]string{"shop": "", "blog": ""})
	equal(t, ada.place("shop", box.id).refusedWith(), "no_machine")
	equal(t, ada.place("shop", second.id).StatusCode, http.StatusNoContent)
	both("it is on the other one", map[string]string{"shop": second.id, "blog": ""})
}

func TestProjectsOfADeletedMachine(t *testing.T) {
	_, app, f := newBackendServer(t)
	first, second := app.create("first"), app.created(f, "second")
	app.reaches(first, stateJoining)
	g := second.git().clone()
	g.commit(map[string]string{
		"projects/a/project.json": `{"repos": ["https://example.com/a"]}`,
		"projects/b/project.json": `{"repos": ["https://example.com/b"]}`,
	})
	g.accepts(app)
	list := app.followProjects()
	equal(t, app.place("a", first).StatusCode, http.StatusNoContent)
	equal(t, app.place("b", first).StatusCode, http.StatusNoContent)

	f.write("fault", "delete begun fail always")
	equal(t, app.deletes(first, "").Step, stepDeleting)
	equal(t, app.takeOff("b").refusedWith(), "deleting")
	f.remove("fault")
	app.deleted(f, first)
	eventually(t, 2*time.Second, "the projects are on no machine", func() bool { return maps.Equal(placesOf(list()), map[string]string{"a": "", "b": ""}) })
	equal(t, app.place("a", second.id).StatusCode, http.StatusNoContent)
	eventually(t, 2*time.Second, "one is on the other machine", func() bool { return placesOf(list())["a"] == second.id })
}

func TestRefusedProjects(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	g := app.addMachine("box").join().git().clone()
	g.commit(map[string]string{"projects/shop/project.json": `{"repos": ["https://example.com/shop"]}`})
	g.accepts(app)
	good := g.run("rev-parse", "HEAD")
	for text, files := range map[string]map[string]string{
		"The project “shop” has a project.json that is not valid:\nit has no \"repos\"": {"projects/shop/project.json": `{}`},
		"the folder projects/empty has no project.json":                                 {"projects/empty/setup": "#!/bin/sh\n"},
		"the repo has a folder \"projects/My shop\"":                                    {"projects/My shop/project.json": `{"repos": ["https://example.com/shop"]}`},
		"projects/long/project.json has more than 16 KiB":                               {"projects/long/project.json": strings.Repeat(" ", 16<<10+1)},
		"projects/deep/project.json is not a file":                                      {"projects/deep/project.json/file": "text"},
	} {
		g.commit(files)
		g.refuses(text, "push", "origin", "HEAD:bad")
		g.run("reset", "--hard", "--quiet", good)
	}

	// Git prints that an address has a login, and not the login.
	bad := g.commit(map[string]string{"projects/shop/project.json": `{"repos": ["https://ada:secret@example.com/shop"]}`})
	g.refuses(`number 1 of the "repos" has a login in it`, "push", "origin", "HEAD:bad")
	if out, _ := g.try("push", "origin", "HEAD:bad"); strings.Contains(out, "secret") || strings.Contains(s.log.String(), "secret") {
		t.Errorf("the login is in the log or in what git prints:\n%s", out)
	}
	if branches := g.onServer(); !maps.Equal(branches, map[string]string{"main": good}) {
		t.Errorf("the server has %v", branches)
	}

	// The yes looks again, since a branch can be from before the server read projects.
	g.run("rm", "-r", "--quiet", "projects")
	g.commit(nil)
	g.run("push", "origin", "HEAD:later") // with the bad commit, which comes before it
	s.sql(`UPDATE branches SET commit = $1`, bad)
	equal(t, app.says("later", bad).refusedWith(), "bad_project")
}

func TestProjectFile(t *testing.T) {
	t.Parallel()
	repos := func(addresses ...string) string {
		b, _ := json.Marshal(map[string]any{"repos": addresses})
		return string(b)
	}
	for text, want := range map[string]string{
		`{"repos": ["https://example.com/a"], "size": {"cpus": 1, "memoryMiB": 1, "diskGiB": 1}, "timeout": 1}`: "",
		`{"repos": ["https://example.com/a"], "size": null, "timeout": 1440}`:                                   "",
		`{"repos": ["https://example.com/a"], "size": {"cpus": -1}}`:                                            "at least one processor",
		`{"repos": ["https://example.com/a"], "size": {"cpu": 1}}`:                                              `unknown field "cpu"`,
		`{"repos": ["https://example.com/a"], "timeout": 0}`:                                                    "from 1 to 1440",
		`{"repos": ["https://example.com/a"], "timeout": 1441}`:                                                 "from 1 to 1440",
		`{"repos": ["https://example.com/a"], "timeout": 1.5}`:                                                  `the "timeout" cannot be a number 1.5`,
		`{"repos": ["https://example.com/a"], "script": "x"}`:                                                   `unknown field "script"`,
		`{"repos": ["https://example.com/a"]} {}`:                                                               "something follows",
		`{"repos": "https://example.com/a"}`:                                                                    `the "repos" cannot be a string`,
		`{"repos": [null]}`:                                                                                     "is not an address",
		`{"repos": []}`:                                                                                         `no "repos"`,
		`null`:                                                                                                  `no "repos"`,
		``:                                                                                                      "the file is empty",
		`{"repos": [`:                                                                                           "ends too early",
		`[]`:                                                                                                    "has to hold a JSON object",
		// Two repos cannot get the same folder.
		repos("https://github.com/a/shop", "https://github.com/b/shop.git"):  `would both get the folder "shop"`,
		repos("https://github.com/a/shop/", "git@example.com:shop.git"):      `would both get the folder "shop"`,
		repos("ssh://git@example.com:22/~ada/shop.git/", "example.com:shop"): `would both get the folder "shop"`,
		repos("https://example.com/shop", "https://example.com/shop-api"):    "",
		// A token can stand in place of a name.
		repos("https://token@github.com/a/shop"):   "has a login",
		repos("https://:token@github.com/a/shop"):  "has a login",
		repos("http://a:b@localhost/shop"):         "has a login",
		repos("ssh://git:secret@example.com/shop"): "has a login",
		repos("ada:secret@example.com:shop"):       "has a login",
		repos("ssh://git@example.com/shop"):        "",
		repos("http://localhost:8080/shop"):        "",
		repos("https://[::1]:8080/a/.github"):      "",
		// Git would start a program for these, or read a folder of the machine.
		repos("ext::sh -c x"):                                             "is not an address",
		repos("-oProxyCommand=x:shop"):                                    "is not an address",
		repos("ssh://-oProxyCommand=x/shop"):                              "is not an address",
		repos("ssh://-oProxy@host/shop"):                                  "is not an address",
		repos("file:///home/ada/shop"):                                    "is not an address",
		repos("/home/ada/shop"):                                           "is not an address",
		repos("../shop"):                                                  "is not an address",
		repos("https:///shop"):                                            "is not an address",
		repos("https://example.com/shop?a=b"):                             "is not an address",
		repos("https://example.com/shop\n"):                               "is not an address",
		repos("https://example.com/%zz"):                                  "is not an address",
		repos("https://example.com"):                                      "does not end in a name",
		repos("https://example.com/a/.."):                                 "does not end in a name",
		repos("https://example.com/a/sh%6fp", "https://example.com/shop"): "", // git does not decode the name
		repos("https://example.com/a/.git"):                               "does not end in a name",
	} {
		_, err := readProject([]byte(text))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
}

// TestProjectsInAnyOrder compares the list with a model, after yeses, placements and removals of machines in random orders, some at the same time.
func TestProjectsInAnyOrder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))

	names := []string{"a", "b", "c", "d"}
	places, repos := map[string]string{}, map[string]string{} // the model, for the projects on main
	had := map[string]map[string]bool{}                       // the machines that have or had each project, without those that are gone
	machines := []string{app.addMachine("0").id, app.addMachine("1").id}
	for step := range 80 {
		name, at := names[r.IntN(len(names))], r.IntN(len(machines))
		_, exists := places[name]
		switch action := r.IntN(10); {
		case action < 3: // some projects change, come or go
			for _, name := range names {
				place, exists := places[name]
				switch {
				case r.IntN(2) == 0:
				case exists && place == "" && r.IntN(2) == 0:
					g.run("rm", "-r", "--quiet", "projects/"+name)
					delete(places, name)
					delete(repos, name)
					delete(had, name)
				default:
					if !exists {
						had[name] = map[string]bool{}
					}
					repos[name] = fmt.Sprintf("https://example.com/%d", step)
					places[name] = places[name] // an empty text for a new one
					g.write(map[string]string{"projects/" + name + "/project.json": `{"repos": ["` + repos[name] + `"]}`})
					g.run("add", "--all")
				}
			}
			g.commit(nil)
			g.accepts(app)
		case action < 7:
			code := app.place(name, machines[at]).refusedWith()
			switch {
			case !exists:
				equal(t, code, "no_project")
			case places[name] != "" && places[name] != machines[at]:
				equal(t, code, "on_machine")
			default:
				equal(t, code, "")
				places[name] = machines[at]
				had[name][machines[at]] = true
			}
		case action == 7:
			if places[name] == "" {
				equal(t, app.takeOff(name).StatusCode == http.StatusNoContent, exists)
			} else {
				app.forgoes(list, name)
				places[name] = ""
			}
		default: // a machine goes, while a project comes to it
			gone := machines[at]
			placed := make(chan string, 1)
			go func() { placed <- app.place(name, gone).refusedWith() }()
			equal(t, app.call("DELETE", "/api/machines/"+gone).StatusCode, http.StatusNoContent)
			if code := <-placed; !slices.Contains([]string{"", "no_project", "on_machine", "no_machine"}, code) {
				t.Fatalf("step %d: the placement is refused with %s", step, code)
			}
			for name, machine := range places {
				if machine == gone {
					places[name] = ""
				}
				delete(had[name], gone)
			}
			machines[at] = app.addMachine(fmt.Sprint(step)).id
		}
		eventually(t, 2*time.Second, fmt.Sprintf("the projects are right after step %d", step), func() bool {
			got := list()
			return maps.Equal(placesOf(got), places) && !slices.ContainsFunc(got, func(p Project) bool {
				different := len(p.Machines) != len(had[p.Name]) || slices.ContainsFunc(p.Machines, func(m string) bool { return !had[p.Name][m] })
				return p.Repos[0] != repos[p.Name] || different
			})
		})
	}
}

func TestNewProjects(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	box := ada.addMachine("box").join()
	list, atAlan := ada.followProjects(), alan.followProjects()
	add := func(name, more string) reply {
		t.Helper()
		return ada.call("POST", "/api/projects", fmt.Sprintf(`{"name":%q,"repos":["https://example.com/code.git"]%s}`, name, more))
	}

	// The first commit of a repo, and one on top of what it has.
	equal(t, add("blog", "").StatusCode, http.StatusNoContent)
	g := box.git().clone()
	g.commit(map[string]string{"projects/README.md": "My projects", "personal/setup": "#!/bin/sh\n"})
	g.accepts(ada)
	equal(t, add("shop", `,"size":{"cpus":2},"setup":"#!/bin/bash\r\nset -eu\r\n\n"`).StatusCode, http.StatusNoContent)
	eventually(t, 2*time.Second, "both are there", func() bool {
		return maps.Equal(placesOf(list()), map[string]string{"blog": "", "shop": ""}) && *list()[1].Size == Size{2, 8192, 40}
	})
	equal(t, len(atAlan()), 0)

	g.run("pull", "--quiet", "--ff-only", "origin", "main")
	equal(t, g.run("show", "HEAD:projects/shop/setup"), "#!/bin/bash\nset -eu")
	equal(t, g.run("show", "--format=%an: %s", "--summary", "HEAD"),
		"Hyperspanner: Add the project shop\n\n create mode 100644 projects/shop/project.json\n create mode 100755 projects/shop/setup")
	equal(t, g.run("ls-tree", "--name-only", "HEAD", "projects/blog/"), "projects/blog/project.json")
	g.run("fsck", "--strict")

	for name, more := range map[string]string{
		"../shop": "", "Shop": "", "": "",
		"login":  `,"repos":["https://ada:secret@example.com/code.git"]`,
		"no":     `,"repos":[]`,
		"twice":  `,"repos":["https://example.com/a/code","https://example.com/b/code"]`,
		"tiny":   `,"size":{"cpus":-1}`,
		"script": `,"setup":"npm ci"`,
		"long":   `,"setup":"#!` + strings.Repeat("a", maxSetupScript) + `"`,
	} {
		if r := add(name, more); r.refusedWith() != "bad_project" || strings.Contains(r.body, "secret") {
			t.Errorf("%q: %s", name, r.body)
		}
	}
	equal(t, add("shop", "").refusedWith(), "project_exists")
	equal(t, ada.call("POST", "/api/projects", "no").StatusCode, http.StatusBadRequest)
	head := g.run("rev-parse", "HEAD")
	g.run("fetch", "--quiet", "origin")
	equal(t, g.run("rev-parse", "origin/main"), head)
	if strings.Contains(s.log.String(), "set -eu") {
		t.Error("the script is in the log")
	}

	// The output comes from the runner, so the server refuses without one that can send it.
	equal(t, ada.call("GET", "/api/projects/shop/output").refusedWith(), "on_no_machine")
	equal(t, ada.call("GET", "/api/projects/none/output").refusedWith(), "no_project")
	equal(t, ada.place("shop", box.id).StatusCode, http.StatusNoContent)
	equal(t, ada.call("GET", "/api/projects/shop/output").refusedWith(), "not_connected")
	equal(t, alan.call("GET", "/api/machines/"+box.id+"/personal/output").refusedWith(), "no_machine")
}
