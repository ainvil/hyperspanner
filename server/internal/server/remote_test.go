package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/dockertest"
)

// In these tests, a minute takes a second (helpers_test.go): the server looks at a remote every five seconds, and every half second while it is away.

const giteaPassword = "the/login of+the remote"

// gitea starts one for all tests, which ends with them.
var gitea = sync.OnceValues(func() (string, error) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	_, port, _ := net.SplitHostPort(free.Addr().String())
	free.Close()
	address := "http://127.0.0.1:" + port
	options := []string{"--network", "host"}
	for name, value := range map[string]string{
		"security__INSTALL_LOCK": "true", "database__DB_TYPE": "sqlite3", "server__DISABLE_SSH": "true",
		"server__HTTP_ADDR": "127.0.0.1", "server__HTTP_PORT": port, "server__ROOT_URL": address,
	} {
		options = append(options, "--env", "GITEA__"+name+"="+value)
	}
	container, _, err := dockertest.Start(nil, options, "gitea/gitea:1.27.3-rootless")
	if err != nil {
		return "", err
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		res, err := http.Get(address + "/api/healthz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("Gitea does not start: %v", err)
		}
	}
	out, err := exec.Command("docker", "exec", container, "gitea", "admin", "user", "create", "--username", "ada", "--password", giteaPassword,
		"--email", "ada@example.com", "--must-change-password=false").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gitea admin user create: %w\n%s", err, out)
	}
	return address, nil
})

// testRemote is a repo on Gitea, which the server reaches through a network of its own.
type testRemote struct {
	t       *testing.T
	address string // for the server
	host    string // of that address
	logins  string // the file
	away    atomic.Bool
	direct  string // the address for somebody else, with the login
}

func newRemote(t *testing.T) *testRemote {
	t.Helper()
	at, err := gitea()
	check(t, err)
	name := strings.ToLower(t.Name())
	req, err := http.NewRequest("POST", at+"/api/v1/user/repos", strings.NewReader(fmt.Sprintf(`{"name":%q,"private":true}`, name)))
	check(t, err)
	req.SetBasicAuth("ada", giteaPassword)
	req.Header.Set("Content-Type", "application/json")
	equal(t, do(t, http.DefaultClient, req).StatusCode, http.StatusCreated)
	to, err := url.Parse(at)
	check(t, err)
	r := &testRemote{t: t, logins: filepath.Join(t.TempDir(), "logins.json")}
	proxy := httputil.NewSingleHostReverseProxy(to)
	network := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if r.away.Load() {
			panic(http.ErrAbortHandler) // cuts the connection
		}
		proxy.ServeHTTP(w, q)
	}))
	t.Cleanup(network.Close)
	path := "/ada/" + name + ".git"
	r.address, r.host = network.URL+path, strings.TrimPrefix(network.URL, "http://")
	r.direct = "http://" + url.UserPassword("ada", giteaPassword).String() + "@" + to.Host + path
	r.login(giteaPassword)
	return r
}

// login writes the file with the logins, in which only Ada has one.
func (r *testRemote) login(password string) {
	r.t.Helper()
	b, _ := json.Marshal([]remoteLogin{{Sub: "ada", Address: "http://" + r.host, User: "ada", Password: password}})
	check(r.t, os.WriteFile(r.logins, b, 0o600))
}

func (r *testRemote) server() *testServer {
	return newServerWith(r.t, "ada,alan", map[string]string{"HYPERSPANNER_REMOTE_LOGINS_FILE": r.logins})
}

// somebody is another person with a clone of the remote.
func (r *testRemote) somebody(runner *testRunner) *testGit {
	r.t.Helper()
	g := runner.git()
	if out, err := g.in(g.home, "clone", r.direct, g.dir); err != nil {
		r.t.Fatalf("git clone: %v\n%s", err, out)
	}
	return g
}

