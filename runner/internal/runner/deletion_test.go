package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// loss asks what would be lost with the machine, and which sessions are to be archived.
func (a *app) loss(stop bool) (lost losses, sessions []string) {
	a.s.t.Helper()
	data, problem := a.request(map[string]any{"op": "find_loss", "stop": stop})
	if problem != "" {
		a.s.t.Fatal(problem)
	}
	var got struct {
		Sessions []string
		Lost     losses
	}
	b, _ := json.Marshal(data)
	if err := json.Unmarshal(b, &got); err != nil {
		a.s.t.Fatal(err)
	}
	return got.Lost, got.Sessions
}

// short is what the tests compare: each session and place with what would be lost there.
func (l losses) short() string {
	var lines []string
	work := func(name string, w lostWork) {
		commits := []string{}
		for _, c := range w.Commits {
			_, subject, _ := strings.Cut(c, " ")
			commits = append(commits, subject)
		}
		lines = append(lines, fmt.Sprintf("%s %s %q %q %v", name, filepath.Base(w.Path), w.Changes, commits, w.Problem != ""))
	}
	for _, s := range l.Sessions {
		if s.Transcript || s.Problem != "" {
			lines = append(lines, fmt.Sprintf("%s transcript %v problem %v", s.ID, s.Transcript, s.Problem != ""))
		}
		for _, w := range s.Work {
			work(s.ID, w)
		}
	}
	for _, r := range l.Repos {
		work(strings.Join(r.Sessions, "+"), r.lostWork)
	}
	return strings.Join(lines, "\n")
}

