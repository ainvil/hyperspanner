package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	cryptorand "crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testGit is the person's git on a machine, with a home folder and a configuration of its own.
type testGit struct {
	t      *testing.T
	runner *testRunner
	home   string
	dir    string // the clone
	helper string // the runner's program as git calls it
}

// git makes the machine's git ready. The key reaches it only as the docs say: through the runner's credential helper.
func (r *testRunner) git() *testGit {
	t := r.s.t
	t.Helper()
	home := t.TempDir()
	saved, _ := json.Marshal(map[string]string{"address": r.s.url, "key": r.key})
	check(t, os.WriteFile(filepath.Join(home, "server.json"), saved, 0o600))
	// This helper of the person saves each login that works.
	check(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(
		"[user]\n\tname = Ada\n\temail = ada@example.com\n[init]\n\tdefaultBranch = main\n[credential]\n\thelper = store\n[gc]\n\tauto = 0\n"), 0o600))
	return &testGit{t: t, runner: r, home: home, dir: filepath.Join(home, "clone"), helper: "!'" + runnerProgram + "' credential --state-dir '" + home + "'"}
}

// in runs git in a folder, and returns what it prints.
func (g *testGit) in(dir string, args ...string) (string, error) {
	return g.program(dir, "git", args...)
}

func (g *testGit) program(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + g.home, "GIT_CONFIG_GLOBAL=" + filepath.Join(g.home, ".gitconfig"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), g.runner.key) {
		g.t.Errorf("%s %s prints the key", name, args[0])
	}
	return string(out), err
}

// script runs commands of the guide for plugins in a shell.
func (g *testGit) script(dir, commands string) {
	g.t.Helper()
	if out, err := g.program(dir, "sh", "-ec", commands); err != nil {
		g.t.Fatalf("%s: %v\n%s", commands, err, out)
	}
}

func (g *testGit) try(args ...string) (string, error) { return g.in(g.dir, args...) }