// main returns the commit of the remote's main, or an empty text.
func (r *testRemote) main(g *testGit) string {
	r.t.Helper()
	commit, _, _ := strings.Cut(g.run("ls-remote", r.direct, "refs/heads/main"), "\t")
	return commit
}

// has waits for less than the five minutes after which the server looks anyway.
func (r *testRemote) has(g *testGit, commit string) {
	r.t.Helper()
	eventually(r.t, 3*time.Second, "the remote has the new main", func() bool { return r.main(g) == commit })
}

func (a testApp) setsRemote(address string) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]string{"address": address})
	return a.call("PUT", "/api/repo/remote", string(body))
}

func (a testApp) remote(method, path string) *remoteView {
	a.s.t.Helper()
	res := a.call(method, "/api/repo/remote"+path)
	equal(a.s.t, res.StatusCode, http.StatusOK)
	var got struct{ Remote *remoteView }
	check(a.s.t, json.Unmarshal([]byte(res.body), &got))
	return got.Remote
}

// looks has the server look at the remote now.
func (a testApp) looks() *remoteView {
	a.s.t.Helper()
	return a.remote("POST", "/sync")
}

// remoteAsks waits for the request with this commit.
func (a testApp) remoteAsks(requests func() []pluginRequest, commit string) {
	a.s.t.Helper()
	eventually(a.s.t, 10*time.Second, "the remote's commit asks", func() bool {
		for _, q := range requests() {
			if q.Branch == remoteBranch && q.Commit == commit {
				return true
			}
		}
		return false
	})
}

