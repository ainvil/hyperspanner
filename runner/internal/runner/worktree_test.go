package runner

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/programtest"
)

// git runs git as the test's person, who has no settings.
func (s *service) git(folder string, args ...string) string {
	s.t.Helper()
	out, err := s.command(folder, nil, "git", args...)
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (s *service) command(folder string, env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = folder
	cmd.Env = append(os.Environ(), "HOME="+s.home, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// repo makes a repo with one commit, whose remote is beside the home folder's projects.
func (s *service) repo(path string) string {
	s.t.Helper()
	remote := s.folder("remotes/" + path + ".git")
	s.git(remote, "init", "--quiet", "--bare", "--initial-branch=trunk")
	checkout := s.folder(path)
	s.git(checkout, "init", "--quiet", "--initial-branch=trunk")
	s.git(checkout, "remote", "add", "origin", remote)
	s.commit(checkout, "file", "first")
	s.git(checkout, "push", "--quiet", "origin", "trunk")
	return checkout
}

func (s *service) commit(checkout, file, text string) {
	s.t.Helper()
	write(s.t, filepath.Join(checkout, file), text)
	s.git(checkout, "add", file)
	s.git(checkout, "commit", "--quiet", "-m", text)
}

// script writes the script setup into the folder's .hyperspanner.
func (s *service) script(folder, text string) {
	s.t.Helper()
	s.scriptNamed(folder, "setup", text)
}

func (s *service) scriptNamed(folder, name, text string) {
	s.t.Helper()
	path := filepath.Join(folder, ".hyperspanner", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.t.Fatal(err)
	}
	write(s.t, path, "#!/bin/sh\nset -eu\n"+text+"\n")
	if err := os.Chmod(path, 0o700); err != nil {
		s.t.Fatal(err)
	}
}

func (s *service) sessionFile(id string) session {
	s.t.Helper()
	var f session
	if err := json.Unmarshal([]byte(read(s.t, s.sessionPath(id))), &f); err != nil {
		s.t.Fatal(err)
	}
	return f
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (a *app) sendWorktree(session, repo, branch, base string) (id string) {
	a.s.t.Helper()
	return a.sendRequest(map[string]any{"op": "create_worktree", "session": session, "repo": repo, "branch": branch, "base": base})
}

// worktree asks for a worktree and returns its path.
func (a *app) worktree(session, repo, branch, base string) string {
	a.s.t.Helper()
	data, err := a.answer(a.sendWorktree(session, repo, branch, base))
	if err != "" {
		a.s.t.Fatalf("create_worktree %s %s: %s", session, branch, err)
	}
	return data.(map[string]any)["path"].(string)
}

func (a *app) noWorktree(session, repo, branch, base, want string) {
	a.s.t.Helper()
	if _, err := a.answer(a.sendWorktree(session, repo, branch, base)); !strings.Contains(err, want) {
		a.s.t.Errorf("create_worktree %s %s: the error is %q, and not %q", session, branch, err, want)
	}
}

func TestWorktrees(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	a := s.connect()
	a.must("start", "one", s.home)
	a.must("start", "two", s.home)

	// Another machine has pushed since the last fetch.
	other := filepath.Join(s.home, "other")
	s.git(s.home, "clone", "--quiet", filepath.Join(s.home, "remotes/projects/x.git"), other)
	s.commit(other, "file", "second")
	s.git(other, "push", "--quiet", "origin", "trunk")
	s.git(other, "checkout", "--quiet", "-b", "pushed")
	s.commit(other, "file", "pushed")
	s.git(other, "push", "--quiet", "origin", "pushed")

	// At the same time, since both fetch.
	first, second := a.sendWorktree("one", repo, "b1", ""), a.sendWorktree("two", repo, "b2", "")
	for _, id := range []string{first, second} {
		if _, err := a.answer(id); err != "" {
			t.Fatal(err)
		}
	}
	one, two := a.worktree("one", repo, "b1", ""), a.worktree("two", filepath.Join(repo, ".git", ".."), "b2", "")
	if want := filepath.Join(s.home, "projects/.sessions/one/worktrees/x"); one != want {
		t.Errorf("the worktree is %s, and not %s", one, want)
	}
	if !exists(filepath.Join(s.home, "projects/.sessions/one/scratch")) {
		t.Error("there is no folder scratch")
	}
	if n := strings.Count(s.git(repo, "worktree", "list"), "\n"); n != 2 {
		t.Errorf("there are %d worktrees beside the main checkout", n)
	}
	if text := read(t, filepath.Join(one, "file")); text != "second" {
		t.Errorf("a new branch starts at %q, and not at the remote's newest commit", text)
	}
	if out, err := s.command(one, nil, "git", "rev-parse", "b1@{upstream}"); err == nil {
		t.Errorf("a new branch tracks %s", out)
	}
	s.commit(one, "file", "one")
	write(t, filepath.Join(one, "new"), "one")
	if read(t, filepath.Join(two, "file")) != "second" || read(t, filepath.Join(repo, "file")) != "first" {
		t.Error("a change shows in another checkout")
	}
	if exists(filepath.Join(two, "new")) || exists(filepath.Join(repo, "new")) {
		t.Error("a new file shows in another checkout")
	}

	// More branches and repos in one session.
	pushed := a.worktree("one", two, "pushed", "")
	if pushed != one+"-2" || read(t, filepath.Join(pushed, "file")) != "pushed" {
		t.Errorf("the remote's branch is in %s, with %q", pushed, read(t, filepath.Join(pushed, "file")))
	}
	if up := s.git(pushed, "rev-parse", "--abbrev-ref", "pushed@{upstream}"); up != "origin/pushed" {
		t.Errorf("the remote's branch tracks %s", up)
	}
	based := a.worktree("two", repo, "b3", "trunk")
	if text := read(t, filepath.Join(based, "file")); text != "first" {
		t.Errorf("with a base, a new branch starts at %q", text)
	}
	elsewhere := s.repo("work/x")
	if path := a.worktree("one", elsewhere, "b1", ""); path != one+"-3" {
		t.Errorf("the worktree of another repo with the same name is %s", path)
	}
	local := s.folder("projects/local")
	s.git(local, "init", "--quiet")
	s.commit(local, "file", "local")
	if text := read(t, filepath.Join(a.worktree("one", local, "b1", ""), "file")); text != "local" {
		t.Errorf("without a remote, a new branch starts at %q", text)
	}

	a.noWorktree("two", repo, "b1", "", "b1")
	a.noWorktree("two", repo, "trunk", "", "trunk")
	a.noWorktree("two", repo, "--force", "", "not a valid name")
	a.noWorktree("two", repo, "a..b", "", "not a valid name")
	a.noWorktree("two", repo, "b4", "nowhere", "no commit or branch")
	a.noWorktree("two", s.home, "b4", "", "not a git repository")
	a.noWorktree("three", repo, "b4", "", "not in the list")
	if n := len(s.sessionFile("two").Worktrees); n != 2 {
		t.Errorf("after the failed ones, the session has %d worktrees", n)
	}

	// Somebody deleted it.
	s.git(repo, "worktree", "remove", "--force", two)
	if path := a.worktree("two", repo, "b2", ""); path != two || !exists(filepath.Join(two, "file")) {
		t.Errorf("the deleted worktree is now %s", path)
	}

	// The worktrees can hold work.
	a.must("close", "one")
	a.noWorktree("one", repo, "b5", "", "closed")
	a.must("remove", "one")
	if read(t, filepath.Join(one, "new")) != "one" {
		t.Error("remove deleted a worktree")
	}
}

func TestListedWorktrees(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	a := s.connect()
	a.must("start", "one", s.home)
	lists := func(what string, want ...listedWorktree) {
		t.Helper()
		s.eventually(what, func() bool {
			e, ok := a.list()["one"]
			return ok && e.Worktrees != nil && slices.Equal(e.Worktrees, want)
		})
	}
	lists("a new session has none")
	first, second := a.worktree("one", repo, "b1", ""), a.worktree("one", repo, "feature/b2", "")
	lists("both are there", listedWorktree{repo, first, "b1"}, listedWorktree{repo, second, "feature/b2"})
	s.git(first, "switch", "--quiet", "-c", "b3")
	s.git(second, "switch", "--quiet", "--detach")
	lists("one is on another branch, and one on none", listedWorktree{repo, first, "b3"}, listedWorktree{repo, second, ""})
	s.git(repo, "worktree", "remove", second)
	lists("somebody deleted one", listedWorktree{repo, first, "b3"})
	a.must("close", "one")
	lists("the session is closed", listedWorktree{repo, first, "b3"})
	// What Git writes there with the format reftable.
	write(t, filepath.Join(repo, ".git/worktrees/x/HEAD"), "ref: refs/heads/.invalid\n")
	lists("the branch is not known", listedWorktree{repo, first, "b1"})
}

func TestWorktreeFolders(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	a := s.connect()
	a.must("start", "one", s.home)
	a.must("start", "two", s.home)

	// The first repo's folder can hold no worktrees, and the next one's can.
	locked := s.repo("locked/y")
	if err := os.Chmod(filepath.Dir(locked), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(locked), 0o700) })
	a.noWorktree("one", locked, "b1", "", "permission denied")
	blocked := s.repo("blocked/z")
	write(t, filepath.Join(s.home, "blocked/.sessions"), "")
	a.noWorktree("one", blocked, "b1", "", "not a directory")
	first := a.worktree("one", repo, "b1", "")
	if want := filepath.Join(s.home, "projects/.sessions/one/worktrees/x"); first != want {
		t.Errorf("the worktree is %s, and not %s", first, want)
	}

	// Somebody deleted it, and another branch must not get its folder.
	s.git(repo, "worktree", "remove", first)
	second := a.worktree("one", repo, "b2", "")
	write(t, filepath.Join(second, "work"), "")
	if again := a.worktree("one", repo, "b1", ""); again != first || second == first || !exists(filepath.Join(second, "work")) {
		t.Errorf("the worktrees are %s and %s", again, second)
	}
}

func TestSetup(t *testing.T) {
	s := newService(t)
	repo, second := s.repo("projects/x"), s.repo("projects/y")
	a := s.connect()
	a.must("start", "one", s.home)

	// The project's script counts, since the nearer folder has none.
	s.folder("projects/x/.hyperspanner")
	s.script(s.home, "exit 1")
	projects := filepath.Join(s.home, "projects")
	s.script(projects, `
echo run >>"$HYPERSPANNER_SESSION_DIR/runs"
pwd >where
cp .env config/deep/key "$HYPERSPANNER_SESSION_DIR/scratch"
env | grep ^HYPERSPANNER_ | sort >"$HYPERSPANNER_SESSION_DIR/variables"
echo "$FAKE_PI_SCENARIO" >"$HYPERSPANNER_SESSION_DIR/login"
printf 'A=1 = "x"\n\nB=%s' "$HYPERSPANNER_BRANCH" >"$HYPERSPANNER_ENV_FILE"`)
	s.commit(repo, ".gitignore", ".env\nconfig/\nnode_modules/\nlink\n")
	s.commit(repo, ".worktreeinclude", ".env\nconfig/**\n!config/not\nlink\nuntracked\nfile\n")
	write(t, filepath.Join(repo, ".env"), "secret")
	s.folder("projects/x/config/deep")
	write(t, filepath.Join(repo, "config/deep/key"), "key")
	write(t, filepath.Join(repo, "config/not"), "")
	write(t, filepath.Join(repo, "untracked"), "")
	s.folder("projects/x/node_modules")
	write(t, filepath.Join(repo, "node_modules/m"), "")
	if err := os.Symlink("nowhere", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}

	// The branch's own script does not run.
	s.git(repo, "checkout", "--quiet", "-b", "b1")
	s.script(repo, "exit 2")
	s.git(repo, "add", "--force", ".hyperspanner")
	s.git(repo, "commit", "--quiet", "-m", "script")
	s.git(repo, "checkout", "--quiet", "trunk")
	s.folder("projects/x/.hyperspanner")

	path := a.worktree("one", repo, "b1", "")
	dir := filepath.Join(projects, ".sessions/one")
	if where := strings.TrimSpace(read(t, filepath.Join(path, "where"))); where != path {
		t.Errorf("the script ran in %s", where)
	}
	want := fmt.Sprintf("HYPERSPANNER_BRANCH=b1\nHYPERSPANNER_CHECKOUT=%s\nHYPERSPANNER_ENV_FILE=%s\nHYPERSPANNER_SESSION_DIR=%s\nHYPERSPANNER_SESSION_ID=one\nHYPERSPANNER_WORKTREE=%s\n",
		repo, filepath.Join(s.StateDir, "setup", "one.env"), dir, path)
	if got := read(t, filepath.Join(dir, "variables")); got != want {
		t.Errorf("the script got\n%s\nand not\n%s", got, want)
	}
	if strings.TrimSpace(read(t, filepath.Join(dir, "login"))) == "" {
		t.Error("the script did not get the environment of the login shell")
	}
	if read(t, filepath.Join(dir, "scratch/.env")) != "secret" || read(t, filepath.Join(dir, "scratch/key")) != "key" {
		t.Error("the script did not find the ignored files")
	}
	if link, err := os.Readlink(filepath.Join(path, "link")); link != "nowhere" {
		t.Errorf("the link leads to %q: %v", link, err)
	}
	for _, file := range []string{"config/not", "untracked", "node_modules"} {
		if exists(filepath.Join(path, file)) {
			t.Errorf("%s is in the worktree", file)
		}
	}
	variables := func(want map[string]string) {
		t.Helper()
		if got := s.sessionFile("one").Variables; !maps.Equal(got, want) {
			t.Errorf("the session's variables are %q, and not %q", got, want)
		}
	}
	runs := func(want int) {
		t.Helper()
		if n := strings.Count(read(t, filepath.Join(dir, "runs")), "run"); n != want {
			t.Errorf("the script ran %d times, and not %d", n, want)
		}
	}
	variables(map[string]string{"A": `1 = "x"`, "B": "b1"})
	a.worktree("one", repo, "b1", "")
	runs(1)

	// It fails for a second repo, in several ways, and then works.
	start := `echo run >>"$HYPERSPANNER_SESSION_DIR/runs"; touch "$HYPERSPANNER_WORKTREE/kept"; `
	s.script(projects, start+`echo C=3 >"$HYPERSPANNER_ENV_FILE"; echo "no compiler" >&2; exit 3`)
	a.noWorktree("one", second, "b1", "", "no compiler")
	for line, want := range map[string]string{
		"1A=x":              "no valid name",
		"just text":         "not NAME=value",
		"HYPERSPANNER_X=x":  "sets itself",
		"PI_CHAT_ID=x":      "sets itself",
		`C=\377`:            "not text in UTF-8",
		"export LANGUAGE=x": "no valid name",
	} {
		s.script(projects, start+`printf 'C=3\n`+line+`\n' >"$HYPERSPANNER_ENV_FILE"`)
		a.noWorktree("one", second, "b1", "", want)
	}
	variables(map[string]string{"A": `1 = "x"`, "B": "b1"})
	s.script(projects, start+`printf 'B=2\nC=3\n' >"$HYPERSPANNER_ENV_FILE"`)
	if path := a.worktree("one", second, "b1", ""); path != filepath.Join(dir, "worktrees/y") || !exists(filepath.Join(path, "kept")) {
		t.Errorf("the worktree that was set up again is %s", path)
	}
	runs(9)
	variables(map[string]string{"A": `1 = "x"`, "B": "2", "C": "3"})
	if exists(filepath.Join(s.StateDir, "setup", "one.env")) {
		t.Error("the file with the variables is still there")
	}

	if err := os.Chmod(filepath.Join(projects, ".hyperspanner/setup"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.noWorktree("one", second, "b2", "", "chmod +x")
	a.must("remove", "one")
	s.noFilesOf("one")
}

func TestSetupIsCutOff(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	s.script(repo, `
echo run >>"$HYPERSPANNER_SESSION_DIR/runs"
if [ -e "$HYPERSPANNER_CHECKOUT/quick" ]; then exit; fi
sleep 1000 &
sleep 1000`)
	a := s.connect()
	a.must("start", "one", s.home)
	runs := filepath.Join(s.home, "projects/.sessions/one/runs")
	running := func() bool {
		return exec.Command("systemctl", "--user", "--quiet", "is-active", s.scope(scriptScope("one"))).Run() == nil
	}
	started := func(n int) {
		t.Helper()
		s.eventually("the script runs", func() bool {
			b, _ := os.ReadFile(runs)
			return strings.Count(string(b), "run") == n
		})
	}

	id := a.sendWorktree("one", repo, "b1", "")
	started(1)
	a.must("open", "one") // other operations do not wait for the script
	a.must("close", "one")
	if _, err := a.answer(id); !strings.Contains(err, "closed or removed") {
		t.Errorf("after the close, the answer is %q", err)
	}
	if running() {
		t.Error("the script goes on after the close")
	}

	// The runner ends, and the script goes on in its scope until the repeat.
	a.must("open", "one")
	a.sendWorktree("one", repo, "b1", "")
	started(2)
	s.stop()
	if !running() {
		t.Error("the script ended with the runner")
	}
	s.start()
	a = s.connect()
	write(t, filepath.Join(repo, "quick"), "")
	path := a.worktree("one", repo, "b1", "")
	started(3)
	if running() {
		t.Error("the first script still runs")
	}

	// The runner ended while Git made the worktree.
	s.stop()
	file := s.sessionFile("one")
	file.Worktrees[0].Made, file.Worktrees[0].SetUp = false, false
	b, _ := json.Marshal(file)
	write(t, s.sessionPath("one"), string(b))
	write(t, filepath.Join(path, "half"), "")
	s.start()
	a = s.connect()
	if again := a.worktree("one", repo, "b1", ""); again != path || exists(filepath.Join(path, "half")) || !exists(filepath.Join(path, "file")) {
		t.Errorf("the worktree that was half made is now %s", again)
	}

	// The runner ends, and the session is removed before a repeat.
	if err := os.Remove(filepath.Join(repo, "quick")); err != nil {
		t.Fatal(err)
	}
	a.sendWorktree("one", repo, "b2", "")
	started(5)
	s.stop()
	s.start()
	a = s.connect()
	a.must("remove", "one")
	if running() {
		t.Error("the script goes on after the remove")
	}
}

func TestSetupTakesTooLong(t *testing.T) {
	r := &Runner{Config: Config{StateDir: t.TempDir()}, scriptTimeout: time.Second}
	programtest.BindUnits(r.scope("*"), r.slice())
	t.Cleanup(func() { exec.Command("systemctl", "--user", "stop", r.slice()).Run() })
	folder := t.TempDir()
	script := filepath.Join(folder, "setup")
	write(t, script, "#!/bin/sh\necho the end of the output\nsleep 1000 &\nsleep 1000\n")
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	err := r.runScript(t.Context(), "one", script, folder, os.Environ())
	if err == nil || !strings.Contains(err.Error(), "longer than 1s") || !strings.Contains(err.Error(), "the end of the output") {
		t.Errorf("the error is %v", err)
	}
	if exec.Command("systemctl", "--user", "--quiet", "is-active", r.scope(scriptScope("one"))).Run() == nil {
		t.Error("the script goes on")
	}
}

// TestExamples runs each example in runner/docs/examples for two sessions.
// One of them then installs a package, which the other one does not see.
func TestExamples(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "one", s.home)
	a.must("start", "two", s.home)

	example := func(language string, ready ...string) (repo string) {
		if out, err := exec.Command(ready[0], ready[1:]...).CombinedOutput(); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s: %v\n%s", language, err, out)
			}
			t.Logf("skipped %s, which this machine lacks: %v", language, err)
			return ""
		}
		repo = s.repo("projects/" + language)
		b := read(t, filepath.Join("../../docs/examples", language, "setup"))
		s.script(repo, "")
		write(t, filepath.Join(repo, ".hyperspanner/setup"), b) // keeps the mode
		return repo
	}
	// in runs a command in the worktree, with the variables of the session.
	in := func(session, worktree, command string) (string, error) {
		env := []string{"R_LIBS_USER=" + filepath.Join(s.home, "R")} // as in .profile
		for name, value := range s.sessionFile(session).Variables {
			env = append(env, name+"="+value)
		}
		return s.command(worktree, env, "sh", "-c", command)
	}
	check := func(language, one, two, install, use string) {
		t.Helper()
		if out, err := in("one", one, install); err != nil {
			t.Fatalf("%s: could not install the package: %v\n%s", language, err, out)
		}
		if out, err := in("one", one, use); err != nil {
			t.Errorf("%s: the session does not see its package: %v\n%s", language, err, out)
		}
		if out, err := in("two", two, use); err == nil {
			t.Errorf("%s: another session sees the package\n%s", language, out)
		}
	}
	both := func(repo string) (one, two string) {
		t.Helper()
		return a.worktree("one", repo, "b1", ""), a.worktree("two", repo, "b2", "")
	}

	if repo := example("node", "npm", "--version"); repo != "" {
		for _, name := range []string{"shared", "own"} {
			s.folder("projects/node/" + name)
			s.commit(repo, name+"/package.json", `{"name":"`+name+`","version":"1.0.0"}`)
		}
		s.commit(repo, ".gitignore", "node_modules/\n")
		s.commit(repo, "package.json", `{"name":"x","version":"1.0.0","dependencies":{"shared":"file:./shared"}}`)
		if out, err := s.command(repo, nil, "npm", "install", "--package-lock-only", "--offline"); err != nil {
			t.Fatalf("npm: %v\n%s", err, out)
		}
		s.git(repo, "add", "package-lock.json")
		s.git(repo, "commit", "--quiet", "-m", "lock")
		s.git(repo, "push", "--quiet", "origin", "trunk")
		one, two := both(repo)
		use := func(name string) string { return `node -e 'require("` + name + `/package.json")'` }
		if out, err := in("two", two, use("shared")); err != nil {
			t.Errorf("node: the project's package is not there: %v\n%s", err, out)
		}
		check("node", one, two, "npm install --offline ./own", use("own"))
	}

	if repo := example("python", "python3", "-c", "import ensurepip, venv"); repo != "" {
		// A package that pip can install without the internet.
		for _, name := range []string{"shared", "own"} {
			wheel := `import sys, zipfile
name = sys.argv[1]
info = f"{name}-1.0.dist-info/"
with zipfile.ZipFile(f"{name}-1.0-py3-none-any.whl", "w") as z:
    z.writestr(f"{name}.py", "")
    z.writestr(info + "METADATA", f"Metadata-Version: 2.1\nName: {name}\nVersion: 1.0\n")
    z.writestr(info + "WHEEL", "Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n")
    z.writestr(info + "RECORD", "")
`
			if out, err := s.command(repo, nil, "python3", "-c", wheel, name); err != nil {
				t.Fatalf("python: %v\n%s", err, out)
			}
		}
		s.git(repo, "add", ".")
		s.commit(repo, "requirements.txt", "./shared-1.0-py3-none-any.whl\n")
		s.git(repo, "push", "--quiet", "origin", "trunk")
		one, two := both(repo)
		if out, err := in("two", two, "python -c 'import shared'"); err != nil {
			t.Errorf("python: the project's package is not there: %v\n%s", err, out)
		}
		check("python", one, two, "pip install ./own-1.0-py3-none-any.whl", "python -c 'import own'")
	}

	if repo := example("r", "Rscript", "--version"); repo != "" {
		own := s.folder("R") // the person's library
		profile := filepath.Join(s.home, ".profile")
		write(t, profile, read(t, profile)+"export R_LIBS_USER=\"$HOME/R\"\n")
		for _, name := range []string{"shared", "own"} {
			s.folder("projects/r/" + name)
			s.commit(repo, name+"/NAMESPACE", "# exports nothing\n")
			s.commit(repo, name+"/DESCRIPTION", "Package: "+name+"\nVersion: 1.0\nTitle: T\nDescription: D.\nLicense: MIT\nAuthor: A\nMaintainer: A <a@example.com>\n")
		}
		s.git(repo, "push", "--quiet", "origin", "trunk")
		if out, err := s.command(repo, nil, "R", "CMD", "INSTALL", "--library="+own, "shared"); err != nil {
			t.Fatalf("R: %v\n%s", err, out)
		}
		one, two := both(repo)
		if out, err := in("two", two, "Rscript -e 'library(shared)'"); err != nil {
			t.Errorf("r: the person's package is not there: %v\n%s", err, out)
		}
		check("r", one, two, "R CMD INSTALL own", "Rscript -e 'library(own)'")
		// A new version of the person's package stays in the session too.
		check("r", one, two, "sed -i 's/1.0/2.0/' shared/DESCRIPTION && R CMD INSTALL shared", `Rscript -e 'stopifnot(packageVersion("shared") == "2.0")'`)
		if text := read(t, filepath.Join(own, "shared/DESCRIPTION")); !strings.Contains(text, "Version: 1.0") {
			t.Errorf("r: the person's library has changed:\n%s", text)
		}
		a.worktree("one", repo, "b3", "") // the script runs again
		if out, err := in("one", one, "Rscript -e 'library(own)'"); err != nil {
			t.Errorf("r: a second run lost the session's package: %v\n%s", err, out)
		}
	}
}

func TestGuard(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "one", s.home)
	set := func(session string, on any) string {
		_, err := a.request(map[string]any{"op": "set_guard", "session": session, "on": on})
		return err
	}
	if !a.list()["one"].Guard {
		t.Error("the guard of a new session is off")
	}
	for _, on := range []bool{false, false, true, false} {
		if err := set("one", on); err != "" {
			t.Fatal(err)
		}
		if a.list()["one"].Guard != on || s.sessionFile("one").GuardOff == on {
			t.Errorf("after %v, the list says %v", on, a.list()["one"].Guard)
		}
	}
	a.must("close", "one")
	s.stop()
	s.start()
	a = s.connect()
	s.eventually("a new runner keeps it", func() bool { e, ok := a.list()["one"]; return ok && !e.Guard })
	if err := set("one", nil); !strings.Contains(err, "`on`") {
		t.Errorf("without `on`, the error is %q", err)
	}
	if err := set("two", true); err == "" {
		t.Error("it works for a session that is not there")
	}
}
