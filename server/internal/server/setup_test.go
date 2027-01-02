package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The runner sets up the projects of its machine. In these tests, a minute of a script takes three seconds (helpers_test.go).

// gitHost stands in for a place such as GitHub, and has private repos.
type gitHost struct {
	*httptest.Server
	t     *testing.T
	root  string
	began chan struct{} // has a value once a clone hangs, if there are hangs
	hangs chan struct{} // a clone waits until it is closed, or is nil
}

func newGitHost(t *testing.T, repos ...string) *gitHost {
	t.Helper()
	h := &gitHost{t: t, root: t.TempDir(), began: make(chan struct{}, 10)}
	work := filepath.Join(h.root, "work")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Ada", "-c", "user.email=ada@example.com"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h.root, "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "--quiet", "--initial-branch=main", work)
	check(t, os.WriteFile(filepath.Join(work, "code"), []byte("code\n"), 0o600))
	git("-C", work, "add", "code")
	git("-C", work, "commit", "--quiet", "--message=Code")
	for _, repo := range repos {
		git("clone", "--quiet", "--bare", work, filepath.Join(h.root, repo+".git"))
	}
	path, err := exec.Command("git", "--exec-path").Output()
	check(t, err)
	backend := &cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(path)), "git-http-backend"), Env: []string{"GIT_PROJECT_ROOT=" + h.root, "GIT_HTTP_EXPORT_ALL=1"}}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, password, _ := r.BasicAuth(); password != "the-login" {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if h.hangs != nil && r.Method == "POST" {
			h.began <- struct{}{}
			<-h.hangs
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(h.Close)
	return h
}

// login is a script that gives Git on the machine the login.
func (h *gitHost) login() string {
	return fmt.Sprintf("git config --global credential.helper store\necho '%s' >~/.git-credentials\n", strings.Replace(h.URL, "://", "://ada:the-login@", 1))
}

func (h *gitHost) project(timeout int, repos ...string) string {
	for i, repo := range repos {
		repos[i] = fmt.Sprintf("%q", h.URL+"/"+repo+".git")
	}
	text := `{"repos": [` + strings.Join(repos, ", ") + `]`
	if timeout > 0 {
		text += fmt.Sprintf(`, "timeout": %d`, timeout)
	}
	return text + "}"
}

// scripts writes programs for the shell into the clone.
func (g *testGit) scripts(texts map[string]string) {
	g.t.Helper()
	for path, text := range texts {
		g.write(map[string]string{path: "#!/bin/sh\nset -e\n" + text})
		check(g.t, os.Chmod(filepath.Join(g.dir, path), 0o700))
	}
}

// ran returns the lines that scripts have written on the machine.
func (r *realRunner) ran() []string {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(r.state), "ran"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (r *realRunner) hasRun(lines ...string) {
	r.t.Helper()
	if got := r.ran(); !slices.Equal(got, lines) {
		r.t.Fatalf("the scripts that ran: %q, want %q", got, lines)
	}
}

// The function setupIs waits until the setup of a project, or of a machine, is as it should be.
func setupIs(t *testing.T, get func() *wire.Setup, state, step string, texts ...string) {
	t.Helper()
	var last *wire.Setup
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		last = get()
		if last != nil && last.State == state && last.Step == step && !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(last.Error, text) }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the setup is %+v, want %s %s with %q", last, state, step, texts)
		}
	}
}

func (a testApp) setupOf(list func() []Project, name string) func() *wire.Setup {
	return func() *wire.Setup {
		for _, p := range list() {
			if p.Name == name && p.Setup != nil {
				return &p.Setup.Setup
			}
		}
		return nil
	}
}

func (a testApp) setupOfMachine(id string) func() *wire.Setup {
	return func() *wire.Setup {
		if s := a.machine(id).Setup; s != nil {
			return &s.Setup
		}
		return nil
	}
}

