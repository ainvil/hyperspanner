package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// deletion is the request that begins one, or that confirms what the one with this ID would lose.
func (a testApp) deletion(id, confirm string) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/machines/"+id+"/deletion", fmt.Sprintf(`{"confirm":%q}`, confirm))
}

// deletes asks for a machine's deletion, and returns what the server makes of that.
func (a testApp) deletes(id, confirm string) *Deletion {
	a.s.t.Helper()
	res := a.deletion(id, confirm)
	var got struct{ Machine Machine }
	json.Unmarshal([]byte(res.body), &got)
	if res.StatusCode != http.StatusOK || got.Machine.Deletion == nil {
		a.s.t.Fatalf("the deletion is answered with %d %s", res.StatusCode, res.body)
	}
	return got.Machine.Deletion
}

// asks waits until the server asks whether all of this may be lost.
func (a testApp) asks(id string) *Deletion {
	a.s.t.Helper()
	var d *Deletion
	eventually(a.s.t, 60*time.Second, "the server asks", func() bool {
		d = a.machine(id).Deletion
		return d != nil && d.Step == stepAsking
	})
	return d
}

func (a testApp) has(id string) bool {
	a.s.t.Helper()
	return slices.ContainsFunc(a.machines(), func(m Machine) bool { return m.ID == id })
}

// deleted waits until the machine is no more.
func (a testApp) deleted(f backendFiles, id string) {
	a.s.t.Helper()
	eventually(a.s.t, 60*time.Second, "the machine is deleted", func() bool { return !a.has(id) })
	equal(a.s.t, f.power(id), "")
}

type archivedOf struct {
	ID, Name string
	Removed  time.Time
	Sessions []archivedSession
}

type archivedSession struct {
	ID, Title, Folder string
	Created, Archived time.Time
	Worktrees         []struct{ Checkout, Remote, Branch, Commit string }
}

func (a testApp) archived() []archivedOf {
	a.s.t.Helper()
	var got struct{ Machines []archivedOf }
	res := a.call("GET", "/api/archived")
	equal(a.s.t, res.StatusCode, http.StatusOK)
	check(a.s.t, json.Unmarshal([]byte(res.body), &got))
	return got.Machines
}