func (g *testGit) run(args ...string) string {
	g.t.Helper()
	out, err := g.try(args...)
	if err != nil {
		g.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

// serverText matches a line that comes from the server, which git marks and fills up with spaces.
var serverText = regexp.MustCompile(`(?m)^remote: (.*?) *\n`)

// refuses runs git, which has to fail and to print this text.
func (g *testGit) refuses(text string, args ...string) {
	g.t.Helper()
	out, err := g.try(args...)
	if err == nil || !strings.Contains(serverText.ReplaceAllString(out, "$1\n"), text) {
		g.t.Fatalf("git %s: %v, without %q:\n%s", strings.Join(args, " "), err, text, out)
	}
}

func (g *testGit) cloneTo(dir string) (string, error) {
	return g.in(g.home, "clone", "--config", "credential.helper=", "--config", "credential.helper="+g.helper, g.runner.s.url+"/repo.git", dir)
}

func (g *testGit) clone() *testGit {
	g.t.Helper()
	if out, err := g.cloneTo(g.dir); err != nil {
		g.t.Fatalf("git clone: %v\n%s", err, out)
	}
	return g
}

func (g *testGit) write(files map[string]string) {
	g.t.Helper()
	for name, text := range files {
		name = filepath.Join(g.dir, name)
		check(g.t, os.MkdirAll(filepath.Dir(name), 0o700))
		check(g.t, os.WriteFile(name, []byte(text), 0o600))
	}
}

// commit saves these files, and returns the commit.
func (g *testGit) commit(files map[string]string) string {
	g.t.Helper()
	g.write(files)
	g.run("add", "--all")
	g.run("commit", "--quiet", "--allow-empty", "--message", "A change")
	return g.run("rev-parse", "HEAD")
}

// onServer returns the branches that the server has, with their commits.
func (g *testGit) onServer() map[string]string {
	g.t.Helper()
	found := map[string]string{}
	for line := range strings.Lines(g.run("ls-remote", "--heads", "origin")) {
		commit, ref, _ := strings.Cut(strings.TrimSpace(line), "\t")
		found[strings.TrimPrefix(ref, "refs/heads/")] = commit
	}
	return found
}

// checkRepo clones the server's repo anew, and has git check every object.
func (g *testGit) checkRepo() {
	g.t.Helper()
	dir := filepath.Join(g.home, "check")
	check(g.t, os.RemoveAll(dir))
	if out, err := g.cloneTo(dir); err != nil {
		g.t.Fatalf("git clone: %v\n%s", err, out)
	}
	if out, err := g.in(dir, "fsck", "--full", "--strict"); err != nil || strings.Contains(out, "dangling") {
		g.t.Fatalf("git fsck: %v\n%s", err, out)
	}
}

// says is the person's yes to a commit, after a look at how it differs from what main has now.
func (a testApp) says(branch, commit string) reply {
	a.s.t.Helper()
	return a.accepts(branch, commit, a.mainNow())
}

func (a testApp) accepts(branch, commit, main string) reply {
	a.s.t.Helper()
	b, _ := json.Marshal(map[string]string{"branch": branch, "commit": commit, "main": main})
	return a.call("POST", "/api/repo/main", string(b))
}

func (a testApp) mainNow() (main string) {
	a.s.t.Helper()
	check(a.s.t, a.s.db.QueryRow(a.s.t.Context(), `
		SELECT coalesce((SELECT main FROM repos WHERE repos.owner = apps.owner), '') FROM apps WHERE id = $1`, a.id).Scan(&main))
	return main
}

// pluginFiles are the files of a plugin in the repo.
func pluginFiles(id, text string) map[string]string {
	return inRepo(id, sourceOf(strings.ToUpper(id), text))
}

// runs says whether the app has exactly these plugins, each with a build that has the text.
func (a testApp) runs(list func() []Plugin, want map[string]string) bool {
	plugins := list()
	for _, p := range plugins {
		if p.Hash == nil || want[p.ID] == "" || !strings.Contains(a.call("GET", "/api/plugins/"+p.ID+"/"+*p.Hash).body, `"`+want[p.ID]+`"`) {
			return false
		}
	}
	return len(plugins) == len(want)
}

func TestBranchWaitsForTheYes(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, other, alan := s.signIn("ada", "Mac"), s.signIn("ada", "Second Mac"), s.signIn("alan", "Mac")
	box, second := ada.addMachine("box").join().git(), ada.addMachine("second").join().git()
	atAda, atOther := ada.followPlugins(), other.followPlugins()
	both := func(what string, want map[string]string) {
		t.Helper()
		eventually(t, 2*time.Second, what, func() bool { return ada.runs(atAda, want) && other.runs(atOther, want) })
	}

	// The repo begins empty. Also the first commit needs a yes.
	box.clone()
	first := box.commit(pluginFiles("clock", "one"))
	box.refuses("so push a branch", "push", "origin", "main")
	box.run("push", "origin", "main:first")
	equal(t, len(atAda()), 0)
	equal(t, ada.says("none", first).refusedWith(), "no_branch")
	equal(t, ada.says("first", strings.Repeat("1", 40)).refusedWith(), "other_commit")
	equal(t, ada.says("first", "first").refusedWith(), "bad_request")
	equal(t, alan.says("first", first).refusedWith(), "no_branch")
	equal(t, ada.says("first", first).body, `{"main":"`+first+`"}`+"\n")
	both("the plugin runs", map[string]string{"clock": "one"})
	equal(t, atAda()[0].Stays, true)
	equal(t, atAda()[0].Name, "CLOCK")
	if branches := box.onServer(); !maps.Equal(branches, map[string]string{"main": first}) {
		t.Errorf("the server has %v", branches)
	}

	// Another machine changes the plugin, which goes on as it was.
	second.clone()
	equal(t, second.run("rev-parse", "HEAD"), first)
	second.run("switch", "--create", "two")
	two := second.commit(pluginFiles("clock", "two"))
	second.run("push", "origin", "two")
	second.refuses("so push a branch", "push", "origin", "two:main")
	second.refuses("so push a branch", "push", "origin", ":main")
	both("the plugin is as it was", map[string]string{"clock": "one"})
	var machine string
	check(t, s.db.QueryRow(t.Context(), `SELECT machine FROM branches WHERE name = 'two'`).Scan(&machine))
	equal(t, machine, second.runner.id)

	// The server does not take a branch whose plugin cannot be built, and git says why.
	broken := pluginFiles("clock", "two")
	broken["plugins/clock/index.ts"] = "export default ("
	second.commit(broken)
	second.refuses("The plugin “clock” cannot be built:\nUnexpected end of file", "push", "origin", "two")
	second.refuses("index.ts:1:16", "push", "origin", "two:new")
	second.run("reset", "--hard", two)
	second.write(map[string]string{"plugins/Clock two/plugin.json": "{}"})
	second.commit(nil)
	second.refuses("Clock two", "push", "origin", "two")
	second.run("reset", "--hard", two)
	if branches := box.onServer(); !maps.Equal(branches, map[string]string{"main": first, "two": two}) {
		t.Errorf("the server has %v", branches)
	}

	// Two branches from the same main: after one yes, the other branch has to take in main first.
	box.run("switch", "--create", "notes")
	box.commit(map[string]string{"projects/plan.md": "Later", "plugins/README.md": "My plugins"}) // which mean nothing yet
	notes := box.commit(pluginFiles("notes", "note"))
	box.run("push", "origin", "notes")
	equal(t, ada.says("two", two).StatusCode, http.StatusOK)
	both("the new build runs", map[string]string{"clock": "two"})
	equal(t, ada.says("notes", notes).refusedWith(), "behind_main")
	box.run("fetch", "origin")
	box.run("merge", "origin/main")
	box.run("push", "origin", "notes")
	equal(t, ada.says("notes", notes).refusedWith(), "other_commit") // not the one that the person has seen
	merged := box.run("rev-parse", "HEAD")
	equal(t, ada.says("notes", merged).StatusCode, http.StatusOK)
	both("both plugins run", map[string]string{"clock": "two", "notes": "note"})

	// A commit that no longer has a plugin removes it.
	box.run("rm", "-r", "--quiet", "plugins/clock")
	box.commit(nil)
	box.run("push", "origin", "HEAD:notes")
	equal(t, ada.says("notes", box.run("rev-parse", "HEAD")).StatusCode, http.StatusOK)
	both("one is gone", map[string]string{"notes": "note"})
	second.run("pull", "origin", "main")
	second.checkRepo()

	// Another person has a repo of their own.
	foreign := alan.addMachine("box").join().git().clone()
	equal(t, len(foreign.onServer()), 0)
	foreign.refuses("", "fetch", "origin", merged)

	// Neither clone has the key, and the person's own helper has not saved it.
	for _, g := range []*testGit{box, second} {
		check(t, filepath.WalkDir(g.home, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() == "server.json" {
				return err
			}
			text, err := os.ReadFile(name)
			if bytes.Contains(text, []byte(g.runner.key)) || d.Name() == ".git-credentials" {
				t.Errorf("%s has the key", name)
			}
			return err
		}))
	}
	if strings.Contains(s.log.String(), box.runner.key) {
		t.Error("the log has the key")
	}

	// After its machine is removed, the key works no more. The branches stay.
	box.run("push", "origin", "HEAD:later")
	equal(t, ada.call("DELETE", "/api/machines/"+box.runner.id).StatusCode, http.StatusNoContent)
	box.refuses("", "fetch", "origin")
	equal(t, len(second.onServer()), 2)
}

func TestLinkInPlaceOfMain(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()
	runs := func(what string, want map[string]string) {
		t.Helper()
		eventually(t, 2*time.Second, what, func() bool { return app.runs(list, want) })
	}
	g := box.git().clone()
	accept := func() {
		t.Helper()
		g.run("push", "--force", "origin", "HEAD:change")
		equal(t, app.says("change", g.run("rev-parse", "HEAD")).StatusCode, http.StatusOK)
	}
	g.commit(pluginFiles("clock", "main"))
	accept()

	app.link(box.id, "/clock")
	app.link(box.id, "/new")
	eventually(t, time.Second, "what main has runs until the folder has a build", func() bool {
		plugins := list()
		return len(plugins) == 2 && plugins[0].Hash != nil && *plugins[0].Folder == "/clock" && plugins[1].Hash == nil && !plugins[1].Stays
	})
	equal(t, box.sendsSource("clock", "/clock", sourceOf("Clock", "folder")).StatusCode, http.StatusNoContent)
	equal(t, box.sendsSource("new", "/new", sourceOf("New", "folder")).StatusCode, http.StatusNoContent)
	runs("the folders run", map[string]string{"clock": "folder", "new": "folder"})

	// A yes does not end a link.
	g.commit(pluginFiles("clock", "main again"))
	accept()
	runs("the folders still run", map[string]string{"clock": "folder", "new": "folder"})
	for _, id := range []string{"clock", "new"} {
		equal(t, app.call("DELETE", "/api/plugins/"+id+"/link").StatusCode, http.StatusNoContent)
	}
	runs("main counts again", map[string]string{"clock": "main again"})

	// Removing the plugin is a commit on main, so that a branch from before does not bring it back.
	before := g.run("rev-parse", "HEAD")
	g.commit(pluginFiles("other", "other"))
	g.run("push", "origin", "HEAD:change")
	app.link(box.id, "/clock")
	equal(t, app.call("DELETE", "/api/plugins/clock").StatusCode, http.StatusNoContent)
	runs("nothing runs", map[string]string{})
	equal(t, app.call("DELETE", "/api/plugins/clock").refusedWith(), "no_plugin")
	equal(t, app.says("change", g.run("rev-parse", "HEAD")).refusedWith(), "behind_main")
	g.run("fetch", "origin")
	equal(t, g.run("rev-parse", "origin/main^"), before)
	equal(t, g.run("ls-tree", "-r", "--name-only", "origin/main"), "")
	equal(t, g.run("log", "-1", "--format=%s", "origin/main"), "Remove the plugin clock")
	g.run("merge", "origin/main")
	accept()
	runs("only the new one runs", map[string]string{"other": "other"})
	g.checkRepo()
}

// packedPackage is an archive as npm has it, with one file.
func packedPackage(text string) []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	w := tar.NewWriter(z)
	w.WriteHeader(&tar.Header{Name: "package/index.js", Size: int64(len(text)), Mode: 0o644})
	w.Write([]byte(text))
	w.Close()
	z.Close()
	return out.Bytes()
}

