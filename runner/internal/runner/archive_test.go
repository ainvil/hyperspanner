package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// archive archives a session and returns the warnings.
func (a *app) archive(session string, lose bool) []any {
	a.s.t.Helper()
	data, err := a.request(map[string]any{"op": "archive", "session": session, "lose": lose})
	if err != "" {
		a.s.t.Fatalf("archive %s: %s", session, err)
	}
	return data.(map[string]any)["warnings"].([]any)
}

// notArchived expects an error with each of these texts.
func (a *app) notArchived(session string, want ...string) {
	a.s.t.Helper()
	err := a.ask("archive", session)
	for _, want := range want {
		if err == "" || !strings.Contains(err, want) {
			a.s.t.Errorf("archive %s: the error is %q, and not %q", session, err, want)
		}
	}
}

func (a *app) restore(session string) []any {
	a.s.t.Helper()
	data, err := a.request(map[string]any{"op": "restore", "session": session})
	if err != "" {
		a.s.t.Fatalf("restore %s: %s", session, err)
	}
	return data.(map[string]any)["warnings"].([]any)
}

func (a *app) archivedSessions() (list []archivedEntry) {
	a.s.t.Helper()
	data, err := a.request(map[string]any{"op": "archived_sessions"})
	if err != "" {
		a.s.t.Fatal(err)
	}
	b, _ := json.Marshal(data.(map[string]any)["sessions"])
	if err := json.Unmarshal(b, &list); err != nil {
		a.s.t.Fatal(err)
	}
	return list
}

// chat starts a session whose pi has answered a message, and gives it an attachment. It returns pi's own file.
func (s *service) chat(a *app, session, folder string) string {
	s.t.Helper()
	a.must("start", session, folder)
	a.attach(session)
	a.prompt(session, "hello")
	a.idleWith(session, "hello", words)
	write(s.t, filepath.Join(s.folder("state/attachments/"+session), "picture.png"), "picture")
	write(s.t, filepath.Join(s.folder("state/messages"), session+".jsonl"), "{\"id\":\"m\",\"open\":true}\n{\"id\":\"m\",\"end\":\"done\"}\n")
	var file string
	s.eventually("pi has a file", func() bool {
		h, _ := s.readHost(session)
		if h.SessionFile != nil {
			file = *h.SessionFile
		}
		return file != "" && exists(file)
	})
	return file
}

// hasChat checks that an open session has all that chat gave it.
func (s *service) hasChat(a *app, session string) {
	s.t.Helper()
	a.attach(session)
	a.idleWith(session, "hello", words)
	if got := read(s.t, filepath.Join(s.StateDir, "attachments", session, "picture.png")); got != "picture" {
		s.t.Errorf("the attachment is %q", got)
	}
}

func (s *service) quickAnswers() {
	scenario, _ := json.Marshal(map[string]any{"default": []any{map[string]any{"assistant": map[string]any{"text": words}}}})
	write(s.t, filepath.Join(s.home, "scenario.json"), string(scenario))
}

func (s *service) push(worktree, file, text string) {
	s.t.Helper()
	s.commit(worktree, file, text)
	s.git(worktree, "push", "--quiet", "origin", "HEAD")
}