// git runs on the box, as its agent does.
func (b *box) git(folder string, args ...string) string {
	b.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", folder, "-c", "user.name=Ada", "-c", "user.email=ada@example.com"}, args...)...)
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo makes a repo whose commit is at its remote, which is not on the box.
func (b *box) repo(name string) string {
	b.t.Helper()
	remote, repo := filepath.Join(b.t.TempDir(), name+".git"), filepath.Join(filepath.Dir(b.state), name)
	check(b.t, os.Mkdir(remote, 0o700))
	b.git(remote, "init", "--quiet", "--bare", "--initial-branch", "trunk")
	check(b.t, os.Mkdir(repo, 0o700))
	b.git(repo, "init", "--quiet", "--initial-branch", "trunk")
	b.git(repo, "remote", "add", "origin", remote)
	b.git(repo, "commit", "--quiet", "--allow-empty", "--message", "first")
	b.git(repo, "push", "--quiet", "origin", "trunk")
	return repo
}

// archiveScript is for the sessions that begin in the home folder.
func (b *box) archiveScript(text string) {
	b.t.Helper()
	folder := filepath.Join(filepath.Dir(b.state), ".hyperspanner")
	check(b.t, os.MkdirAll(folder, 0o700))
	check(b.t, os.WriteFile(filepath.Join(folder, "archive"), []byte("#!/bin/sh\n"+text+"\n"), 0o700))
}

// The whole way with a real runner: the machine sleeps, and has work that nobody has saved.
func TestDeletionNamesUnsavedWork(t *testing.T) {
	s, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	home := filepath.Dir(m.state)
	repo := m.repo("x")
	m.open(app, "one", "two")
	m.says(app, "one", "a secret task")
	m.local(`"op":"create_worktree","session":"one","repo":"~/x","branch":"fix-y"`)
	tree := filepath.Join(home, ".sessions", "one", "worktrees", "x")
	m.git(tree, "commit", "--quiet", "--allow-empty", "--message", "a secret commit")
	check(t, os.WriteFile(filepath.Join(tree, "new"), nil, 0o600))
	m.sleeps()

	d := app.deletes(m.id, "")
	equal(t, d.Step, stepLooking)
	equal(t, *app.machine(m.id).Wanted, stateRunning)
	first := app.asks(m.id)
	equal(t, first.ID, d.ID)
	equal(t, first.Loss.Unchecked, "")
	equal(t, len(first.Loss.Sessions), 1)
	l := first.Loss.Sessions[0]
	equal(t, l.ID, "one")
	equal(t, *l.Title, "a secret task")
	equal(t, l.Transcript, true)
	equal(t, len(l.Work), 1)
	equal(t, l.Work[0].Path, tree)
	equal(t, fmt.Sprint(l.Work[0].Changes), "[?? new]")
	equal(t, len(l.Work[0].Commits) == 1 && strings.HasSuffix(l.Work[0].Commits[0], " a secret commit"), true)
	equal(t, len(first.Loss.Repos), 0)

	// The machine goes on as before, and only the newest answer can be confirmed.
	m.open(app, "three")
	check(t, os.WriteFile(filepath.Join(repo, "newer"), nil, 0o600))
	equal(t, app.deletion(m.id, "nonsense").refusedWith(), "other_loss")
	next := app.deletes(m.id, first.ID)
	equal(t, next.Confirms, first.ID)
	second := app.asks(m.id)
	equal(t, second.ID, next.ID)
	equal(t, len(second.Loss.Repos), 1)
	equal(t, second.Loss.Repos[0].Path, repo)
	equal(t, fmt.Sprint(second.Loss.Repos[0].Changes, second.Loss.Repos[0].Sessions), "[?? newer] [one]")
	equal(t, app.deletion(m.id, first.ID).refusedWith(), "other_loss")
	_, err := os.Stat(tree)
	check(t, err)
	equal(t, f.count("calls", "delete "+m.id), 0)

	commit := m.git(tree, "rev-parse", "HEAD")
	app.deletes(m.id, second.ID)
	app.deleted(f, m.id)
	lists := app.archived()
	equal(t, len(lists), 1)
	equal(t, lists[0].ID == m.id && lists[0].Name == "box" && time.Since(lists[0].Removed) < time.Minute, true)
	equal(t, len(lists[0].Sessions), 3)
	at := slices.IndexFunc(lists[0].Sessions, func(s archivedSession) bool { return s.ID == "one" })
	one := lists[0].Sessions[at]
	equal(t, one.Title, "a secret task")
	equal(t, one.Created.Before(one.Archived) && time.Since(one.Created) < 10*time.Minute, true)
	equal(t, len(one.Worktrees), 1)
	w := one.Worktrees[0]
	equal(t, w.Checkout, repo)
	equal(t, strings.HasSuffix(w.Remote, "/x.git"), true)
	equal(t, w.Branch, "fix-y")
	equal(t, w.Commit, commit)
	if strings.Contains(s.log.String(), "secret") {
		t.Error("the log has a title or a commit")
	}
	equal(t, app.deletion(m.id, "").refusedWith(), "no_machine")
}

// With a script archive and nothing unsaved, one request is enough, also if an agent works.
func TestDeletionWithAScript(t *testing.T) {
	_, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	m.repo("x")
	saved := t.TempDir()
	m.archiveScript("echo it broke >&2; exit 3")
	m.open(app, "one", "two")
	m.local(`"op":"create_worktree","session":"two","repo":"~/x","branch":"fix-y"`)
	m.says(app, "one", "long")
	m.says(app, "two", "hello")

	// The script fails, and the sessions are still there.
	app.deletes(m.id, "")
	d := app.asks(m.id)
	equal(t, len(d.Loss.Sessions), 2)
	for _, l := range d.Loss.Sessions {
		equal(t, l.Transcript, true)
		equal(t, strings.Contains(l.Problem, "it broke"), true)
	}
	equal(t, f.count("calls", "delete "+m.id), 0)

	m.archiveScript(`cp "$HYPERSPANNER_ARCHIVE_DIR/transcript.jsonl" "` + saved + `/$HYPERSPANNER_SESSION_ID"`)
	app.deletes(m.id, "")
	app.deleted(f, m.id)
	for id, text := range map[string]string{"one": "long", "two": "hello"} {
		transcript, err := os.ReadFile(filepath.Join(saved, id))
		check(t, err)
		equal(t, strings.Contains(string(transcript), text), true)
	}
	equal(t, len(app.archived()[0].Sessions), 2)
}

// Nobody can look for work on a machine that does not start, or whose runner does not come.
func TestDeletionWithoutALook(t *testing.T) {
	_, app, f := newBackendServer(t)
	r := app.created(f, "box").connect()
	equal(t, r.put("/api/runner/sessions", strings.NewReader(`{"sessions":[{"id":"open"}],"archived":[{"id":"old","title":"a \u0000 title"}]}`)).StatusCode, http.StatusNoContent)
	r.conn.End(nil)
	app.must(r.id, "stop")
	app.reaches(r.id, stateStopped)
	f.write("fault", "start begun fail always")
	app.deletes(r.id, "")
	d := app.asks(r.id)
	equal(t, strings.Contains(d.Loss.Unchecked, "could not be started: it failed at begun"), true)
	equal(t, d.Loss.Forgets, false)

	// It starts after all, and the runner does not come.
	f.remove("fault")
	app.reaches(r.id, stateRunning)
	app.deletes(r.id, "")
	d = app.asks(r.id)
	equal(t, strings.Contains(d.Loss.Unchecked, "does not connect"), true)
	equal(t, f.count("calls", "delete "+r.id), 0)
	app.deletes(r.id, d.ID)
	app.deleted(f, r.id)

	// The list is the last one that the server had.
	lists := app.archived()
	equal(t, len(lists) == 1 && len(lists[0].Sessions) == 1, true)
	equal(t, lists[0].Sessions[0].ID+lists[0].Sessions[0].Title, "olda \x00 title")
}

// A machine that has never joined has no sessions, so the server need not wait for it.
func TestDeletionDuringACreate(t *testing.T) {
	for _, how := range []string{"hang", "fail always"} {
		t.Run(how, func(t *testing.T) {
			_, app, f := newBackendServer(t, "HYPERSPANNER_MAX_MACHINES", "1")
			f.write("fault", "create made "+how)
			id := app.create("box")
			eventually(t, 10*time.Second, "the create goes wrong", func() bool { return f.count("hanging", "made") > 0 || app.machine(id).Error != nil })
			equal(t, app.deletes(id, "").Step, stepDeleting)
			app.deleted(f, id)
			equal(t, f.read("overlaps"), "")
			equal(t, len(app.archived()), 0)
			os.Remove(filepath.Join(f.dir, "fault"))
			app.create("next")
		})
	}
}

// deletionRunner plays the runner of a machine with two sessions, which the server can delete.
type deletionRunner struct {
	*testRunner
	before func(op string) // is called before each answer, and can block
	left   func()          // is called once a connection of the server's has ended
	loss   Loss            // what find_loss answers

	mu       sync.Mutex
	last     *wire.Conn // the newest connection of the server's
	archived []string
	fails    map[string]string // the errors of archive
}

func (a testApp) deletionRunner(f backendFiles, name string) *deletionRunner {
	a.s.t.Helper()
	d := &deletionRunner{testRunner: a.created(f, name), before: func(string) {}, left: func() {}, loss: *unchecked(""), fails: map[string]string{}}
	return d
}

// serves connects, and again after the server has ended, until the machine is removed or the test ends.
func (d *deletionRunner) serves() {
	d.s.t.Helper()
	d.connect()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case q := <-d.apps:
				if q.T == "connect" {
					go d.serve(q.ID)
				}
			case <-d.lost:
				for d.tryConnect() != nil {
					select {
					case <-ctx.Done():
						return
					case <-time.After(100 * time.Millisecond):
					}
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	d.s.t.Cleanup(func() { cancel(); <-done })
}

// cut ends all connections, as a restart of the runner does.
func (d *deletionRunner) cut() {
	d.mu.Lock()
	d.last.Close()
	d.mu.Unlock()
	d.conn.End(nil)
}

func (d *deletionRunner) serve(id string) {
	conn, err := d.answer(id)
	if err != nil {
		return
	}
	defer conn.Close()
	d.mu.Lock()
	d.last = conn
	d.mu.Unlock()
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		defer d.left()
		for in := bufio.NewReader(conn); ; {
			line, err := in.ReadBytes('\n')
			if err != nil {
				return
			}
			lines <- line
		}
	}()
	for line := range lines {
		var q struct{ Rec runnerRequest }
		if json.Unmarshal(line, &q) != nil {
			return
		}
		op := q.Rec.Op
		if q.Rec.Stop {
			op += " stop"
		}
		d.before(op)
		answer := map[string]any{"t": "res", "id": q.Rec.ID, "ok": true}
		d.mu.Lock()
		open, old := []string{}, []map[string]any{}
		if op == "archive" {
			if why := d.fails[q.Rec.Session]; why != "" {
				answer["ok"], answer["error"] = false, why
			} else if !slices.Contains(d.archived, q.Rec.Session) {
				d.archived = append(d.archived, q.Rec.Session)
			}
		}
		for _, s := range []string{"one", "two"} {
			if slices.Contains(d.archived, s) {
				old = append(old, map[string]any{"id": s, "title": "the \u0000 title of " + s})
			} else {
				open = append(open, s)
			}
		}
		d.mu.Unlock()
		switch op {
		case "find_loss", "find_loss stop":
			answer["data"] = map[string]any{"sessions": open, "lost": d.loss}
		case "archived_sessions":
			answer["data"] = map[string]any{"sessions": old}
		}
		line, _ = json.Marshal(map[string]any{"rec": answer})
		if _, err := conn.Write(append(line, '\n')); err != nil {
			return
		}
	}
}

// At each step, the server restarts or is killed, or the runner is lost. The deletion goes on, and nobody has to ask again.
func TestDeletionThatIsCutOff(t *testing.T) {
	for _, how := range []string{"restart", "kill", "runner"} {
		t.Run(how, func(t *testing.T) {
			s, app, f := newBackendServer(t)
			for i, step := range []string{"hold", "find_loss", "find_loss stop", "archive", "archived_sessions"} {
				d := app.deletionRunner(f, step)
				reached, goOn := make(chan struct{}), make(chan struct{})
				var once sync.Once
				d.before = func(op string) {
					if op == step {
						once.Do(func() { close(reached); <-goOn })
					}
				}
				d.serves()
				app.deletes(d.id, "")
				within(t, 20*time.Second, "the server comes to "+step, func() bool { <-reached; return true })
				equal(t, app.machine(d.id).Deletion.runs(), true)
				switch how {
				case "restart":
					s.stop()
					s.start()
				case "kill":
					check(t, s.proc.Process.Kill())
					s.proc.Wait()
					s.start()
				case "runner":
					d.cut()
				}
				close(goOn)
				app.deleted(f, d.id)
				lists := app.archived()
				equal(t, len(lists), i+1)
				equal(t, lists[0].ID, d.id) // the last one comes first
				equal(t, len(lists[0].Sessions), 2)
			}
		})
	}
}

// The time of the runner ends while the server stops, and refuses all runners. The next start goes on with the deletion.
func TestStoppingServerDoesNotDecide(t *testing.T) {
	s, app, f := newBackendServer(t)
	d := app.deletionRunner(f, "box")
	reached, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	d.before = func(string) { once.Do(func() { close(reached); <-goOn }) }
	d.serves()
	// The server waits for this request, whose body never comes, for five seconds.
	held, err := net.Dial("tcp", strings.TrimPrefix(s.url, "http://"))
	check(t, err)
	defer held.Close()
	_, err = fmt.Fprintf(held, "POST /api/machines/%s/deletion HTTP/1.1\r\nHost: box\r\nAuthorization: Bearer %s\r\nContent-Length: 2\r\n\r\n", d.id, app.token)
	check(t, err)
	app.deletes(d.id, "")
	within(t, 20*time.Second, "the server looks at the machine", func() bool { <-reached; return true })
	time.Sleep(3 * time.Second) // of the five that a runner has
	began := time.Now()
	s.stop()
	if took := time.Since(began); took < 4*time.Second {
		t.Fatalf("the server has stopped within %v, without the wait for the request", took)
	}
	s.start()
	equal(t, app.machine(d.id).Deletion.Step, stepLooking)
	close(goOn)
	app.deleted(f, d.id)
	equal(t, len(app.archived()[0].Sessions), 2)
}

// The backend's own action goes wrong at each of its steps, in each way, and the machine is deleted in the end.
func TestFaultsOfADelete(t *testing.T) {
	s, app, f := newBackendServer(t)
	for _, step := range []string{"begun", "done"} {
		for _, how := range []string{"fail", "exit", "restart", "kill"} {
			d := app.deletionRunner(f, step+" "+how)
			d.serves()
			if how == "fail" || how == "exit" {
				f.write("fault", "delete "+step+" "+how+" always")
				app.deletes(d.id, "")
				eventually(t, 20*time.Second, "the app gets the error", func() bool {
					m := app.machine(d.id)
					return m.Deletion.Step == stepDeleting && m.Error != nil
				})
				n := f.count("calls", "delete "+d.id)
				eventually(t, 10*time.Second, "the server tries again", func() bool { return f.count("calls", "delete "+d.id) > n })
				f.remove("fault")
			} else {
				f.write("fault", "delete "+step+" hang")
				app.deletes(d.id, "")
				f.hangs(step)
				if how == "restart" {
					s.stop()
				} else {
					check(t, s.proc.Process.Kill())
					s.proc.Wait()
				}
				s.start()
			}
			app.deleted(f, d.id)
			equal(t, len(app.archived()[0].Sessions), 2)
			equal(t, f.count("calls", "create "+d.id)+f.count("calls", "start "+d.id), 1)
		}
	}
	equal(t, f.read("overlaps"), "")
}

// While the server deletes a machine, nothing else can begin there, nor can it go to sleep.
func TestNothingBeginsDuringADeletion(t *testing.T) {
	s, app, f := newBackendServer(t)
	d := app.deletionRunner(f, "box")
	reached, goOn := make(chan string), make(chan struct{})
	var holds atomic.Int32
	d.before = func(op string) {
		if op == "hold" {
			holds.Add(1)
		}
		if op == "find_loss" {
			reached <- op
			<-goOn
		}
	}
	var left atomic.Int32
	d.left = func() { left.Add(1) }
	d.serves()
	app.sleepsAfter(d.id, "1")
	check(t, d.conn.WriteRecord(map[string]any{"t": "needs", "needs": []need{}}))
	deletion := app.deletes(d.id, "")
	<-reached
	refuses := func() {
		t.Helper()
		for _, what := range []string{"start", "stop", "token"} {
			equal(t, app.order(d.id, what).refusedWith(), "deleting")
		}
		_, err := app.reach(d.id)
		equal(t, refusedWith(err), "deleting")
		_, err = app.wake(d.id)
		equal(t, refusedWith(err), "deleting")
		equal(t, app.deletion(d.id, "nonsense").refusedWith(), "other_loss")
		equal(t, app.deletes(d.id, "").ID, deletion.ID) // the same request again
	}
	refuses()
	time.Sleep(3 * time.Second)
	equal(t, f.count("calls", "stop "+d.id), 0)
	refuses()

	// The person gives it up, and the machine is as before.
	res := app.call("DELETE", "/api/machines/"+d.id+"/deletion")
	equal(t, res.StatusCode, http.StatusOK)
	equal(t, app.machine(d.id).Deletion == nil, true)
	// The runner hears of it at once, and not only after it has looked at everything.
	eventually(t, 5*time.Second, "the server's connection ends", func() bool { return left.Load() == 1 })
	goOn <- struct{}{}
	app.must(d.id, "start")
	f.rounds(5)
	equal(t, app.machine(d.id).Deletion == nil && app.has(d.id), true)
	equal(t, f.count("calls", "delete "+d.id), 0)
	equal(t, len(d.archived), 0)
	equal(t, app.call("DELETE", "/api/machines/"+d.id+"/deletion").StatusCode, http.StatusOK)

	// Once the backend deletes it, it is too late.
	app.sleepsAfter(d.id, `"never"`)
	f.write("fault", "delete begun hang")
	deletion = app.deletes(d.id, "")
	<-reached
	goOn <- struct{}{}
	f.hangs("begun")
	refuses()
	// The runner that comes back has to hold still too.
	eventually(t, 10*time.Second, "the server holds the runner", func() bool { return holds.Load() == 2 })
	d.cut()
	eventually(t, 10*time.Second, "the server holds the runner again", func() bool { return holds.Load() == 3 })
	equal(t, app.call("DELETE", "/api/machines/"+d.id+"/deletion").refusedWith(), "deleting")
	equal(t, d.put("/api/runner/sessions", strings.NewReader(onlyTitle("late"))).refusedWith(), "deleting")
	s.stop()
	s.start()
	app.deleted(f, d.id)
	equal(t, len(app.archived()[0].Sessions), 2)
}

// A session that cannot be archived is named, and the other one is archived. Another person sees none of that.
func TestDeletionWithASessionThatFails(t *testing.T) {
	s, _, f := newBackendServer(t, "HYPERSPANNER_ALLOWED_SUBS", "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	d := ada.deletionRunner(f, "box")
	d.fails["one"] = "the script failed"
	d.serves()
	ada.deletes(d.id, "")
	asked := ada.asks(d.id)
	equal(t, len(asked.Loss.Sessions), 1)
	equal(t, asked.Loss.Sessions[0].ID+": "+asked.Loss.Sessions[0].Problem, "one: the script failed")
	equal(t, f.count("calls", "delete "+d.id), 0)
	for _, confirm := range []string{"", asked.ID} {
		equal(t, alan.deletion(d.id, confirm).refusedWith(), "no_machine")
	}
	equal(t, alan.call("DELETE", "/api/machines/"+d.id+"/deletion").refusedWith(), "no_machine")
	ada.deletes(d.id, asked.ID)
	ada.deleted(f, d.id)
	equal(t, len(ada.archived()[0].Sessions), 1)
	equal(t, len(alan.archived()), 0)
}

func TestConfirmedLoss(t *testing.T) {
	work := func(path string, more ...string) LostWork {
		w := LostWork{Path: path}
		for _, m := range more {
			kind, text, _ := strings.Cut(m, " ")
			switch kind {
			case "change":
				w.Changes = append(w.Changes, text)
			case "commit":
				w.Commits = append(w.Commits, text)
			case "problem":
				w.Problem = text
			case "rest":
				w.Rest = text
			}
		}
		return w
	}
	session := func(id string, work ...LostWork) *Loss { return &Loss{Sessions: []LostSession{{ID: id, Work: work}}} }
	repo := func(work LostWork) *Loss { return &Loss{Repos: []LostRepo{{LostWork: work}}} }
	transcript := func(id string) *Loss { return &Loss{Sessions: []LostSession{{ID: id, Transcript: true}}} }
	problem := func(text string) *Loss { return &Loss{Sessions: []LostSession{{ID: "one", Problem: text}}} }
	for name, c := range map[string]struct {
		lost, confirmed *Loss
		want            bool
	}{
		"nothing":                          {&Loss{}, nil, true},
		"less than confirmed":              {&Loss{}, session("one", work("/x", "change a")), true},
		"work":                             {session("one", work("/x", "change a")), nil, false},
		"the same work":                    {session("one", work("/x", "change a", "commit b")), session("one", work("/x", "change a", "commit b")), true},
		"another change":                   {session("one", work("/x", "change a", "change b")), session("one", work("/x", "change a")), false},
		"the change elsewhere":             {repo(work("/y", "change a")), repo(work("/x", "change a")), false},
		"another commit":                   {repo(work("/x", "commit b")), repo(work("/x", "commit a")), false},
		"the commits of a worktree, later": {repo(work("/main", "commit b")), session("one", work("/x", "commit b")), true},
		"another rest":                     {repo(work("/x", "rest 2")), repo(work("/x", "rest 1")), false},
		"a transcript":                     {transcript("one"), session("one", work("/x")), false},
		"the same transcript":              {transcript("one"), transcript("one"), true},
		"another transcript":               {transcript("two"), transcript("one"), false},
		"a problem in other words":         {problem("after 2 s"), problem("after 1 s"), true},
		"a new problem":                    {problem("after 2 s"), transcript("one"), false},
		"a repo's problem":                 {repo(work("/x", "problem a")), repo(work("/x", "change a")), false},
		"no look":                          {unchecked("a"), session("one", work("/x")), false},
		"no look for another reason":       {unchecked("a"), unchecked("b"), true},
		"a look after none":                {repo(work("/x", "change a")), unchecked("b"), false},
		"only out of the list":             {&Loss{Unchecked: "a", Forgets: true}, unchecked("a"), false},
	} {
		if got := c.lost.within(c.confirmed); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
