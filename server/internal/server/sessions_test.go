package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// listWait is the least time between two lists of a runner.
const listWait = time.Second

// sessionList is what a test reads of a machine's list.
type sessionList struct {
	Sessions []listedSession
	Archived []struct {
		ID, Title, Folder string
		Created, Archived time.Time
		Worktrees         []struct{ Checkout, Remote, Branch, Commit string }
	}
}

type listedSession struct {
	ID, Title, Folder, Phase string
	Open, Running, Asks      bool
	Created                  time.Time
	StartedBy                *struct{ Machine, Session string }
	Worktrees                []struct{ Checkout, Path, Branch string }
}

func (a testApp) sessions(machine string) reply {
	a.s.t.Helper()
	return a.call("GET", "/api/machines/"+machine+"/sessions")
}

func (a testApp) sessionList(machine string) (list sessionList) {
	a.s.t.Helper()
	res := a.sessions(machine)
	equal(a.s.t, res.StatusCode, http.StatusOK)
	check(a.s.t, json.Unmarshal([]byte(res.body), &list))
	return list
}

func (l sessionList) find(id string) *listedSession {
	for _, s := range l.Sessions {
		if s.ID == id {
			return &s
		}
	}
	return nil
}

func (r *testRunner) sends(list string) reply {
	r.s.t.Helper()
	return r.put("/api/runner/sessions", strings.NewReader(list))
}

// onlyTitle is a list with one session.
func onlyTitle(title string) string {
	b, _ := json.Marshal(map[string]any{"sessions": []any{map[string]any{"id": "one", "title": title}}, "archived": []any{}})
	return string(b)
}

func TestListsOfSessions(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	box, second, foreign := ada.addMachine("box").join(), ada.addMachine("second").join(), alan.addMachine("box").join()
	atAda, atAlan := ada.connect(websocket.DialOptions{}), alan.connect(websocket.DialOptions{})
	// The next record has to be this one, so the other lists do not come again.
	told := func(conn *websocket.Conn, machine string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, record, err := conn.Read(ctx)
		check(t, err)
		equal(t, strings.TrimSpace(string(record)), `{"machine":"`+machine+`","t":"sessions_changed"}`)
	}

	equal(t, ada.sessions(box.id).refusedWith(), "no_sessions")
	// A newer runner can send more than this server knows, and a title can have any character.
	first := `{"sessions":[{"id":"one","title":"the \u0000 secret \ud800 title","later":1}],"archived":[],"later":{}}`
	equal(t, box.sends(first).StatusCode, http.StatusNoContent)
	told(atAda, box.id)
	equal(t, ada.sessions(box.id).body, first)
	equal(t, second.sends(onlyTitle("the secret title of the second")).StatusCode, http.StatusNoContent)
	told(atAda, second.id)
	equal(t, box.sends(onlyTitle("the new secret title")).StatusCode, http.StatusNoContent)
	told(atAda, box.id)
	equal(t, ada.sessions(box.id).body, onlyTitle("the new secret title"))

	// Another person gets nothing of that, and neither does a machine, also if it reaches the others.
	equal(t, foreign.sends(onlyTitle("the secret of Alan")).StatusCode, http.StatusNoContent)
	told(atAlan, foreign.id)
	equal(t, alan.sessions(box.id).refusedWith(), "no_machine")
	equal(t, ada.sessions(foreign.id).refusedWith(), "no_machine")
	ada.allow(box.id, true)
	equal(t, testApp{s, "", box.key}.sessions(second.id).refusedWith(), "unknown_token")

	// What is not a list changes nothing.
	for _, body := range []string{"", "null", "[]", "{}", `{"sessions":[]}`, `{"archived":[]}`, `{"sessions":{},"archived":[]}`,
		onlyTitle("x") + "x", strings.Replace(onlyTitle("x"), "x", "\xff", 1), onlyTitle(strings.Repeat("x", wire.MaxListBytes))} {
		if res := box.sends(body); res.refusedWith() != "bad_request" {
			t.Errorf("the list %.50q: %d %s", body, res.StatusCode, res.body)
		}
	}
	equal(t, ada.sessions(box.id).body, onlyTitle("the new secret title"))

	// An app that connects hears which machines have a list. The server has restarted meanwhile.
	s.stop()
	s.start()
	again := ada.connect(websocket.DialOptions{})
	told(again, box.id)
	told(again, second.id)

	// The list stays until the next runner of the machine sends its own.
	next := ada.newToken(box.id).join()
	equal(t, box.sends(onlyTitle("late")).refusedWith(), "unknown_key")
	equal(t, ada.sessions(box.id).body, onlyTitle("the new secret title"))
	equal(t, next.sends(onlyTitle("next")).StatusCode, http.StatusNoContent)
	told(again, box.id)

	// Nothing of it stays after the machine was removed.
	equal(t, ada.call("DELETE", "/api/machines/"+box.id).StatusCode, http.StatusNoContent)
	equal(t, ada.sessions(box.id).refusedWith(), "no_machine")
	equal(t, next.sends(onlyTitle("late")).refusedWith(), "removed")
	var left int
	check(t, s.db.QueryRow(context.Background(), `SELECT count(*) FROM machines WHERE sessions IS NOT NULL AND removed IS NOT NULL`).Scan(&left))
	equal(t, left, 0)
	if strings.Contains(s.log.String(), "secret") {
		t.Error("the log has a title")
	}
}