func TestRemote(t *testing.T) {
	r := newRemote(t)
	s := r.server()
	app, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	list, requests := app.followPlugins(), app.followRequests()
	runs := func(want map[string]string) {
		t.Helper()
		eventually(t, 5*time.Second, fmt.Sprint("the app runs ", want), func() bool { return app.runs(list, want) })
	}
	box := app.addMachine("box").join()
	g := box.git().clone()
	g.commit(pluginFiles("clock", "one"))
	g.accepts(app)

	// The guide's command for a clone, on a machine with an installed runner.
	guided := box.git()
	bin, state := filepath.Join(guided.home, ".local/bin"), filepath.Join(guided.home, ".local/state")
	check(t, errors.Join(os.MkdirAll(bin, 0o700), os.MkdirAll(state, 0o700),
		os.Symlink(runnerProgram, filepath.Join(bin, "hyperspanner-runner")), os.Symlink(guided.home, filepath.Join(state, "hyperspanner"))))
	guided.script(guided.home, strings.Replace(guideExample(t, "git clone "), "https://hyperspanner.example.com", s.url, 1))
	_, err := os.Stat(filepath.Join(guided.home, "hyperspanner-plugins/plugins/clock/plugin.json"))
	check(t, err)

	// Only the person whose login it is can use it.
	equal(t, app.remote("GET", "") == nil, true)
	equal(t, alan.setsRemote(r.address).refusedWith(), "no_login")
	equal(t, app.setsRemote("https://github.com/example/plugins.git").refusedWith(), "no_login")
	for _, bad := range []string{"", "plugins", "http://example.com/plugins.git", "http://" + r.host, strings.Replace(r.address, "://", "://ada:secret@", 1), "git@github.com:example/plugins.git", r.address + "?a=b"} {
		equal(t, app.setsRemote(bad).refusedWith(), "bad_remote")
	}
	equal(t, app.setsRemote(r.address+"/").StatusCode, http.StatusOK)
	r.has(g, app.mainNow())
	view := app.looks()
	equal(t, view.Address, r.address)
	equal(t, view.Current && view.Pushed != nil && view.Looked != nil && view.Problem == "" && view.Request == "", true)
	equal(t, alan.remote("GET", "") == nil, true)

	// After each change, also once the remote was away.
	two := g.commit(pluginFiles("clock", "two"))
	g.accepts(app)
	r.has(g, two)
	r.away.Store(true)
	three := g.commit(pluginFiles("clock", "three"))
	g.accepts(app)
	eventually(t, 5*time.Second, "the app shows that the remote is away", func() bool { return app.remote("GET", "").Problem != "" })
	view = app.remote("GET", "")
	equal(t, view.Current, false)
	equal(t, view.Pushed != nil, true)
	equal(t, r.main(g), two)
	r.away.Store(false)
	r.has(g, three)
	eventually(t, 2*time.Second, "the problem is gone", func() bool { return app.remote("GET", "").Problem == "" })

	// What somebody pushes to the remote asks, without a click. Nothing of it runs before the yes.
	other := r.somebody(box)
	four := other.commit(pluginFiles("clock", "four"))
	other.run("push", "origin", "main")
	app.remoteAsks(requests, four)
	equal(t, requests()[0].Machine, "")
	equal(t, requests()[0].MachineName, r.host)
	runs(map[string]string{"clock": "three"})
	equal(t, app.mainNow(), three)
	equal(t, app.remote("GET", "").Request, "asks")
	look := app.looksAt(remoteBranch)
	equal(t, look.Commit+look.Machine+look.Problem, four+r.host)
	equal(t, app.refuses(remoteBranch, four).StatusCode, http.StatusNoContent)
	equal(t, app.looks().Request, "refused")
	eventually(t, 2*time.Second, "the request is gone", func() bool { return len(requests()) == 0 })
	five := other.commit(pluginFiles("clock", "five"))
	other.run("push", "origin", "main")
	app.looks()
	app.remoteAsks(requests, five)
	runs(map[string]string{"clock": "three"})
	equal(t, app.says(remoteBranch, five).StatusCode, http.StatusOK)
	runs(map[string]string{"clock": "five"})
	equal(t, app.looks().Current, true)
	g.run("fetch", "--prune", "origin")
	g.run("reset", "--hard", "origin/main")

	// Both sides change: nothing is overwritten, and an agent merges them.
	r.away.Store(true)
	theirs := other.commit(pluginFiles("weather", "theirs"))
	other.run("push", "origin", "main")
	ours := g.commit(pluginFiles("notes", "ours"))
	g.accepts(app)
	r.away.Store(false)
	app.looks()
	app.remoteAsks(requests, theirs)
	equal(t, app.looks().Problem, refusedBothChanged.Text)
	equal(t, app.looksAt(remoteBranch).Problem, refusedBothChanged.Text)
	equal(t, app.says(remoteBranch, theirs).refusedWith(), "behind_main")
	equal(t, r.main(g), theirs)
	equal(t, app.mainNow(), ours)
	g.script(g.dir, guideExample(t, "git fetch origin\n"))
	equal(t, g.onServer()["both"], g.run("rev-parse", "HEAD"))
	g.refuses("the server itself keeps this branch", "push", "origin", "HEAD:"+remoteBranch)
	g.refuses("the server itself keeps this branch", "push", "origin", "--delete", remoteBranch)
	equal(t, app.says("both", g.run("rev-parse", "HEAD")).StatusCode, http.StatusOK)
	r.has(g, app.mainNow())
	runs(map[string]string{"clock": "five", "notes": "ours", "weather": "theirs"})
	view = app.looks()
	equal(t, view.Current && view.Problem == "" && view.Request == "", true)
	eventually(t, 2*time.Second, "the request is gone", func() bool { return len(requests()) == 0 })
	g.checkRepo()

	// A machine could not push this, since it cannot be built. The person sees why they cannot say yes.
	other.run("pull", "--ff-only", "origin", "main")
	broken := other.commit(map[string]string{"plugins/clock/plugin.json": "{"})
	other.run("push", "origin", "main")
	app.looks()
	app.remoteAsks(requests, broken)
	if look := app.looksAt(remoteBranch); !strings.Contains(look.Problem, "clock") || look.Plugins == nil {
		t.Errorf("the changes are %+v", look)
	}
	equal(t, app.says(remoteBranch, broken).refusedWith(), "bad_source")
	runs(map[string]string{"clock": "five", "notes": "ours", "weather": "theirs"})

	// A login that does not work any more shows, and a new one in the file counts at once.
	r.login("another password")
	answers := app.call("POST", "/api/repo/remote/sync").body + app.call("GET", "/api/repo/changes?branch="+remoteBranch).body
	if view := app.looks(); !strings.Contains(view.Problem, "refuses the login") {
		t.Errorf("the remote is %+v", view)
	}
	r.login(giteaPassword)
	equal(t, app.looks().Problem, "")

	// The requests of the remote go with it.
	equal(t, app.call("DELETE", "/api/repo/remote").StatusCode, http.StatusNoContent)
	equal(t, app.remote("GET", "") == nil, true)
	eventually(t, 2*time.Second, "the request is gone", func() bool { return len(requests()) == 0 })
	g.commit(pluginFiles("clock", "six"))
	g.accepts(app)
	time.Sleep(500 * time.Millisecond)
	equal(t, r.main(g), broken)
	noSecret(t, s, answers, giteaPassword, "another password")
}