func TestProjectOnNewMachines(t *testing.T) {
	_, app, f := newBackendServer(t)
	host := newGitHost(t, "shop", "shop-api", "blog")
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	g.scripts(map[string]string{
		"personal/setup": `test -z "$HYPERSPANNER_PROJECT$HYPERSPANNER_PROJECT_DIR"
test ! -e ~/projects
echo personal >>~/ran
` + host.login(),
		"shared/check": `test "$1" = "$HYPERSPANNER_PROJECT"
test "$HYPERSPANNER_PROJECT_DIR" = "$HOME/projects/$1"
echo "$1" >>~/ran
`,
		"projects/shop/setup": `test -f project.json
cat "$HYPERSPANNER_PROJECT_DIR/shop/code" "$HYPERSPANNER_PROJECT_DIR/shop-api/code"
../../shared/check shop
echo made >>"$HYPERSPANNER_PROJECT_DIR/shop/code" # a clone that is there stays as it is
`,
		"projects/blog/setup": "../../shared/check blog\n",
	})
	g.commit(map[string]string{
		"projects/shop/project.json": host.project(0, "shop", "shop-api"),
		"projects/blog/project.json": host.project(0, "blog"),
		"projects/none/project.json": host.project(0, "blog"), // has no script
	})
	g.accepts(app)

	first := app.create("first")
	equal(t, app.place("shop", first).StatusCode, http.StatusNoContent)
	m := app.sleeperOf(f, first)
	setupIs(t, app.setupOf(list, "shop"), wire.SetupDone, "")
	setupIs(t, app.setupOfMachine(first), wire.SetupDone, "")
	m.hasRun("personal", "shop")
	shop := filepath.Join(filepath.Dir(m.state), "projects", "shop", "shop")
	equal(t, m.git(shop, "remote", "get-url", "origin"), host.URL+"/shop.git")
	m.needed()

	// It starts again, and sets up only what is new.
	m.sleeps()
	equal(t, app.place("blog", first).StatusCode, http.StatusNoContent)
	equal(t, app.place("none", first).StatusCode, http.StatusNoContent)
	app.must(first, "start")
	setupIs(t, app.setupOf(list, "blog"), wire.SetupDone, "")
	setupIs(t, app.setupOf(list, "none"), wire.SetupDone, "")
	m.hasRun("personal", "shop", "blog")

	// A repo that is new is cloned, and the others stay.
	g.commit(map[string]string{"projects/shop/project.json": host.project(0, "shop", "shop-api", "blog")})
	g.accepts(app)
	eventually(t, 20*time.Second, "the setup ran again", func() bool { return len(m.ran()) == 4 })
	setupIs(t, app.setupOf(list, "shop"), wire.SetupDone, "")
	m.hasRun("personal", "shop", "blog", "shop")
	code, err := os.ReadFile(filepath.Join(shop, "code"))
	check(t, err)
	equal(t, string(code), "code\nmade\nmade\n")
	_, err = os.Stat(filepath.Join(filepath.Dir(shop), "blog", "code"))
	check(t, err)

	// Only the person's own work would be lost with the machine, and not the runner's clone of their repo.
	d := app.deletes(first, "")
	eventually(t, 20*time.Second, "the deletion asks", func() bool { d = app.asks(first); return d != nil })
	if len(d.Loss.Repos) != 1 || d.Loss.Repos[0].Path != shop || len(d.Loss.Sessions) != 0 {
		t.Errorf("the loss is %+v", d.Loss)
	}
	app.deletes(first, d.ID)
	app.deleted(f, first)
	eventually(t, 5*time.Second, "the project is on no machine", func() bool { return placesOf(list())["shop"] == "" })
	equal(t, app.setupOf(list, "shop")() == nil, true)

	second := app.newSleeper(f, "second")
	setupIs(t, app.setupOfMachine(second.id), wire.SetupDone, "")
	equal(t, app.place("shop", second.id).StatusCode, http.StatusNoContent)
	setupIs(t, app.setupOf(list, "shop"), wire.SetupDone, "")
	second.hasRun("personal", "shop")
}