// TestPluginWithPackages has a registry that lies about one package.
func TestPluginWithPackages(t *testing.T) {
	good, other := packedPackage(`module.exports = "from npm"`), packedPackage(`module.exports = "something else"`)
	var fetched atomic.Int32
	var down atomic.Bool
	arrived, goOn := make(chan struct{}), make(chan struct{})
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched.Add(1)
		if down.Load() {
			http.Error(w, "", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/slow/-/slow-1.0.0.tgz" {
			arrived <- struct{}{}
			<-goOn
			w.Write(good)
			return
		}
		w.Write(map[string][]byte{"/good/-/good-1.0.0.tgz": good, "/bad/-/bad-1.0.0.tgz": other}[r.URL.Path])
	}))
	defer registry.Close()
	s := newServerWith(t, "ada", map[string]string{"HYPERSPANNER_NPM_REGISTRY": registry.URL})
	app := s.signIn("ada", "Mac")
	list := app.followPlugins()
	g := app.addMachine("box").join().git().clone()
	uses := func(name string) map[string]string {
		sum := sha512.Sum512(good)
		lock, _ := json.Marshal(map[string]any{"lockfileVersion": 3, "packages": map[string]any{"node_modules/" + name: map[string]string{
			"version": "1.0.0", "resolved": "https://registry.npmjs.org/" + name + "/-/" + name + "-1.0.0.tgz", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}}})
		files := pluginFiles("packed", "")
		files["plugins/packed/index.ts"] = fmt.Sprintf("import text from %q; export default text", name)
		files["plugins/packed/package-lock.json"] = string(lock)
		return files
	}
	commit := g.commit(uses("good"))
	g.run("push", "origin", "HEAD:change")
	equal(t, app.says("change", commit).StatusCode, http.StatusOK)
	eventually(t, time.Second, "the plugin has the package", func() bool { return app.runs(list, map[string]string{"packed": "from npm"}) })
	g.commit(uses("bad"))
	g.refuses("the package bad from package-lock.json:", "push", "origin", "HEAD:change")
	equal(t, len(g.onServer()), 1)

	// The registry does not answer, which is not the plugin's fault.
	g.run("reset", "--hard", "HEAD^")
	slow := g.commit(uses("slow"))
	down.Store(true)
	g.refuses("The plugin “packed” is not built:\nthe server could not fetch a package from npm:", "push", "origin", "HEAD:change")
	down.Store(false)
	equal(t, strings.Contains(s.log.String(), "could not fetch a package"), true)

	// While a push waits for the registry, the person can remove the plugin. Two branches with the same plugin need one build.
	before := fetched.Load()
	pushed := make(chan error, 1)
	go func() {
		_, err := g.try("push", "origin", "HEAD:refs/heads/change", "HEAD:refs/heads/same")
		pushed <- err
	}()
	<-arrived
	equal(t, app.call("DELETE", "/api/plugins/packed").StatusCode, http.StatusNoContent)
	goOn <- struct{}{}
	check(t, <-pushed)
	equal(t, fetched.Load(), before+1)
	eventually(t, time.Second, "the plugin is gone", func() bool { return len(list()) == 0 })
	equal(t, app.says("change", slow).refusedWith(), "behind_main")
	equal(t, len(g.onServer()), 3)

	// The person can do so while they publish a folder too, and the plugin does not come back.
	main := g.onServer()["main"]
	box := app.addMachine("another box").join().connect()
	app.link(box.id, "/linked")
	files := map[string]string{"node_modules/slow/package.json": `{"main": "index.js"}`, "node_modules/slow/index.js": `module.exports = "here"`}
	for name, text := range uses("slow") {
		files[strings.TrimPrefix(name, "plugins/packed/")] = text
	}
	equal(t, box.sendsSource("linked", "/linked", files).StatusCode, http.StatusNoContent)
	published := make(chan reply, 1)
	changes := app.changes("linked", "")
	go func() { published <- app.publishes("linked", changes) }()
	<-arrived
	equal(t, app.call("DELETE", "/api/plugins/linked").StatusCode, http.StatusNoContent)
	goOn <- struct{}{}
	equal(t, (<-published).refusedWith(), "no_source")
	equal(t, g.onServer()["main"], main)
	eventually(t, time.Second, "the linked plugin is gone", func() bool { return len(list()) == 0 })
}