func (a *app) loses(want ...string) {
	a.s.t.Helper()
	lost, _ := a.loss(false)
	if got := lost.short(); got != strings.Join(want, "\n") {
		a.s.t.Errorf("would be lost:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// repoElsewhere makes a repo whose remote is not in the home folder.
func (s *service) repoElsewhere(path string) string {
	s.t.Helper()
	checkout := s.repo(path)
	remote := filepath.Join(s.t.TempDir(), "remote.git")
	if err := os.Rename(filepath.Join(s.home, "remotes", path+".git"), remote); err != nil {
		s.t.Fatal(err)
	}
	s.git(checkout, "remote", "set-url", "origin", remote)
	return checkout
}

func TestFindLoss(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	projects := filepath.Join(s.home, "projects")
	x, y, alone := s.repoElsewhere("projects/x"), s.repoElsewhere("projects/y"), s.repoElsewhere("elsewhere/deep/alone")
	a := s.connect()
	a.must("start", "empty", s.home) // pi has not written a file yet
	a.loses()

	// Without a script, a transcript is only here, also once the session is archived.
	s.chat(a, "early", s.home)
	a.loses("early transcript true problem false")
	a.archive("early", false)
	a.loses("early transcript true problem false")
	s.scriptNamed(s.home, "archive", "true")
	a.restore("early")
	a.loses()
	a.archive("early", false)
	a.loses() // the script has got it, and left the file

	wx := a.worktree("empty", x, "b", "")
	a.must("start", "main", y)
	a.loses()
	s.commit(wx, "file", "in the worktree")
	write(t, filepath.Join(wx, "new"), "")
	s.git(x, "branch", "kept")
	s.git(x, "checkout", "--quiet", "kept")
	s.commit(x, "file", "on a branch")
	s.git(x, "checkout", "--quiet", "trunk")
	s.git(x, "worktree", "add", "--quiet", "--detach", filepath.Join(s.home, "other"))
	s.commit(filepath.Join(s.home, "other"), "file", "elsewhere")
	write(t, filepath.Join(y, "file"), "changed")
	write(t, filepath.Join(alone, "file"), "stashed")
	s.git(alone, "stash", "--quiet")
	a.loses(
		`empty x ["?? new"] ["in the worktree"] false`,
		` alone [] ["WIP on trunk: `+s.git(alone, "log", "-1", "--format=%h %s")+`" "index on trunk: `+s.git(alone, "log", "-1", "--format=%h %s")+`"] false`,
		`empty other [] ["elsewhere"] false`,
		`empty x [] ["on a branch"] false`,
		`main y [" M file"] [] false`,
	)
	if got := a.list()["empty"]; !got.Running {
		t.Error("looking has ended a session")
	}

	// A remote that does not answer, a script that cannot run, and a repo that Git cannot read.
	s.git(alone, "stash", "drop", "--quiet")
	s.git(y, "checkout", "--quiet", "file")
	s.git(y, "remote", "set-url", "origin", filepath.Join(s.home, "nowhere"))
	s.scriptNamed(y, "archive", "true")
	if err := os.Chmod(filepath.Join(y, ".hyperspanner/archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(alone, ".git/config"), "[")
	lost, _ := a.loss(false)
	if got := lost.short(); !strings.Contains(got, "main transcript false problem true") || !strings.Contains(got, `main y ["?? .hyperspanner/archive"] [] true`) || !strings.Contains(got, " alone [] [] true") {
		t.Errorf("would be lost:\n%s", got)
	}

	// What an answer leaves out still counts.
	many := filepath.Join(projects, "many")
	s.repoElsewhere("projects/many")
	for i := range maxLost + 3 {
		write(t, filepath.Join(many, fmt.Sprintf("new%02d", i)), "")
	}
	rest := func() string {
		lost, _ := a.loss(false)
		at := slices.IndexFunc(lost.Repos, func(r lostRepo) bool { return r.Path == many })
		if got := lost.Repos[at].Changes; len(got) != maxLost+1 {
			t.Errorf("the changes are %q", got)
		}
		return lost.Repos[at].Rest
	}
	before := rest()
	if err := os.Rename(filepath.Join(many, "new22"), filepath.Join(many, "new99")); err != nil {
		t.Fatal(err)
	}
	if after := rest(); before == "" || before == after {
		t.Errorf("the rest was %q and is %q", before, after)
	}
}

// Repos of other forms, whose work nothing else has either.
func TestFindLossInOtherRepos(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "one", s.home)

	// Each stash counts, and not only the newest.
	x := s.repoElsewhere("x")
	for _, text := range []string{"older", "newer"} {
		write(t, filepath.Join(x, "file"), text)
		s.git(x, "stash", "push", "--quiet", "--message", text)
	}
	// A repo without a commit has files, or nothing at all.
	s.git(s.folder("empty"), "init", "--quiet")
	s.git(s.folder("young"), "init", "--quiet")
	write(t, filepath.Join(s.home, "young", "file"), "")
	// Both a clone and its remote go with the machine.
	s.repo("local")
	// A repo without a main checkout, which only its worktree names.
	s.git(s.folder("bare"), "init", "--quiet", "--bare", "--initial-branch=trunk", ".bare")
	tree := filepath.Join(s.home, "bare", "tree")
	s.git(filepath.Join(s.home, "bare", ".bare"), "worktree", "add", "--quiet", "--orphan", "-b", "fix", tree)
	s.commit(tree, "file", "in a worktree")
	write(t, filepath.Join(tree, "new"), "")

	lost, _ := a.loss(false)
	got := lost.short()
	for _, want := range []string{
		`"On trunk: newer"`, `"On trunk: older"`,
		` young ["?? file"] [] false`,
		` local [] ["first"] false`,
		` local.git [] ["first"] false`,
		` tree ["?? new"] ["in a worktree"] false`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("without %s, would be lost:\n%s", want, got)
		}
	}
	if strings.Contains(got, " empty ") || len(lost.Repos) != 5 {
		t.Errorf("would be lost:\n%s", got)
	}

	// Nobody can say what is in a folder that the runner cannot read.
	closed := s.folder("closed")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(closed, 0o700)
	lost, _ = a.loss(false)
	if !slices.ContainsFunc(lost.Repos, func(r lostRepo) bool { return r.Path == closed && strings.Contains(r.Problem, "permission denied") }) {
		t.Errorf("would be lost:\n%s", lost.short())
	}
}

// While the server deletes the machine, only the server can do something here.
func TestHold(t *testing.T) {
	s := newService(t)
	x := s.repo("projects/x")
	s.scriptNamed(x, "setup", "sleep 60")
	server, other := s.connect(), s.connect()
	other.must("start", "one", s.home)
	other.must("start", "two", s.home)
	other.attach("one")
	other.prompt("one", "hello") // takes four seconds
	slow := other.sendWorktree("two", x, "b", "")
	s.eventually("the script runs", func() bool { return exists(s.scriptOutput("two", "setup")) })

	server.must("hold", "")
	for _, op := range []string{"start", "open", "close", "restore", "archive", "remove"} {
		if err := other.ask(op, "three", s.home); err != errDeleting.Error() {
			t.Errorf("%s: %q", op, err)
		}
	}
	server.loss(false)
	if !server.list()["one"].Running {
		t.Error("the first look has ended the agent")
	}
	_, sessions := server.loss(true)
	if fmt.Sprint(sessions) != "[one two]" {
		t.Errorf("the sessions are %v", sessions)
	}
	if _, err := other.answer(slow); err == "" {
		t.Error("the worktree was made")
	}
	for id, e := range server.listNow() {
		if e.Running || !e.Open {
			t.Errorf("%s runs: %v, and is open: %v", id, e.Running, e.Open)
		}
	}

	// Another connection of the server's takes over, and the end of the last one gives the machine back.
	second := s.connect()
	second.must("hold", "")
	server.conn.CloseWrite()
	s.eventually("the first connection ends", func() bool {
		_, err := server.conn.Write([]byte("\n"))
		return err != nil
	})
	if err := other.ask("open", "one"); err != errDeleting.Error() {
		t.Errorf("open: %q", err)
	}
	second.archive("two", false)
	second.conn.CloseWrite()
	s.eventually("the sessions go on", func() bool { return other.ask("open", "one") == "" })
}