func TestFailedSetups(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	host := newGitHost(t, "shop")
	b := app.newBox("box")
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	shop, blog, machine := app.setupOf(list, "shop"), app.setupOf(list, "blog"), app.setupOfMachine(b.id)
	g.scripts(map[string]string{
		"personal/setup":      "printf 'no \\0 agents\\n'\nexit 3\n",
		"projects/shop/setup": "echo shop >>~/ran\n",
		"projects/blog/setup": "echo blog >>~/ran\n",
	})
	good := host.project(0, "shop")
	g.commit(map[string]string{"projects/shop/project.json": good, "projects/blog/project.json": good})
	g.accepts(app)
	equal(t, app.place("shop", b.id).StatusCode, http.StatusNoContent)
	equal(t, app.place("blog", b.id).StatusCode, http.StatusNoContent)

	setupIs(t, machine, wire.SetupFailed, wire.StepSetup, "personal/setup failed: exit status 3", "agents")
	setupIs(t, shop, wire.SetupWaits, "")
	b.open(app, "one") // an agent can repair it

	g.scripts(map[string]string{"personal/setup": "echo personal >>~/ran\n"})
	g.commit(nil)
	g.accepts(app)
	setupIs(t, shop, wire.SetupFailed, wire.StepClone, "could not read Username", "If the repo is private, personal/setup has to give")
	setupIs(t, machine, wire.SetupDone, "")
	b.hasRun("personal")

	// With the login, the projects that failed are tried again. The failure of one does not hold up the other.
	g.scripts(map[string]string{"personal/setup": host.login(), "projects/blog/setup": "echo blog >>~/ran\necho secret-output\nfalse\n"})
	g.commit(nil)
	g.accepts(app)
	setupIs(t, blog, wire.SetupFailed, wire.StepSetup, "projects/blog/setup failed: exit status 1", "secret-output")
	setupIs(t, shop, wire.SetupDone, "")
	b.hasRun("personal", "blog", "shop")
	for name, log := range map[string]string{"runner": b.log.String(), "server": s.log.String()} {
		if strings.Contains(log, "secret-output") {
			t.Errorf("the log of the %s has the output", name)
		}
	}
	out, err := os.ReadFile(filepath.Join(b.state, "setups", "projects", "blog.setup.out"))
	check(t, err)
	equal(t, string(out), "secret-output\n")

	// A script that hangs is ended with all that it has started.
	g.scripts(map[string]string{"projects/blog/setup": "echo begun\nsetsid sleep 1000 &\necho $! >~/pid\nsleep 1000\n"})
	g.commit(map[string]string{"projects/blog/project.json": host.project(1, "shop")})
	g.accepts(app)
	setupIs(t, blog, wire.SetupRuns, wire.StepSetup)
	setupIs(t, blog, wire.SetupFailed, wire.StepSetup, "it took longer than 3s", "begun")
	pid, err := os.ReadFile(filepath.Join(filepath.Dir(b.state), "pid"))
	check(t, err)
	if cmd, _ := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/cmdline"); strings.Contains(string(cmd), "sleep") {
		t.Error("a program of the script still runs")
	}

	check(t, os.Chmod(filepath.Join(g.dir, "projects/blog/setup"), 0o600))
	g.commit(nil)
	g.accepts(app)
	setupIs(t, blog, wire.SetupFailed, wire.StepSetup, "make it executable with git update-index --chmod=+x projects/blog/setup")

	// A link to a script that is missing is not the same as no script.
	check(t, os.Remove(filepath.Join(g.dir, "projects/blog/setup")))
	check(t, os.Symlink("../../shared/setup", filepath.Join(g.dir, "projects/blog/setup")))
	g.commit(nil)
	g.accepts(app)
	setupIs(t, blog, wire.SetupFailed, wire.StepSetup, "projects/blog/setup in your repo is a link to a file that does not exist")

	// The folder of a project is a repo of the person's, which stays as it is.
	g.commit(map[string]string{"projects/new/project.json": good})
	g.accepts(app)
	own := filepath.Join(filepath.Dir(b.state), "projects", "new")
	check(t, os.Mkdir(own, 0o700))
	b.git(own, "init", "--quiet")
	equal(t, app.place("new", b.id).StatusCode, http.StatusNoContent)
	setupIs(t, app.setupOf(list, "new"), wire.SetupFailed, wire.StepClone, "is a repo itself")

	// A clone of the person's repo that is damaged is made again.
	b.stop()
	check(t, os.WriteFile(filepath.Join(b.state, "repo", ".git", "HEAD"), nil, 0o600))
	b.start()
	check(t, os.Remove(filepath.Join(g.dir, "projects/blog/setup")))
	g.scripts(map[string]string{"projects/blog/setup": "echo blog again >>~/ran\n"})
	g.commit(nil)
	g.accepts(app)
	setupIs(t, blog, wire.SetupDone, "")
	b.hasRun("personal", "blog", "shop", "blog again")
}