func TestRefusedPushes(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join()
	g := box.git().clone()
	g.commit(pluginFiles("clock", "one"))
	g.run("branch", "good")
	g.run("push", "origin", "good")
	g.run("tag", "v1")
	g.refuses("only branches", "push", "origin", "v1")
	g.refuses("so push a branch", "push", "origin", "HEAD:main/more")
	g.refuses("there is a branch good", "push", "origin", "HEAD:good/more")
	g.refuses("at most 100 characters", "push", "origin", "HEAD:"+strings.Repeat("x", 101))
	g.refuses("all branches of a push or none", "push", "origin", "HEAD:next", "HEAD:main")
	equal(t, len(g.onServer()), 1)

	// A push that git sends in pieces, after it has asked whether the key works.
	large := make([]byte, 20<<20)
	cryptorand.Read(large)
	g.commit(map[string]string{"projects/large": string(large)})
	g.run("push", "origin", "HEAD:large")
	// With these files, the repo would have more than 64 MiB.
	g.run("switch", "--create", "too-large")
	for i := range 3 {
		cryptorand.Read(large)
		g.commit(map[string]string{fmt.Sprint("projects/more", i): string(large)})
	}
	g.refuses("more than 64 MiB", "push", "origin", "too-large")
	// They fit once the other branch is gone, since the server keeps only what a branch has.
	g.run("switch", "good")
	g.commit(map[string]string{"projects/another": string(large)})
	g.run("push", "origin", "--delete", "large")
	for range 3 {
		cryptorand.Read(large)
		g.run("reset", "--hard", "HEAD^")
		g.commit(map[string]string{"projects/another": string(large)})
		g.run("push", "--force", "origin", "good")
	}
	g.checkRepo()

	// A clone without the whole history cannot push what the server lacks.
	shallow := box.git()
	if out, err := shallow.in(shallow.home, "clone", "--quiet", "--depth", "1", "--branch", "good", "file://"+g.dir, shallow.dir); err != nil {
		t.Fatal(out)
	}
	g.run("push", "origin", "--delete", "good")
	shallow.run("config", "--add", "credential.helper", "")
	shallow.run("config", "--add", "credential.helper", shallow.helper)
	shallow.refuses("the clone is a shallow one", "push", s.url+"/repo.git", "HEAD:refs/heads/shallow")

	// Git prints why a key does not work.
	stranger := box.git()
	check(t, os.WriteFile(filepath.Join(stranger.home, "server.json"), fmt.Appendf(nil, `{"address":%q,"key":"wrong"}`, s.url), 0o600))
	stranger.runner = &testRunner{s: s, key: "a key that nothing prints"}
	if out, err := stranger.cloneTo(stranger.dir); err == nil || !strings.Contains(out, "does not know this key") {
		t.Errorf("git clone: %v\n%s", err, out)
	}
}