func TestArchive(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	x, y := s.repo("projects/x"), s.repo("projects/y")
	store := s.folder("store")
	projects := filepath.Join(s.home, "projects")
	s.script(projects, `
echo "$HYPERSPANNER_WORKTREE" >>"$HYPERSPANNER_SESSION_DIR/setup"
echo "LIB=$HYPERSPANNER_SESSION_DIR" >"$HYPERSPANNER_ENV_FILE"`)
	s.scriptNamed(projects, "teardown", fmt.Sprintf(`pwd >>%s/teardown; test -e "$HYPERSPANNER_WORKTREE/file"`, store))
	// As with a store elsewhere, the script deletes what it has taken.
	s.scriptNamed(projects, "archive", fmt.Sprintf(`
test -e "$HYPERSPANNER_SESSION_DIR/worktrees/x/file"
cp "$HYPERSPANNER_SESSION_DIR/scratch/notes" %[1]s
test "$PWD" = "$HYPERSPANNER_ARCHIVE_DIR"
cp -r . %[1]s/"$HYPERSPANNER_SESSION_ID"
rm -r ./*`, store))
	s.scriptNamed(projects, "restore", fmt.Sprintf(`cp -r %s/"$HYPERSPANNER_SESSION_ID"/. "$HYPERSPANNER_ARCHIVE_DIR"`, store))

	a := s.connect()
	file := s.chat(a, "one", s.home)
	transcript := read(t, file)
	wx, wy := a.worktree("one", x, "b1", ""), a.worktree("one", y, "b1", "")
	s.git(x, "branch", "mine")
	s.git(x, "push", "--quiet", "origin", "mine")
	mine := a.worktree("one", x, "mine", "") // a branch that the person has made
	s.push(wx, "file", "pushed")
	tip := s.git(wx, "rev-parse", "HEAD")
	write(t, filepath.Join(s.home, "projects/.sessions/one/scratch/notes"), "notes")

	a.archive("one", false)
	a.archive("one", false) // a repeat
	if _, listed := a.list()["one"]; listed {
		t.Error("the archived session is in the list")
	}
	for _, path := range []string{file, filepath.Join(projects, ".sessions/one"), filepath.Join(s.StateDir, "attachments/one"), filepath.Join(s.StateDir, "messages/one.jsonl")} {
		if exists(path) {
			t.Errorf("%s is still there", path)
		}
	}
	if n := strings.Count(s.git(x, "worktree", "list"), "\n"); n != 0 {
		t.Errorf("the repo still has %d worktrees", n)
	}
	if got := strings.Fields(read(t, filepath.Join(store, "teardown"))); !slices.Equal(got, []string{wx, wy, mine}) {
		t.Errorf("teardown ran in %q", got)
	}
	if got := s.git(x, "branch", "--format=%(refname:short)"); got != "mine\ntrunk" {
		t.Errorf("the repo has the branches %q", got)
	}
	if read(t, filepath.Join(store, "one/transcript.jsonl")) != transcript || read(t, filepath.Join(store, "one/attachments/picture.png")) != "picture" || !exists(filepath.Join(store, "one/messages.jsonl")) || read(t, filepath.Join(store, "notes")) != "notes" {
		t.Error("the script archive did not get all files")
	}
	var described struct {
		ID, Title, Folder, Machine string
		Created, Archived          time.Time
		Worktrees                  []struct{ Checkout, Remote, Branch, Commit string }
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(store, "one/session.json"))), &described); err != nil {
		t.Fatal(err)
	}
	if d := described; d.ID != "one" || d.Title != "hello" || d.Folder != s.home || d.Machine == "" || d.Created.IsZero() || d.Archived.Before(d.Created) || len(d.Worktrees) != 3 {
		t.Errorf("the description is %+v", d)
	} else if w := d.Worktrees[0]; w.Checkout != x || w.Remote != filepath.Join(s.home, "remotes/projects/x.git") || w.Branch != "b1" || w.Commit != tip {
		t.Errorf("the description has the worktree %+v", w)
	}

	for _, op := range []string{"open", "remove"} {
		if err := a.ask(op, "one"); !strings.Contains(err, "archived") {
			t.Errorf("%s of an archived session: %q", op, err)
		}
	}
	a.must("start", "one", s.home) // a late repeat
	s.stop()
	s.start()
	a = s.connect()
	if list := a.archivedSessions(); len(list) != 1 || list[0].ID != "one" || *list[0].Title != "hello" || list[0].Folder != s.home || len(list[0].Worktrees) != 3 || list[0].Worktrees[0].Commit != tip {
		t.Errorf("the archived sessions are %+v", list)
	}

	// Somebody has deleted a branch on the remote, and gone on on another one.
	s.git(y, "push", "--quiet", "origin", "trunk:b1")
	other := filepath.Join(s.home, "other")
	s.git(s.home, "clone", "--quiet", filepath.Join(s.home, "remotes/projects/y.git"), other)
	s.git(other, "checkout", "--quiet", "b1")
	s.push(other, "file", "later")
	s.git(filepath.Join(s.home, "remotes/projects/x.git"), "branch", "--quiet", "-m", "b1", "renamed")
	if warnings := a.restore("one"); len(warnings) != 0 {
		t.Errorf("the warnings are %q", warnings)
	}
	a.restore("one") // a repeat
	if e := a.list()["one"]; e.Open || e.Title == nil || *e.Title != "hello" {
		t.Errorf("the restored session is %+v", e)
	}
	if read(t, file) != transcript {
		t.Error("the transcript has changed")
	}
	for path, want := range map[string]string{wx: "pushed b1", wy: "later b1", mine: "first mine"} {
		if got := read(t, filepath.Join(path, "file")) + " " + s.git(path, "branch", "--show-current"); got != want {
			t.Errorf("%s is at %q, and not at %q", path, got, want)
		}
	}
	if got := strings.Fields(read(t, filepath.Join(projects, ".sessions/one/setup"))); !slices.Equal(got, []string{wx, wy, mine}) {
		t.Errorf("after the restore, setup ran for %q", got)
	}
	if f := s.sessionFile("one"); f.Archive != nil || f.Variables["LIB"] == "" || exists(s.archiveFolder("one")) {
		t.Errorf("after the restore, the session is %+v", f)
	}
	a.must("open", "one")
	s.hasChat(a, "one")
	a.must("remove", "one")
	s.noFilesOf("one")
}