// TestKeyChangesDuringAList has a list on its way while another runner joins as the machine.
func TestKeyChangesDuringAList(t *testing.T) {
	s := newServer(t, "ada")
	ada := s.signIn("ada", "Mac")
	box := ada.addMachine("box").join()
	list := onlyTitle("old")
	conn, err := net.Dial("tcp", strings.TrimPrefix(s.url, "http://"))
	check(t, err)
	defer conn.Close()
	fmt.Fprintf(conn, "PUT /api/runner/sessions HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n%s", box.key, len(list), list[:5])
	time.Sleep(500 * time.Millisecond) // the server has looked at the key
	next := ada.newToken(box.id).join()
	equal(t, next.sends(onlyTitle("new")).StatusCode, http.StatusNoContent)
	_, err = conn.Write([]byte(list[5:]))
	check(t, err)
	answer := make([]byte, 12)
	_, err = io.ReadFull(conn, answer)
	check(t, err)
	equal(t, string(answer), "HTTP/1.1 401")
	equal(t, ada.sessions(box.id).body, onlyTitle("new"))
}

// local sends a request to the runner from a program on its machine.
func (b *box) local(request string) {
	b.t.Helper()
	conn, err := net.Dial("unix", filepath.Join(b.state, "sockets", "runner.sock"))
	check(b.t, err)
	defer conn.Close()
	_, err = conn.Write([]byte(`{"rec":{"t":"req","id":"local",` + request + "}}\n"))
	check(b.t, err)
	check(b.t, conn.SetReadDeadline(time.Now().Add(30*time.Second)))
	for in := json.NewDecoder(conn); ; {
		var answer struct {
			Rec struct {
				ID    string
				OK    bool
				Error string
			}
		}
		check(b.t, in.Decode(&answer))
		if answer.Rec.ID != "local" {
			continue
		}
		if !answer.Rec.OK {
			b.t.Fatalf("%s: %s", request, answer.Rec.Error)
		}
		return
	}
}

// says sends a message of the person to a session, and leaves.
func (b *box) says(a testApp, session, text string) {
	b.t.Helper()
	l := a.lines(b.id)
	defer l.conn.Close()
	l.ask("attach", session, "")
	l.send(`{"session":"` + session + `","rec":{"t":"hello","v":2}}`)
	l.until(`"session":"`+session+`"`, `"t":"snapshot"`)
	l.send(`{"session":"` + session + `","rec":{"t":"req","id":"s","op":"send","text":"` + text + `"}}`)
	l.until(`"session":"`+session+`"`, `"id":"s"`, `"ok":true`)
}