// TestPushesAtTheSameTime has one machine delete commits that the git of another one has just seen on the server, and so does not send.
func TestPushesAtTheSameTime(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	a, b := app.addMachine("a").join().git().clone(), app.addMachine("b").join().git()
	a.commit(map[string]string{"large": strings.Repeat("A line of text\n", 1000)})
	a.run("push", "origin", "HEAD:old")
	b.clone()
	b.run("switch", "old")
	// Git runs this hook after it has asked for the branches, and before it sends the commits.
	hook := "#!/bin/sh\nrm \"$0\"\nexec git -C '" + a.dir + "' push --quiet origin --delete old\n"
	check(t, os.MkdirAll(filepath.Join(b.dir, ".git/hooks"), 0o700))
	for what, files := range map[string]map[string]string{
		"another commit": {"new": "text"},
		"a difference":   {"large": strings.Repeat("A line of text\n", 1001)},
	} {
		b.commit(files)
		check(t, os.WriteFile(filepath.Join(b.dir, ".git/hooks/pre-push"), []byte(hook), 0o700))
		b.refuses("Push again", "push", "origin", "HEAD:new")
		equal(t, len(b.onServer()), 0)
		b.run("push", "origin", "HEAD:new")
		b.checkRepo()
		t.Log(what)
		b.run("push", "origin", "HEAD:old")
		b.run("push", "origin", "--delete", "new")
	}
}