func TestArchiveWithoutScripts(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	a := s.connect()
	file := s.chat(a, "one", s.home)
	a.must("start", "two", s.home) // pi has not written a file yet
	a.archive("one", false)
	a.archive("two", false)
	folder := s.archiveFolder("one")
	for _, name := range []string{"session.json", "transcript.jsonl", "messages.jsonl", "attachments/picture.png"} {
		if !exists(filepath.Join(folder, name)) {
			t.Errorf("the archive has no %s", name)
		}
	}
	if exists(file) {
		t.Error("pi still has its file")
	}
	if list := a.archivedSessions(); len(list) != 2 || list[0].ID != "two" {
		t.Errorf("the archived sessions are %+v", list)
	}

	// Without its files, the session stays archived.
	hidden := filepath.Join(s.home, "hidden")
	if err := os.Rename(folder, hidden); err != nil {
		t.Fatal(err)
	}
	if err := a.ask("restore", "one"); !strings.Contains(err, "transcript.jsonl") {
		t.Errorf("without the files, the error is %q", err)
	}
	os.RemoveAll(folder)
	if err := os.Rename(hidden, folder); err != nil {
		t.Fatal(err)
	}
	// Another file is in the way.
	write(t, file, "other")
	if err := a.ask("restore", "one"); !strings.Contains(err, "another file") || read(t, file) != "other" {
		t.Errorf("with another file at the place, the error is %q", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for _, session := range []string{"one", "two"} {
		a.restore(session)
		a.must("open", session)
	}
	s.hasChat(a, "one")

	// A session without a worktree has its script at or above its folder.
	inner := s.folder("projects/inner")
	s.scriptNamed(filepath.Join(s.home, "projects"), "archive", `echo "no network" >&2; exit 1`)
	a.must("start", "three", inner)
	a.notArchived("three", "no network")
	if e := a.list()["three"]; e.Open {
		t.Error("the host still runs after archiving has failed")
	}
	a.must("open", "three")
	a.must("remove", "three")
	s.noFilesOf("three")
}

func TestArchiveKeepsWork(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	s.scriptNamed(s.home, "archive", "touch ran")
	a := s.connect()
	a.must("start", "one", s.home)
	path := a.worktree("one", repo, "b1", "")

	refused := func(want ...string) {
		t.Helper()
		a.notArchived("one", want...)
		if e := a.list()["one"]; !e.Open || !e.Running || exists(s.archiveFolder("one")) {
			t.Errorf("after the refusal, the session is %+v", e)
		}
	}
	write(t, filepath.Join(path, "new"), "")
	write(t, filepath.Join(path, "file"), "changed")
	refused("?? new", " M file", path)
	_, text := a.request(map[string]any{"op": "archive", "session": "one"})
	a.mu.Lock()
	lost := fmt.Sprint(a.own[len(a.own)-1]["data"])
	a.mu.Unlock()
	if !strings.Contains(lost, "?? new") || text == "" {
		t.Errorf("the answer names %s", lost)
	}
	s.commit(path, "new", "my work")
	s.git(path, "commit", "--quiet", "-a", "-m", "my fix")
	refused("my work", "my fix")

	// Another program's push of another branch, which the repo has not fetched, is enough.
	s.git(path, "push", "--quiet", filepath.Join(s.home, "remotes/projects/x.git"), "HEAD:elsewhere")
	// The remote had the branch, and somebody has deleted it there.
	s.git(path, "push", "--quiet", "origin", "b1")
	s.git(filepath.Join(s.home, "remotes/projects/x.git"), "branch", "--quiet", "-D", "b1", "elsewhere")
	refused("my fix")

	// On no branch.
	s.git(path, "push", "--quiet", "origin", "b1")
	s.git(path, "checkout", "--quiet", "--detach")
	s.commit(path, "file", "loose")
	refused("loose")

	// Another session works in the worktree.
	s.git(path, "checkout", "--quiet", "b1")
	a.must("start", "two", path)
	refused("(two) works in " + path)
	a.must("close", "two")

	if _, err := a.request(map[string]any{"op": "archive", "session": "one", "by": ref{Session: "two"}, "lose": true}); !strings.Contains(err, "only the person") {
		t.Errorf("an agent may lose work: %q", err)
	}

	// The remote does not answer. It is last known to have the branch.
	remote := filepath.Join(s.home, "remotes")
	if err := os.Rename(remote, remote+"-away"); err != nil {
		t.Fatal(err)
	}
	s.commit(path, "file", "offline")
	refused("offline", "could not ask the remote")
	s.git(path, "reset", "--quiet", "--hard", "HEAD~")
	if warnings := a.archive("one", false); len(warnings) != 1 || !strings.Contains(warnings[0].(string), "could not ask the remote") {
		t.Errorf("without the remote, the warnings are %q", warnings)
	}
	if s.git(repo, "branch", "--list", "b1") == "" {
		t.Error("the branch is gone, although no remote could say that it has it")
	}
	if warnings := a.restore("one"); len(warnings) != 0 || s.git(path, "branch", "--show-current") != "b1" {
		t.Errorf("without the remote, the worktree is not back: %q", warnings)
	}

	// The person lets it go. The commit on the branch stays, and the other work is lost.
	if err := os.Rename(remote+"-away", remote); err != nil {
		t.Fatal(err)
	}
	s.commit(path, "file", "kept")
	write(t, filepath.Join(path, "file"), "not kept")
	a.archive("one", true)
	a.restore("one")
	if got := read(t, filepath.Join(path, "file")); got != "kept" {
		t.Errorf("after the restore, the file has %q", got)
	}

	// The branch is gone everywhere, and so is the commit.
	a.archive("one", true)
	s.git(repo, "branch", "-D", "b1")
	s.git(repo, "reflog", "expire", "--expire=now", "--all")
	s.git(repo, "gc", "--quiet", "--prune=now")
	if warnings := a.restore("one"); len(warnings) != 1 || !strings.Contains(warnings[0].(string), "neither the repo nor a remote") || exists(path) {
		t.Errorf("without the commit, the warnings are %q", warnings)
	}
	a.must("open", "one")
}

func TestRestoreWithoutNetwork(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	a := s.connect()
	a.must("start", "one", s.home)
	path := a.worktree("one", repo, "b1", "")
	s.push(path, "file", "pushed")
	a.archive("one", false)
	// Only the remote has the commit, and it does not answer.
	s.git(repo, "update-ref", "-d", "refs/remotes/origin/b1")
	s.git(repo, "reflog", "expire", "--expire=now", "--all")
	s.git(repo, "gc", "--quiet", "--prune=now")
	remote := filepath.Join(s.home, "remotes")
	if err := os.Rename(remote, remote+"-away"); err != nil {
		t.Fatal(err)
	}
	if warnings := a.restore("one"); len(warnings) != 2 || !strings.Contains(warnings[0].(string), "fetch failed") {
		t.Errorf("without the remote, the warnings are %q", warnings)
	}
	a.must("open", "one")
	a.archive("one", false) // the commit is still written down after that
	a.restore("one")
	a.must("open", "one")
	if err := os.Rename(remote+"-away", remote); err != nil {
		t.Fatal(err)
	}
	if warnings := a.restore("one"); len(warnings) != 0 || read(t, filepath.Join(path, "file")) != "pushed" || !a.list()["one"].Running {
		t.Errorf("with the remote again, the warnings are %q", warnings)
	}
	if s.sessionFile("one").Archive != nil {
		t.Error("the restore is not complete")
	}
}

// Between two tries to archive a session, the person goes on with its transcript and in its worktree.
func TestArchiveAfterAChange(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	repo := s.repo("projects/x")
	s.scriptNamed(s.home, "teardown", `if [ -e "$HOME/fail" ]; then exit 1; fi`)
	a := s.connect()
	file := s.chat(a, "one", s.home)
	path := a.worktree("one", repo, "b1", "")
	write(t, filepath.Join(s.home, "fail"), "")
	a.notArchived("one", "teardown failed")
	longer := read(t, file) + "\n"
	write(t, file, longer)
	write(t, filepath.Join(path, "new"), "")
	a.notArchived("one", "?? new")
	if err := errors.Join(os.Remove(filepath.Join(path, "new")), os.Remove(filepath.Join(s.home, "fail"))); err != nil {
		t.Fatal(err)
	}
	a.archive("one", false)
	if read(t, filepath.Join(s.archiveFolder("one"), "transcript.jsonl")) != longer {
		t.Error("the archive has the old transcript")
	}
	// A copy that is cut off does not replace anything.
	write(t, filepath.Join(s.archiveFolder("one"), "transcript.jsonl"), "half")
	if err := a.ask("restore", "one"); !strings.Contains(err, "not as they were archived") {
		t.Errorf("with half a transcript, the error is %q", err)
	}
}

func TestArchiveOfSubmodules(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	s.repo("projects/inner")
	s.git(repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", filepath.Join(s.home, "remotes/projects/inner.git"), "sub")
	s.git(repo, "commit", "--quiet", "-m", "sub")
	s.git(repo, "push", "--quiet", "origin", "trunk")
	a := s.connect()
	a.must("start", "one", s.home)
	path := a.worktree("one", repo, "b1", "")
	s.git(path, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
	sub := filepath.Join(path, "sub")
	s.git(sub, "checkout", "--quiet", "-b", "work")
	s.commit(sub, "file", "inside")
	s.git(sub, "checkout", "--quiet", "--detach", "HEAD~")
	a.notArchived("one", "sub: ", "inside")
	s.git(sub, "push", "--quiet", "origin", "work")
	write(t, filepath.Join(sub, "file"), "stashed")
	s.git(sub, "stash", "--quiet")
	a.notArchived("one", "sub: ", "WIP")
	s.git(sub, "stash", "drop", "--quiet")
	a.archive("one", false)
}

func TestRemoveArchived(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	a := s.connect()
	file := s.chat(a, "one", s.home)
	s.chat(a, "two", s.home)
	first := time.Now()
	remove := func(more map[string]any) string {
		q := map[string]any{"op": "remove", "session": "one"}
		maps.Copy(q, more)
		_, err := a.request(q)
		return err
	}
	refused := func(what, want string, more map[string]any) {
		t.Helper()
		if err := remove(more); !strings.Contains(err, want) {
			t.Errorf("%s: the error is %q, and not %q", what, err, want)
		}
	}
	refused("a session in the list", "not archived", map[string]any{"archived": first})
	if !a.list()["one"].Open {
		t.Error("the refusal has closed the session")
	}
	a.archive("one", false)
	first = a.archivedSessions()[0].Archived
	a.restore("one")

	// The runner could not delete the transcript at its old place.
	if err := os.Chmod(filepath.Dir(file), 0o500); err != nil {
		t.Fatal(err)
	}
	a.archive("one", false)
	now := map[string]any{"archived": a.archivedSessions()[0].Archived}
	refused("the transcript at its old place", "old place", now)
	if err := os.Chmod(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	refused("an agent", "only the person", map[string]any{"by": ref{Session: "two"}, "archived": now["archived"]})
	refused("no time", "is archived", nil)
	refused("the time of an earlier archive", "archived again", map[string]any{"archived": first})
	if list := a.archivedSessions(); len(list) != 1 || *list[0].Title != "hello" || !exists(filepath.Join(s.archiveFolder("one"), "transcript.jsonl")) {
		t.Errorf("after the refusals, the archived sessions are %+v", list)
	}

	// A restore was cut off after it had put the transcript back.
	s.stop()
	s.start()
	a = s.connect()
	if exists(file) {
		t.Fatal("the next runner has not deleted the transcript at its old place")
	}
	write(t, file, read(t, filepath.Join(s.archiveFolder("one"), "transcript.jsonl")))
	for range 2 { // the second one is a repeat
		if err := remove(now); err != "" {
			t.Fatal(err)
		}
		s.noFilesOf("one")
		if list := a.archivedSessions(); len(list) != 0 || exists(file) {
			t.Errorf("the archived sessions are %+v, and the transcript is there: %v", list, exists(file))
		}
	}
	s.hasChat(a, "two")

	// Another file is at the transcript's place.
	file = s.chat(a, "three", s.home)
	a.archive("three", false)
	write(t, file, "other")
	if err := remove(map[string]any{"session": "three", "archived": a.archivedSessions()[0].Archived}); err != "" || read(t, file) != "other" {
		t.Errorf("with another file at the transcript's place: %q", err)
	}
}

func TestRemoveArchivedIsCutOff(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	a := s.connect()
	s.chat(a, "one", s.home)
	a.archive("one", false)
	// Deleting so many files takes longer than ending the runner.
	many := filepath.Join(s.archiveFolder("one"), "attachments")
	const count = 20_000
	for i := range count {
		if err := os.WriteFile(filepath.Join(many, fmt.Sprint(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(s.StateDir, "logs", "one.out") // it goes just before them
	write(t, marker, "")
	remove := map[string]any{"op": "remove", "session": "one", "archived": a.archivedSessions()[0].Archived}
	a.sendRequest(remove)
	s.eventually("the runner deletes files", func() bool { return !exists(marker) })
	s.kill("runner")
	left, _ := os.ReadDir(many)
	if len(left) == 0 {
		t.Fatal("the runner has deleted all files before it ended")
	}
	t.Logf("%d of %d files were left", len(left), count)
	s.start()
	a = s.connect()
	if list := a.archivedSessions(); len(list) != 1 || *list[0].Title != "hello" {
		t.Fatalf("the archived sessions are %+v", list)
	}
	if _, err := a.request(remove); err != "" {
		t.Fatal(err)
	}
	s.noFilesOf("one")
	if list := a.archivedSessions(); len(list) != 0 {
		t.Errorf("the archived sessions are %+v", list)
	}
}

// Each step of archiving and restoring fails, or the runner ends at it.
// The session then goes on, or the next try archives it.
func TestArchiveIsCutOff(t *testing.T) {
	for _, how := range []string{"fails", "ends"} {
		for _, step := range []string{"archive", "teardown", "remove", "files", "restore", "setup"} {
			for _, next := range []string{"open", "archive"} {
				t.Run(how+"/"+step+"/"+next, func(t *testing.T) { cutOff(t, how, step, next) })
			}
		}
	}
}

func cutOff(t *testing.T, how, step, next string) {
	s := newService(t)
	s.quickAnswers()
	repo := s.repo("projects/x")
	// Each script waits for the runner's end, or fails, if there is a file for that.
	for _, name := range []string{"setup", "teardown", "archive", "restore"} {
		s.scriptNamed(s.home, name, fmt.Sprintf(`
echo "$HYPERSPANNER_SESSION_ID" >>"%[1]s/ran-%[2]s"
if [ -e "%[1]s/fail-%[2]s" ]; then echo "%[2]s broke" >&2; exit 1; fi
if [ -e "%[1]s/wait-%[2]s" ]; then sleep 1000; fi`, s.home, name))
	}
	ran := func(name string) int {
		b, _ := os.ReadFile(filepath.Join(s.home, "ran-"+name))
		return strings.Count(string(b), "one")
	}
	a := s.connect()
	file := s.chat(a, "one", s.home)
	first := a.worktree("one", repo, "b1", "")
	second := a.worktree("one", repo, "b2", "")
	s.push(first, "file", "one")
	s.push(second, "file", "two")
	dir := s.sessionFile("one").Dir

	op := "archive"
	if step == "restore" || step == "setup" {
		a.archive("one", false)
		op = "restore"
	}
	switch {
	case step == "remove" || step == "files":
		// No script runs then. In a folder that nobody can write in, nothing can be deleted.
		locked := filepath.Dir(dir)
		if step == "files" {
			locked = filepath.Dir(file)
		}
		if err := os.Chmod(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		if step == "remove" {
			a.notArchived("one", "permission denied")
		} else if warnings := a.archive("one", false); len(warnings) != 1 || !strings.Contains(warnings[0].(string), "old place") {
			t.Errorf("the warnings are %q", warnings)
		}
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		if how == "ends" {
			s.kill("runner")
			s.start()
			a = s.connect()
		}
	case how == "fails":
		write(t, filepath.Join(s.home, "fail-"+step), "")
		data, err := a.request(map[string]any{"op": op, "session": "one"})
		if step == "setup" { // a worktree that is not set up does not keep the session from going on
			if got := fmt.Sprint(data); strings.Count(got, "setup broke") != 2 {
				t.Errorf("the answer is %s, %q", got, err)
			}
		} else if !strings.Contains(err, step+" broke") {
			t.Errorf("the error is %q", err)
		}
		os.Remove(filepath.Join(s.home, "fail-"+step))
	default:
		before := ran(step)
		write(t, filepath.Join(s.home, "wait-"+step), "")
		a.sendRequest(map[string]any{"op": op, "session": "one"})
		s.eventually("the script runs", func() bool { return ran(step) > before })
		s.kill("runner")
		os.Remove(filepath.Join(s.home, "wait-"+step))
		s.start()
		a = s.connect()
	}

	archived := len(a.archivedSessions()) == 1
	if want := step == "files" || step == "restore"; archived != want {
		t.Fatalf("whether the session is archived: %v", archived)
	}
	if _, listed := a.listNow()["one"]; listed == archived {
		t.Errorf("whether the session is in the list: %v", listed)
	}
	if next == "archive" {
		archives, teardowns := ran("archive"), ran("teardown")
		a.archive("one", false)
		if exists(dir) || exists(file) {
			t.Error("the second try has left something")
		}
		if step == "teardown" || step == "remove" {
			if ran("archive") != archives {
				t.Error("the script archive ran again, although it had succeeded")
			}
		}
		if step == "remove" && ran("teardown") != teardowns {
			t.Error("the script teardown ran again, although it had succeeded")
		}
		archived = true
	}
	if archived {
		if warnings := a.restore("one"); len(warnings) != 0 {
			t.Errorf("the warnings are %q", warnings)
		}
	}
	if data, err := a.request(map[string]any{"op": "open", "session": "one"}); err != "" || len(data.(map[string]any)["warnings"].([]any)) != 0 {
		t.Fatalf("open: %v, %q", data, err)
	}
	s.hasChat(a, "one")
	if read(t, filepath.Join(first, "file")) != "one" || read(t, filepath.Join(second, "file")) != "two" {
		t.Error("the worktrees are not back")
	}
	if how != "fails" || step != "setup" || next == "archive" {
		for _, w := range s.sessionFile("one").Worktrees {
			if !w.Made || !w.SetUp {
				t.Errorf("the worktree is %+v", w)
			}
		}
	}
	if s.sessionFile("one").Archive != nil || exists(s.archiveFolder("one")) {
		t.Error("the open session still has an archive")
	}
	if exec.Command("systemctl", "--user", "--quiet", "is-active", s.scope(scriptScope("one"))).Run() == nil {
		t.Error("a script still runs")
	}
}

// Sessions are archived, restored, opened and changed in any order, while scripts fail and the runner ends.
// What was pushed and said is there at the end.
func TestRandomArchives(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	repo := s.repo("projects/x")
	for _, name := range []string{"setup", "teardown", "archive", "restore"} {
		s.scriptNamed(s.home, name, fmt.Sprintf(`if [ -e "%s/fail-%s" ]; then exit 1; fi; sleep 0.1`, s.home, name))
	}
	a := s.connect()
	sessions := []string{"one", "two"}
	worktrees := map[string]map[string]string{} // by session, the last text that was pushed from each worktree
	for _, session := range sessions {
		s.chat(a, session, s.home)
		worktrees[session] = map[string]string{}
	}
	for step := range 40 {
		id := sessions[random.IntN(2)]
		op := []string{"worktree", "push", "archive", "archive", "restore", "open", "close", "fail", "kill"}[random.IntN(9)]
		t.Logf("%d: %s %s", step, op, id)
		switch op {
		case "worktree":
			branch := fmt.Sprintf("%s-%d", id, random.IntN(3))
			if data, err := a.answer(a.sendWorktree(id, repo, branch, "")); err == "" {
				path := data.(map[string]any)["path"].(string)
				if _, ok := worktrees[id][path]; !ok {
					worktrees[id][path] = "first"
				}
			}
		case "push":
			for _, path := range slices.Sorted(maps.Keys(worktrees[id])) {
				if exists(filepath.Join(path, "file")) && a.listNow()[id].Open {
					text := fmt.Sprintf("step %d", step)
					s.push(path, "file", text)
					worktrees[id][path] = text
					break
				}
			}
		case "archive", "restore", "open", "close":
			a.ask(op, id) // some are refused
		case "fail":
			path := filepath.Join(s.home, "fail-"+[]string{"setup", "teardown", "archive", "restore"}[random.IntN(4)])
			if os.Remove(path) != nil {
				write(t, path, "")
			}
		case "kill":
			a.sendRequest(map[string]any{"op": []string{"archive", "restore"}[random.IntN(2)], "session": id})
			time.Sleep(time.Duration(random.IntN(1500)) * time.Millisecond)
			s.kill("runner")
			s.start()
			a = s.connect()
		}
	}
	for _, name := range []string{"setup", "teardown", "archive", "restore"} {
		os.Remove(filepath.Join(s.home, "fail-"+name))
	}
	for _, id := range sessions {
		a.restore(id)
		a.must("open", id)
		s.hasChat(a, id)
		for path, text := range worktrees[id] {
			if got := read(t, filepath.Join(path, "file")); got != text {
				t.Errorf("%s has %q, and not %q", path, got, text)
			}
		}
	}
}

// TestS3Example runs the example in runner/docs/examples/s3 against an S3 server on this machine.
func TestS3Example(t *testing.T) {
	for _, needed := range [][]string{{"aws", "--version"}, {"docker", "version"}} {
		if out, err := exec.Command(needed[0], needed[1:]...).CombinedOutput(); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s: %v\n%s", needed[0], err, out)
			}
			t.Skipf("this machine lacks %s: %v", needed[0], err)
		}
	}
	s := newService(t)
	s.quickAnswers()
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).Output()
		if err != nil {
			t.Fatalf("docker %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	container := docker("run", "--detach", "--rm", "--publish", "127.0.0.1::7070", "--env", "ROOT_ACCESS_KEY=test", "--env", "ROOT_SECRET_KEY=testtest",
		"versity/versitygw:v1.12.0", "--port", ":7070", "posix", "/tmp")
	t.Cleanup(func() { exec.Command("docker", "rm", "--force", container).Run() })
	settings := map[string]string{"AWS_ENDPOINT_URL": "http://" + docker("port", container, "7070/tcp"), "AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "testtest",
		"AWS_DEFAULT_REGION": "us-east-1", "ARCHIVE_BUCKET": "sessions", "AWS_EC2_METADATA_DISABLED": "true"}
	var env []string
	profile := read(t, filepath.Join(s.home, ".profile"))
	for name, value := range settings {
		env = append(env, name+"="+value)
		profile += fmt.Sprintf("export %s='%s'\n", name, value)
	}
	write(t, filepath.Join(s.home, ".profile"), profile+"export PATH='"+os.Getenv("PATH")+"'\n")
	s.eventually("the S3 server has a bucket", func() bool {
		_, err := s.command(s.home, env, "aws", "s3", "mb", "s3://sessions")
		return err == nil
	})
	for _, name := range []string{"archive", "restore"} {
		s.scriptNamed(s.home, name, "")
		write(t, filepath.Join(s.home, ".hyperspanner", name), read(t, filepath.Join("../../docs/examples/s3", name))) // keeps the mode
	}

	a := s.connect()
	s.chat(a, "one", s.home)
	a.archive("one", false)
	if left, _ := os.ReadDir(s.archiveFolder("one")); len(left) != 0 {
		t.Errorf("the machine still has %v", left)
	}
	a.restore("one")
	a.must("open", "one")
	s.hasChat(a, "one")
}

func TestReportOnAnArchivedSession(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b")
	a.tell("a", "b", "to-b", "long")
	a.must("close", "a") // it gets the report only afterwards
	a.archive("b", false)
	a.must("open", "a")
	s.reported("a", "to-b", "was stopped. The session was archived.")

	// The sender hears once that a message with an open question has ended, also after the session is back.
	a.start("c")
	a.tell("a", "c", "to-c", "ask")
	s.reported("a", "to-c", "Delete it?")
	a.archive("c", false)
	s.reported("a", "to-c", "Delete it?", "was stopped")
	a.must("restore", "c")
	a.must("open", "c")
	a.attach("c")
	a.toHost("c", map[string]any{"t": "req", "id": "x", "op": "abort"}) // the question is back too
	a.tell("a", "c", "again", "work")
	s.reported("a", "again", "has finished")
	s.reported("a", "to-c", "Delete it?", "was stopped")
}

func TestArchiveTool(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	repo := s.repo("projects/x")
	a := s.connect()
	a.must("start", "me", repo)
	a.must("start", "persons", repo)
	me := s.agent("me", s.StateDir)
	id := me.start(args{"folder": s.home, "message": "hello", "report": false})
	path := a.worktree(id, repo, "b1", "")
	write(t, filepath.Join(path, "new"), "")

	me.refused("only the person", "archive_session", args{"session": "persons"})
	me.refused("your own", "archive_session", args{"session": "me"})
	me.refused("not in the list", "archive_session", args{"session": "none"})
	me.refused("?? new", "archive_session", args{"session": id})
	if err := os.Remove(filepath.Join(path, "new")); err != nil {
		t.Fatal(err)
	}
	if text := me.must("archive_session", args{"session": id}); text != "The session is archived." {
		t.Errorf("the answer is %q", text)
	}
	if list := a.archivedSessions(); len(list) != 1 || list[0].StartedBy == nil || list[0].StartedBy.Session != "me" {
		t.Errorf("the archived sessions are %+v", list)
	}
}