func TestRealRunnerSendsItsList(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	b := app.newBox("box")
	home := filepath.Dir(b.state)
	check(t, os.WriteFile(filepath.Join(home, "scenario.json"), []byte(`{
		"default": [{"assistant": {"text": "ok"}}],
		"prompts": [{"match": "secret question", "once": false, "steps": [{"dialog": {"method": "confirm", "title": "Delete it?"}}]}]}`), 0o600))
	has := func(what string, ok func(sessionList) bool) {
		t.Helper()
		eventually(t, 15*time.Second, "the server's list shows "+what, func() bool { return ok(app.sessionList(b.id)) })
	}
	session := func(id string, ok func(listedSession) bool) func(sessionList) bool {
		return func(l sessionList) bool { s := l.find(id); return s != nil && ok(*s) }
	}
	eventually(t, 5*time.Second, "the first list", func() bool { return app.sessions(b.id).StatusCode == http.StatusOK })

	// No app is connected to the runner while it has to notice these changes.
	b.local(`"op":"start","session":"one","folder":"~"`)
	has("the start", session("one", func(s listedSession) bool {
		return s.Open && s.Running && s.Folder == home && time.Since(s.Created) < time.Minute && s.StartedBy == nil
	}))
	b.says(app, "one", "a secret question")
	has("the title and the question", session("one", func(s listedSession) bool {
		return s.Title == "a secret question" && s.Phase == "working" && s.Asks
	}))
	b.local(`"op":"close","session":"one"`)
	has("the end, with the question", session("one", func(s listedSession) bool { return !s.Open && !s.Running && s.Asks }))
	b.local(`"op":"start","session":"two","folder":"~","by":{"machine":"","session":"one"}`)
	has("who started it", session("two", func(s listedSession) bool { return s.StartedBy != nil && s.StartedBy.Session == "one" }))
	b.says(app, "two", "a secret task")
	has("the state", session("two", func(s listedSession) bool { return s.Title == "a secret task" && s.Phase == "idle" && !s.Asks }))

	// An archived session has its repos.
	repo := filepath.Join(home, "x")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Ada", "-c", "user.email=ada@example.com"}, args...)...)
		cmd.Env = b.env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	check(t, os.Mkdir(repo, 0o700))
	git("init", "--quiet")
	git("commit", "--quiet", "--allow-empty", "--message", "first")
	b.local(`"op":"create_worktree","session":"two","repo":"~/x","branch":"fix-y"`)
	worktree := filepath.Join(home, ".sessions", "two", "worktrees", "x")
	isOn := func(branch string) func(sessionList) bool {
		return session("two", func(s listedSession) bool {
			return len(s.Worktrees) == 1 && s.Worktrees[0].Checkout == repo && s.Worktrees[0].Path == worktree && s.Worktrees[0].Branch == branch
		})
	}
	has("the worktree", isOn("fix-y"))
	git("-C", worktree, "switch", "--quiet", "--create", "fix-z")
	has("the worktree's new branch", isOn("fix-z"))
	git("remote", "add", "origin", "http://ada:the-password@127.0.0.1:1/x.git") // it does not answer
	b.local(`"op":"archive","session":"two","lose":true`)
	has("the archived session", func(l sessionList) bool { return l.find("two") == nil && len(l.Archived) == 1 })
	archived := app.sessionList(b.id).Archived[0]
	if archived.ID != "two" || archived.Title != "a secret task" || archived.Folder != home || archived.Archived.Before(archived.Created) || len(archived.Worktrees) != 1 {
		t.Fatalf("the archived session is %+v", archived)
	}
	w := archived.Worktrees[0]
	equal(t, w.Checkout, repo)
	equal(t, w.Remote, "http://127.0.0.1:1/x.git")
	equal(t, w.Branch, "fix-z")
	equal(t, w.Commit, git("rev-parse", "HEAD"))

	// The list stays while the machine is away, and a new one replaces it.
	b.network.cut()
	eventually(t, 5*time.Second, "the machine is away", func() bool { return !app.connected(b.id) })
	b.local(`"op":"remove","session":"one"`)
	b.local(`"op":"start","session":"three","folder":"~"`)
	time.Sleep(2 * listWait)
	if l := app.sessionList(b.id); l.find("one") == nil || l.find("three") != nil || len(l.Archived) != 1 {
		t.Errorf("without the machine, the list is %+v", l)
	}
	b.network.mend()
	eventually(t, 15*time.Second, "the machine is back", func() bool { return app.connected(b.id) })
	has("what happened meanwhile", func(l sessionList) bool {
		return l.find("one") == nil && l.find("three") != nil && len(l.Archived) == 1
	})

	// The sessions beside the archived one do not change.
	time.Sleep(2 * listWait)
	b.local(`"op":"remove","session":"two","archived":"` + archived.Archived.Format(time.RFC3339Nano) + `"`)
	has("that the archived session is deleted", func(l sessionList) bool { return l.find("three") != nil && len(l.Archived) == 0 })

	// Many changes go in few requests.
	time.Sleep(2 * listWait)
	conn := app.connect(websocket.DialOptions{})
	var told atomic.Int32
	go func() {
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
			told.Add(1)
		}
	}()
	began := time.Now()
	for i := range 50 {
		b.local(fmt.Sprintf(`"op":"set_guard","session":"three","on":%t`, i%2 == 0))
	}
	b.local(`"op":"close","session":"three"`)
	has("the last change", session("three", func(s listedSession) bool { return !s.Open }))
	time.Sleep(listWait)
	// One as the app connects, and then at most one in each interval.
	if most := 2 + int32(time.Since(began)/listWait); told.Load() > most {
		t.Errorf("the app heard of %d lists, want at most %d", told.Load(), most)
	}

	// The list also stays without the runner.
	b.stop()
	eventually(t, 5*time.Second, "the runner is gone", func() bool { return !app.connected(b.id) })
	equal(t, len(app.sessionList(b.id).Sessions), 1)
	for _, text := range []string{"secret", "the-password"} {
		if strings.Contains(s.log.String(), text) {
			t.Errorf("the server's log has %q", text)
		}
	}
}