func TestSetupCutOff(t *testing.T) {
	_, app, f := newBackendServer(t)
	host := newGitHost(t, "shop")
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	shop := app.setupOf(list, "shop")
	g.scripts(map[string]string{
		"personal/setup":      host.login(),
		"projects/shop/setup": "echo begun >>~/ran\ntest -e ~/go || sleep 1000\necho ended >>~/ran\n",
	})
	g.commit(map[string]string{"projects/shop/project.json": host.project(0, "shop")})
	g.accepts(app)
	m := app.newSleeper(f, "box")
	home := filepath.Dir(m.state)

	// The machine loses its power during a clone.
	host.hangs = make(chan struct{})
	equal(t, app.place("shop", m.id).StatusCode, http.StatusNoContent)
	setupIs(t, shop, wire.SetupRuns, wire.StepClone)
	<-host.began
	m.stays("script")
	f.setPower(m.id, stateStopped)
	eventually(t, 10*time.Second, "the machine is off", func() bool { return !app.connected(m.id) })
	if _, err := os.Stat(filepath.Join(home, "projects", "shop", "shop")); err == nil {
		t.Error("half a clone has the name of a whole one")
	}
	close(host.hangs)

	// The server starts it again. Then its runner ends during the script, and later the machine.
	runs := func(n int) {
		t.Helper()
		eventually(t, 30*time.Second, fmt.Sprintf("the script runs for the time %d", n), func() bool { return len(m.ran()) == n && m.ran()[0] == "begun" })
	}
	runs(1)
	setupIs(t, shop, wire.SetupRuns, wire.StepSetup)
	m.stays("script")
	old := m.proc
	m.stop()
	m.start()
	equal(t, m.proc != old, true)
	runs(2)
	f.setPower(m.id, stateStopped)
	eventually(t, 10*time.Second, "the machine is off", func() bool { return !app.connected(m.id) })
	runs(3)
	check(t, os.WriteFile(filepath.Join(home, "go"), nil, 0o600))
	m.stop()
	m.start()
	setupIs(t, shop, wire.SetupDone, "")
	m.hasRun("begun", "begun", "begun", "begun", "ended")
	m.needed()
	if left, _ := filepath.Glob(filepath.Join(home, "projects", ".*")); len(left) > 0 {
		t.Errorf("there is still %v", left)
	}

	// A script that hangs does not hold up the deletion.
	check(t, os.Remove(filepath.Join(home, "go")))
	g.commit(map[string]string{"projects/shop/new": "file"})
	g.accepts(app)
	runs(6)
	app.deletes(m.id, "")
	eventually(t, 20*time.Second, "the machine is deleted", func() bool { return !app.has(m.id) })
}

// A fetch that hangs and fails again and again keeps the machine awake only the first time.
func TestSleepWithoutFetch(t *testing.T) {
	_, app, f := newBackendServer(t)
	g := app.addMachine("git").join().git().clone()
	m := app.newSleeper(f, "box")
	first, later, end := make(chan struct{}), make(chan struct{}, 100), make(chan struct{})
	var count atomic.Int32
	hangs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) <= 2 { // the first try, which also tries a new clone
			<-first
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		later <- struct{}{}
		<-end
	}))
	t.Cleanup(hangs.Close)
	t.Cleanup(func() { close(end) })
	config := filepath.Join(filepath.Dir(m.state), ".gitconfig")
	check(t, os.WriteFile(config, fmt.Appendf(nil, "[url \"%s/\"]\n\tinsteadOf = %s/\n", hangs.URL, m.network.url), 0o600))

	g.scripts(map[string]string{"personal/setup": "echo personal >>~/ran\n"})
	g.commit(nil)
	g.accepts(app)
	setupIs(t, app.setupOfMachine(m.id), wire.SetupRuns, wire.StepFetch)
	m.stays("script")
	close(first)
	setupIs(t, app.setupOfMachine(m.id), wire.SetupFailed, wire.StepFetch)
	<-later
	m.sleeps()

	check(t, os.Remove(config))
	app.must(m.id, "start")
	setupIs(t, app.setupOfMachine(m.id), wire.SetupDone, "")
	m.hasRun("personal")
}

// A change of which projects are on the machine counts at once, also while the setup of one runs.
func TestProjectsChangeDuringSetup(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	host := newGitHost(t, "code")
	b := app.newBox("box")
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	g.scripts(map[string]string{
		"personal/setup":   host.login(),
		"projects/a/setup": "echo a >>~/ran\nsleep 1000\n",
		"projects/b/setup": "echo b >>~/ran\n",
		"projects/c/setup": "echo c >>~/ran\n",
	})
	g.commit(map[string]string{
		"projects/a/project.json": host.project(60, "code"),
		"projects/b/project.json": host.project(0, "code"),
		"projects/c/project.json": host.project(0, "code"),
	})
	g.accepts(app)
	equal(t, app.place("a", b.id).StatusCode, http.StatusNoContent)
	equal(t, app.place("b", b.id).StatusCode, http.StatusNoContent)
	setupIs(t, app.setupOf(list, "a"), wire.SetupRuns, wire.StepSetup)
	equal(t, app.place("c", b.id).StatusCode, http.StatusNoContent)
	setupIs(t, app.setupOf(list, "c"), wire.SetupWaits, "")
	equal(t, app.takeOff("b").StatusCode, http.StatusNoContent)
	equal(t, app.takeOff("a").StatusCode, http.StatusNoContent)
	setupIs(t, app.setupOf(list, "c"), wire.SetupDone, "")
	b.hasRun("a", "c")
}