// noSecret looks for passwords in the server's log, in all tables and in these answers to an app.
func noSecret(t *testing.T, s *testServer, answers string, secrets ...string) {
	t.Helper()
	rows, err := s.db.Query(t.Context(), `SELECT tablename::text FROM pg_tables WHERE schemaname = 'public'`)
	check(t, err)
	var tables []string
	for rows.Next() {
		var table string
		check(t, rows.Scan(&table))
		tables = append(tables, table)
	}
	check(t, rows.Err())
	for _, secret := range secrets {
		q := &http.Request{Header: http.Header{}}
		q.SetBasicAuth("ada", secret)
		for _, form := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret), strings.TrimPrefix(q.Header.Get("Authorization"), "Basic ")} {
			if strings.Contains(s.log.String(), form) {
				t.Errorf("the log has %q", form)
			}
			if strings.Contains(answers, form) {
				t.Errorf("an answer has %q", form)
			}
			for _, table := range tables {
				var found bool
				check(t, s.db.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM `+table+` AS r WHERE position($1 IN r::text) > 0)`, form).Scan(&found))
				if found {
					t.Errorf("the table %s has %q", table, form)
				}
			}
		}
	}
}

// The repo on the server is empty, and the remote has one that exists already.
func TestRemoteOfAnEmptyRepo(t *testing.T) {
	r := newRemote(t)
	s := r.server()
	app := s.signIn("ada", "Mac")
	list, requests := app.followPlugins(), app.followRequests()
	box := app.addMachine("box").join()
	other := r.somebody(box)
	equal(t, app.setsRemote(r.address).StatusCode, http.StatusOK)
	equal(t, app.looks().Problem, "") // both are empty
	first := other.commit(pluginFiles("clock", "one"))
	other.run("push", "origin", "HEAD:master")
	if view := app.looks(); !strings.Contains(view.Problem, "has no branch main") || !strings.Contains(view.Problem, "“master”") {
		t.Errorf("the remote is %+v", view)
	}
	other.run("push", "origin", "HEAD:main")
	equal(t, app.looks().Problem, "")
	app.remoteAsks(requests, first)
	equal(t, len(list()), 0)
	equal(t, app.mainNow(), "")
	equal(t, app.says(remoteBranch, first).StatusCode, http.StatusOK)
	eventually(t, 5*time.Second, "the plugin runs", func() bool { return app.runs(list, map[string]string{"clock": "one"}) })
	equal(t, app.looks().Current, true)
	equal(t, r.main(other), first)
}

// The two sides change in random orders, also while the remote is away. No commit gets lost on either side.
func TestRemoteInAnyOrder(t *testing.T) {
	r := newRemote(t)
	s := r.server()
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	g := box.git().clone()
	g.commit(pluginFiles("clock", "one"))
	g.accepts(app)
	equal(t, app.setsRemote(r.address).StatusCode, http.StatusOK)
	r.has(g, app.mainNow())
	other := r.somebody(box)
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))

	contains := func(newer, older string) bool {
		t.Helper()
		g.run("fetch", "--prune", "origin")
		g.run("fetch", r.direct, "main")
		_, err := g.try("merge-base", "--is-ancestor", older, newer)
		return err == nil
	}
	merge := func() {
		t.Helper()
		g.run("fetch", "--prune", "origin")
		g.run("reset", "--hard", "origin/main")
		if _, err := g.try("rev-parse", "--verify", "origin/"+remoteBranch); err != nil {
			return
		}
		g.run("merge", "--no-edit", "origin/"+remoteBranch)
		if g.run("rev-parse", "HEAD") != app.mainNow() {
			g.accepts(app)
		}
	}
	var made []string
	onRemote, onServer := r.main(g), app.mainNow()
	for step := range 40 {
		switch random.IntN(7) {
		case 0, 1:
			g.run("fetch", "--prune", "origin")
			g.run("reset", "--hard", "origin/main")
			made = append(made, g.commit(map[string]string{fmt.Sprintf("notes/ours-%d", step): "ours"}))
			g.accepts(app)
		case 2, 3:
			other.run("fetch", "origin")
			other.run("reset", "--hard", "origin/main")
			commit := other.commit(map[string]string{fmt.Sprintf("notes/theirs-%d", step): "theirs"})
			if _, err := other.try("push", "origin", "main"); err == nil { // else the server was faster
				made = append(made, commit)
			}
		case 4:
			r.away.Store(!r.away.Load())
		case 5:
			merge()
		case 6:
			app.looks()
			if at := g.onServer()[remoteBranch]; at != "" {
				if random.IntN(3) == 0 {
					app.refuses(remoteBranch, at)
				} else if res := app.says(remoteBranch, at); res.StatusCode != http.StatusOK && res.refusedWith() != "behind_main" {
					// While the remote is away, its branch stays on the server, also if main has got its commits with another branch.
					if res.refusedWith() != "no_change" || !contains(app.mainNow(), at) {
						t.Fatalf("step %d: %s", step, res.body)
					}
				}
			}
		}
		remoteNow, serverNow := r.main(g), app.mainNow()
		if !contains(remoteNow, onRemote) || !contains(serverNow, onServer) {
			t.Fatalf("step %d: main has lost commits: %s → %s on the remote, %s → %s on the server", step, onRemote, remoteNow, onServer, serverNow)
		}
		onRemote, onServer = remoteNow, serverNow
	}
	r.away.Store(false)
	app.looks()
	merge()
	view := app.looks()
	equal(t, view.Problem, "")
	equal(t, view.Current, true)
	equal(t, r.main(g), app.mainNow())
	for _, commit := range made {
		if !contains(app.mainNow(), commit) {
			t.Errorf("the commit %s is lost", commit)
		}
	}
	g.checkRepo()
}

func TestRemoteLogins(t *testing.T) {
	file := filepath.Join(t.TempDir(), "logins.json")
	one := `{"sub":"ada","address":"https://GitHub.com:443/","user":"ada","password":"secret"}`
	for text, want := range map[string]string{
		"[" + one + "]":                 "",
		"secret":                        "is not a JSON list",
		one:                             "is not a JSON list",
		"[" + one + "," + one + "]":     "the second one",
		`[{"address":"https://a.com"}]`: "lacks its sub",
		strings.Replace("["+one+"]", "GitHub.com:443/", "github.com/ada", 1): "without a path",
		strings.Replace("["+one+"]", "https", "http", 1):                     "without a path",
	} {
		check(t, os.WriteFile(file, []byte(text), 0o600))
		logins, err := readLogins(file)
		if want == "" {
			check(t, err)
			equal(t, logins[0].Address, "https://github.com")
		} else if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", text, err)
		}
	}
}