// TestRepoInAnyOrder compares every branch and every plugin with a model, after pushes, fetches and yeses in random orders, some at the same time.
func TestRepoInAnyOrder(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	list := app.followPlugins()
	gits := []*testGit{app.addMachine("a").join().git().clone(), app.addMachine("b").join().git().clone()}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))

	branches := map[string]string{} // also main
	plugins := map[string]string{}  // their texts on main
	texts := map[string]map[string]string{"": {}}
	// Both clones know the commits that either makes, so that the model can ask about them.
	contains := func(commit, older string) bool {
		if older == "" {
			return true
		}
		for _, g := range gits {
			if _, err := g.try("merge-base", "--is-ancestor", older, commit); err == nil {
				return true
			}
		}
		return false
	}
	// commit makes a new commit on top of a branch that the server has, or a first one.
	commit := func(g *testGit, step int) string {
		base := ""
		if names := slices.Sorted(maps.Keys(branches)); len(names) > 0 {
			base = branches[names[r.IntN(len(names))]]
			g.run("fetch", "--prune", "origin")
			g.run("switch", "--detach", "--quiet", base)
		} else {
			g.run("switch", "--orphan", fmt.Sprint("first", step))
		}
		now := maps.Clone(texts[base])
		id := fmt.Sprintf("plugin%d", r.IntN(3))
		if now[id] != "" && r.IntN(3) == 0 {
			delete(now, id)
			g.run("rm", "-r", "--quiet", "plugins/"+id)
		} else {
			now[id] = fmt.Sprintf("text %d of %s", step, id)
			g.write(pluginFiles(id, now[id]))
		}
		made := g.commit(nil)
		texts[made] = now
		return made
	}
	accept := func(branch, commit string) (change func(), code string) {
		at, ok := branches[branch]
		switch {
		case !ok || branch == "main":
			return func() {}, "no_branch"
		case at != commit:
			return func() {}, "other_commit"
		case branches["main"] != "" && contains(branches["main"], commit):
			return func() {}, "no_change"
		case !contains(commit, branches["main"]):
			return func() {}, "behind_main"
		}
		return func() {
			delete(branches, branch)
			branches["main"], plugins = commit, texts[commit]
		}, ""
	}
	names := []string{"one", "two", "three/four", "main"}
	accepted, wentBack := 0, 0
	for step := range 100 {
		g := gits[r.IntN(2)]
		branch := names[r.IntN(len(names))]
		switch action := r.IntN(13); {
		case action > 9:
			// The person takes a plugin back to what it was in a commit, which can be one that main lacks.
			id := fmt.Sprintf("plugin%d", r.IntN(3))
			old := slices.Sorted(maps.Keys(texts))
			to, main := old[r.IntN(len(old))], branches["main"]
			if main != "" && r.IntN(4) > 0 {
				// Few random commits are on main and have another state of the plugin, so look for such a pair.
				g.run("fetch", "origin")
				var pairs [][2]string
				for _, commit := range strings.Fields(g.run("rev-list", main)) {
					for _, id := range slices.Sorted(maps.Keys(plugins)) {
						if text := texts[commit][id]; text != "" && text != plugins[id] {
							pairs = append(pairs, [2]string{id, commit})
						}
					}
				}
				if len(pairs) > 0 {
					pair := pairs[r.IntN(len(pairs))]
					id, to = pair[0], pair[1]
				}
			}
			if r.IntN(8) == 0 {
				main = to
			}
			code := app.backTo(id, main, to).refusedWith()
			now := texts[to][id]
			switch {
			case plugins[id] == "":
				equal(t, code, "no_plugin")
			case main != branches["main"]:
				equal(t, code, "plugin_changed")
			case to == "" || !contains(main, to) || now == "":
				equal(t, code, "no_state")
			case now == plugins[id]:
				equal(t, code, "no_change")
			default:
				equal(t, code, "")
				wentBack++
				for _, g := range gits {
					g.run("fetch", "origin")
				}
				made := g.run("rev-parse", "origin/main")
				equal(t, g.run("rev-parse", "origin/main^"), main)
				equal(t, g.run("rev-parse", made+":plugins/"+id), g.run("rev-parse", to+":plugins/"+id))
				plugins = maps.Clone(plugins)
				plugins[id] = now
				branches["main"], texts[made] = made, plugins
			}
		case action < 3:
			made, before := commit(g, step), branches[branch]
			_, err := g.try("push", "origin", made+":refs/heads/"+branch)
			if want := branch != "main" && contains(made, before); (err == nil) != want {
				t.Fatalf("step %d: a push to %s: %v", step, branch, err)
			} else if want {
				branches[branch] = made
			}
		case action == 3:
			made := commit(g, step)
			_, err := g.try("push", "--force", "origin", made+":refs/heads/"+branch)
			equal(t, err == nil, branch != "main")
			if err == nil {
				branches[branch] = made
			}
		case action == 4:
			if branches[branch] != "" && r.IntN(2) == 0 {
				_, err := g.try("push", "origin", "--delete", branch)
				equal(t, err == nil, branch != "main")
				if err == nil {
					delete(branches, branch)
				}
			}
		case action == 5:
			id := fmt.Sprintf("plugin%d", r.IntN(3))
			res := app.call("DELETE", "/api/plugins/"+id)
			if plugins[id] == "" {
				equal(t, res.refusedWith(), "no_plugin")
				break
			}
			equal(t, res.StatusCode, http.StatusNoContent)
			for _, g := range gits {
				g.run("fetch", "origin")
			}
			made := g.run("rev-parse", "origin/main")
			equal(t, g.run("rev-parse", "origin/main^"), branches["main"])
			plugins = maps.Clone(plugins)
			delete(plugins, id)
			branches["main"], texts[made] = made, plugins
		case action == 6:
			// Both machines push, and the person says yes to a third branch, at the same time.
			a, b := commit(gits[0], step), commit(gits[1], step)
			change, code := accept("one", branches["one"])
			results := make(chan error, 2)
			push := func(g *testGit, commit, branch string) {
				out, err := g.try("push", "--force", "origin", commit+":refs/heads/"+branch)
				if err != nil && strings.Contains(out, "Push again") { // the other push has removed what this one builds on
					out, err = g.try("push", "--force", "origin", commit+":refs/heads/"+branch)
				}
				if err != nil {
					err = fmt.Errorf("git push: %w\n%s", err, out)
				}
				results <- err
			}
			go push(gits[0], a, "two")
			go push(gits[1], b, "three/four")
			if at := branches["one"]; at != "" {
				equal(t, app.says("one", at).refusedWith(), code)
				change()
				if code == "" {
					accepted++
				}
			}
			check(t, <-results)
			check(t, <-results)
			branches["two"], branches["three/four"] = a, b
		default:
			at := branches[branch]
			if old := slices.Sorted(maps.Keys(texts)); at == "" || r.IntN(4) == 0 {
				at = old[r.IntN(len(old))]
			}
			if at == "" {
				break
			}
			change, code := accept(branch, at)
			equal(t, app.says(branch, at).refusedWith(), code)
			change()
			if code == "" {
				accepted++
			}
		}
		if got := g.onServer(); !maps.Equal(got, branches) {
			t.Fatalf("step %d: the server has %v, want %v", step, got, branches)
		}
		eventually(t, 2*time.Second, fmt.Sprintf("the plugins are right after step %d", step), func() bool { return app.runs(list, plugins) })
		if step%8 == 7 {
			g.checkRepo()
		}
	}
	t.Logf("main moved to %d branches, and %d plugins went back", accepted, wentBack)
	if accepted == 0 {
		t.Error("main never moved")
	}
}