// TestSetupsInAnyOrder compares which scripts run with a model, after changes, placements and restarts in random orders.
func TestSetupsInAnyOrder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	host := newGitHost(t, "code")
	b := app.newBox("box")
	check(t, os.WriteFile(filepath.Join(filepath.Dir(b.state), ".gitconfig"), fmt.Appendf(nil, "[url %q]\n\tinsteadOf = %s/\n", host.root+"/", host.URL), 0o600))
	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))

	// The scripts of the version 3 fail. The project z gets a new version in each step, and so ends each of them.
	names := []string{"a", "b", "c"}
	versions, done, failed := map[string]int{}, map[string]int{}, map[string]string{} // failed has what the attempt depended on
	placed := map[string]bool{"z": true}
	var want []string
	change := func(name string, version int) {
		versions[name] = version
		path, code := "projects/"+name, 0
		if version == 3 && name != "z" {
			code = 1
		}
		if name == personalName {
			path = name
		} else {
			g.write(map[string]string{path + "/project.json": host.project(0, "code")})
		}
		g.scripts(map[string]string{path + "/setup": fmt.Sprintf("echo %s %d >>~/ran\nexit %d\n", name, version, code)})
	}
	change(personalName, 1)
	for _, name := range append(names, "z") {
		change(name, 1)
	}
	g.commit(nil)
	g.accepts(app)
	// run is the model of what the runner does with this, and returns whether the setup works.
	run := func(name, attempt string) bool {
		v := versions[name]
		if done[name] == v {
			return true
		}
		if failed[name] == attempt {
			return false
		}
		want = append(want, fmt.Sprintf("%s %d", name, v))
		delete(done, name)
		delete(failed, name)
		if v == 3 && name != "z" {
			failed[name] = attempt
			return false
		}
		done[name] = v
		return true
	}
	equal(t, app.place("z", b.id).StatusCode, http.StatusNoContent)
	for step := range 40 {
		what := "nothing"
		if step > 0 {
			name := names[r.IntN(len(names))]
			switch action := r.IntN(10); {
			case action < 5:
				what = "changes"
				for _, name := range append([]string{personalName}, names...) {
					if r.IntN(3) == 0 {
						change(name, 1+r.IntN(3))
					}
				}
			case action < 8:
				what = "place or take off " + name
				if placed[name] = !placed[name]; placed[name] {
					equal(t, app.place(name, b.id).StatusCode, http.StatusNoContent)
				} else {
					equal(t, app.takeOff(name).StatusCode, http.StatusNoContent)
					delete(done, name)
					delete(failed, name)
				}
			default:
				what = "restart"
				b.stop()
				b.start()
			}
			change("z", step+1)
			g.commit(nil)
			g.accepts(app)
		}
		states := map[string]string{}
		ready := run(personalName, fmt.Sprint(versions[personalName]))
		for _, name := range append(names, "z") {
			if !placed[name] {
				continue
			}
			attempt := fmt.Sprint(versions[name], versions[personalName])
			switch {
			case ready && run(name, attempt), done[name] == versions[name]:
				states[name] = wire.SetupDone
			case failed[name] == attempt:
				states[name] = wire.SetupFailed
			default:
				states[name] = wire.SetupWaits
			}
		}
		var got map[string]string
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			got = map[string]string{}
			for _, p := range list() {
				if p.Machine != nil && p.Setup != nil {
					got[p.Name] = p.Setup.State
				}
			}
			// A state can be from before the last run, whose end the runner notes here.
			var ended struct{ Done, Failed map[string]any }
			text, _ := os.ReadFile(filepath.Join(b.state, "setups", "ended.json"))
			json.Unmarshal(text, &ended)
			if maps.Equal(got, states) && slices.Equal(b.ran(), want) && len(ended.Done) == len(done) && len(ended.Failed) == len(failed) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("step %d, %s: the states are %v, want %v\nthese ran: %q\nwant:      %q", step, what, got, states, b.ran(), want)
			}
		}
	}
}

const personalName = "personal"

// Each way in which main moves reaches the runners, whose clones of the person's repo follow it.
func TestRunnerFollowsMain(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	eventually(t, 5*time.Second, "the runner hears of its projects", func() bool { return box.projects.Load() == 1 })
	before := ""
	moves := func(what string, change func() reply) {
		t.Helper()
		heard := box.projects.Load()
		equal(t, change().StatusCode, http.StatusNoContent)
		eventually(t, 5*time.Second, what+" reaches the runner", func() bool { return box.projects.Load() > heard })
		req, _ := http.NewRequest("GET", s.url+"/api/runner/projects", nil)
		req.Header.Set("Authorization", "Bearer "+box.key)
		var list wire.MachineProjects
		check(t, json.Unmarshal([]byte(do(t, http.DefaultClient, req).body), &list))
		if list.Main == before || list.Main == "" {
			t.Errorf("%s: the list names the commit %q, and named %q before", what, list.Main, before)
		}
		before = list.Main
	}
	app.link(box.id, "/clock")
	publish := func(text string) func() reply {
		return func() reply {
			equal(t, box.sendsSource("clock", "/clock", sourceOf("Clock", text)).StatusCode, http.StatusNoContent)
			return app.publishes("clock", app.changes("clock", ""))
		}
	}
	moves("a publication", publish("one"))
	first := before
	moves("another one", publish("two"))
	moves("going back", func() reply { return app.backTo("clock", before, first) })
	moves("the removal", func() reply { return app.call("DELETE", "/api/plugins/clock", "") })
}

func TestSetupsOfARunner(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	box, other, foreign := ada.addMachine("box").join(), ada.addMachine("other").join(), alan.addMachine("box").join()
	list := ada.followProjects()
	g := box.git().clone()
	main := g.commit(map[string]string{
		"projects/b/project.json": `{"description": "\u0000", "repos": ["https://example.com/b"], "timeout": 5}`,
		"projects/a/project.json": `{"repos": ["https://example.com/a"]}`,
	})
	get := func(r *testRunner) string {
		req, _ := http.NewRequest("GET", s.url+"/api/runner/projects", nil)
		req.Header.Set("Authorization", "Bearer "+r.key)
		return strings.TrimSpace(do(t, http.DefaultClient, req).body)
	}
	equal(t, get(box), `{"main":"","projects":[]}`)
	g.accepts(ada)
	equal(t, ada.place("b", box.id).StatusCode, http.StatusNoContent)
	equal(t, ada.place("a", box.id).StatusCode, http.StatusNoContent)
	equal(t, get(box), `{"main":"`+main+`","projects":[{"name":"a","repos":["https://example.com/a"],"timeout":0},{"name":"b","repos":["https://example.com/b"],"timeout":5}]}`)
	equal(t, get(other), `{"main":"`+main+`","projects":[]}`)
	equal(t, get(foreign), `{"main":"","projects":[]}`)

	says := func(r *testRunner, text string) int {
		return r.put("/api/runner/setups", strings.NewReader(text)).StatusCode
	}
	report := `{"machine":{"state":"done"},"projects":{"a":{"state":"failed","step":"setup","error":"no \u0000 way"},"none":{"state":"done"}}}`
	equal(t, says(box, report), http.StatusNoContent)
	setupIs(t, ada.setupOf(list, "a"), wire.SetupFailed, wire.StepSetup, "no  way")
	equal(t, ada.setupOf(list, "b")() == nil, true)
	equal(t, ada.machine(box.id).Setup.State, wire.SetupDone)
	// What another machine says does not count.
	equal(t, says(other, `{"machine":{"state":"done"},"projects":{"a":{"state":"done"}}}`), http.StatusNoContent)
	equal(t, says(foreign, `{"machine":{"state":"done"},"projects":{"a":{"state":"done"}}}`), http.StatusNoContent)
	for _, text := range []string{``, `{}`, `{"machine":{"state":"done"}}`, `{"projects":{}}`} {
		equal(t, says(box, text), http.StatusBadRequest)
	}
	time.Sleep(200 * time.Millisecond)
	setupIs(t, ada.setupOf(list, "a"), wire.SetupFailed, wire.StepSetup, "no  way")
}
