package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The connections from a machine to the person's other machines.

func (a testApp) allow(machine string, yes bool) {
	a.s.t.Helper()
	res := a.call("PATCH", "/api/machines/"+machine, fmt.Sprintf(`{"reachesOthers":%v}`, yes))
	equal(a.s.t, res.StatusCode, http.StatusOK)
}

// reach opens a connection to another machine.
func (r *testRunner) reach(machine string) (*wire.Conn, error) {
	return r.s.dial("/api/runner/machines/"+machine+"/connect", r.key)
}

// reached returns both ends of such a connection, and what the other runner hears about it.
func (r *testRunner) reached(other *testRunner) (here, there *wire.Conn, q connectRecord) {
	r.s.t.Helper()
	opened := make(chan *wire.Conn, 1)
	go func() {
		q = <-other.apps
		conn, err := other.answer(q.ID)
		if err != nil {
			r.s.t.Error(err)
		}
		opened <- conn
	}()
	here, err := r.reach(other.id)
	check(r.s.t, err)
	there = <-opened
	return here, there, q
}

// list returns what the runner's list of machines says.
func (r *testRunner) list() (names, connected []string, allowed bool) {
	r.s.t.Helper()
	res := testApp{s: r.s, token: r.key}.call("GET", "/api/runner/machines")
	equal(r.s.t, res.StatusCode, http.StatusOK)
	var got struct {
		Machines []struct {
			ID, Name  string
			Connected bool
		}
		Self    string
		Allowed bool
	}
	check(r.s.t, json.Unmarshal([]byte(res.body), &got))
	equal(r.s.t, got.Self, r.id)
	for _, m := range got.Machines {
		names = append(names, m.Name)
		if m.Connected {
			connected = append(connected, m.Name)
		}
	}
	return names, connected, got.Allowed
}

func TestPermissionForOtherMachines(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Alan's Mac")
	a, b := ada.addMachine("a").join().connect(), ada.addMachine("b").join().connect()
	off := ada.addMachine("off")
	foreign := alan.addMachine("foreign").join().connect()
	refused := func(machine, code string) {
		t.Helper()
		_, err := a.reach(machine)
		equal(t, refusedWith(err), code)
	}

	// It is off for a new machine, whose list works all the same.
	equal(t, ada.machines()[0].ReachesOthers, false)
	refused(b.id, "no_permission")
	refused("nonsense", "no_permission")
	names, connected, allowed := a.list()
	equal(t, fmt.Sprint(names, connected, allowed), "[a b off] [a b] false")

	// Only its person can give it, and it goes one way.
	equal(t, alan.call("PATCH", "/api/machines/"+a.id, `{"reachesOthers":true}`).refusedWith(), "no_machine")
	alan.allow(foreign.id, true)
	ada.allow(a.id, true)
	equal(t, ada.machines()[0].ReachesOthers, true)
	equal(t, ada.machines()[0].Name, "a")
	_, _, allowed = a.list()
	equal(t, allowed, true)
	_, err := b.reach(a.id)
	equal(t, refusedWith(err), "no_permission")

	// Another person's machine looks like none.
	refused(foreign.id, "no_machine")
	refused("nonsense", "no_machine")
	_, err = foreign.reach(a.id)
	equal(t, refusedWith(err), "no_machine")
	names, _, _ = foreign.list()
	equal(t, fmt.Sprint(names), "[foreign]")
	refused(off.id, "not_connected")
	refused(a.id, "own_machine")
	equal(t, len(a.apps)+len(foreign.apps), 0)

	// The other runner hears from the server who asks.
	here, there, q := a.reached(b)
	equal(t, q.Machine, namedMachine{ID: a.id, Name: "a"})
	equal(t, q.App, "")
	for _, ends := range [][2]*wire.Conn{{here, there}, {there, here}} {
		ends[0].Write([]byte("hello"))
		got := make([]byte, 5)
		_, err := io.ReadFull(ends[1], got)
		check(t, err)
		equal(t, string(got), "hello")
	}

	// A new name leaves the permission alone.
	equal(t, ada.call("PATCH", "/api/machines/"+a.id, `{"name":"new"}`).StatusCode, http.StatusOK)
	equal(t, ada.machines()[0].ReachesOthers, true)

	// Without the permission, the connections that the machine has opened end, and no others.
	atApp, atA := a.joined(ada)
	waiting := make(chan error, 1)
	go func() { _, err := a.reach(b.id); waiting <- err }()
	<-b.apps
	ada.allow(a.id, false)
	err = ends(t, here)
	equal(t, websocket.CloseStatus(err), 4001)
	equal(t, strings.Contains(err.Error(), "no_permission"), true)
	equal(t, ends(t, there), nil)
	equal(t, refusedWith(within(t, time.Second, "the one that waits is refused", func() error { return <-waiting })), "no_permission")
	refused(b.id, "no_permission")
	atApp.Write([]byte("x"))
	_, err = io.ReadFull(atA, make([]byte, 1))
	check(t, err)
	equal(t, len(a.lost)+len(b.lost), 0)

	// A runner that would take the machine for an app is not asked.
	ada.allow(a.id, true)
	again := func(r *testRunner, v int) {
		t.Helper()
		r.conn.End(nil)
		<-r.lost
		r.v = v
		r.connect()
	}
	again(b, 1)
	refused(b.id, "old_runner")
	again(b, 2)

	// The connections end with the machine at either end.
	here, _, _ = a.reached(b)
	equal(t, ada.call("DELETE", "/api/machines/"+b.id).StatusCode, http.StatusNoContent)
	equal(t, websocket.CloseStatus(ends(t, here)), 4004)
	c := ada.addMachine("c").join().connect()
	here, _, _ = a.reached(c)

	// Another computer that takes the machine's place needs a yes of its own.
	next := ada.newToken(a.id).join().connect()
	equal(t, websocket.CloseStatus(ends(t, here)), 4001)
	_, err = next.reach(c.id)
	equal(t, refusedWith(err), "no_permission")
	ada.allow(a.id, true)
	here, _, _ = next.reached(c)
	equal(t, ada.call("DELETE", "/api/machines/"+a.id).StatusCode, http.StatusNoContent)
	equal(t, websocket.CloseStatus(ends(t, here)), 4001)
}

// network is a way to the server that a test can cut.
type network struct {
	url string

	mu    sync.Mutex
	down  bool
	conns []net.Conn
}

func newNetwork(t *testing.T, s *testServer) *network {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	n := &network{url: "http://" + l.Addr().String()}
	t.Cleanup(func() { l.Close(); n.cut() })
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", strings.TrimPrefix(s.url, "http://"))
			if err != nil {
				in.Close()
				continue
			}
			n.mu.Lock()
			if n.down {
				in.Close()
				out.Close()
			}
			n.conns = append(n.conns, in, out)
			n.mu.Unlock()
			go func() { io.Copy(out, in); out.Close() }()
			go func() { io.Copy(in, out); in.Close() }()
		}
	}()
	return n
}

func (n *network) cut() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.down = true
	for _, conn := range n.conns {
		conn.Close()
	}
	n.conns = nil
}

func (n *network) mend() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.down = false
}

// box is a machine with a real runner, whose fake pi does what the first word of an agent's message says.
type box struct {
	*realRunner
	id      string
	network *network
}

func (a testApp) newBox(name string) *box {
	a.s.t.Helper()
	m := a.addMachine(name)
	return a.boxOf(m.id, m.token)
}

// boxOf makes the box of a machine that has yet to join.
func (a testApp) boxOf(id, token string) *box {
	t := a.s.t
	t.Helper()
	b := &box{realRunner: newRunner(t), id: id, network: newNetwork(t, a.s)}
	say := func(text string) any { return map[string]any{"assistant": map[string]any{"text": text}} }
	tool := func(ms int) []any {
		return []any{
			map[string]any{"assistant": map[string]any{"text": "Working.", "tools": []any{map[string]any{"name": "bash", "args": map[string]any{"command": "true"}}}}},
			map[string]any{"tool": map[string]any{"name": "bash", "output": "ok", "duration": ms}},
			say("Worked."),
		}
	}
	// As our extension says what goes on beside the agent.
	runs := func(subagents, processes int) []any {
		text := fmt.Sprintf(`{"subagents":%d,"processes":%d}`, subagents, processes)
		return []any{map[string]any{"ui": map[string]any{"method": "setStatus", "statusKey": "pi-chat-running", "statusText": text}}}
	}
	scenario, err := json.Marshal(map[string]any{
		"default": []any{say("ok")},
		"extensionCommands": map[string]any{
			"subagent": runs(1, 0),
			"process":  runs(0, 1),
			"nothing":  runs(0, 0),
			"sh":       []any{map[string]any{"sh": "{args}"}},
		},
		"prompts": []any{
			map[string]any{"match": ">\nwork", "once": false, "steps": tool(2000)},
			map[string]any{"match": "^(<hc.*>\n)?long", "once": false, "steps": tool(60000)},
			map[string]any{"match": "^(<hc.*>\n)?ask", "once": false, "steps": slices.Insert(tool(0), 1, any(map[string]any{"dialog": map[string]any{"method": "confirm", "title": "Delete it?"}}))},
		},
	})
	check(t, err)
	check(t, os.WriteFile(filepath.Join(filepath.Dir(b.state), "scenario.json"), scenario, 0o600))
	out, err := b.join(b.network.url, token)
	if err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	eventually(t, 10*time.Second, "the box is connected", func() bool { return a.connected(b.id) })
	return b
}

// open starts sessions as the person does.
func (b *box) open(a testApp, sessions ...string) {
	b.t.Helper()
	l := a.lines(b.id)
	defer l.conn.Close()
	for _, session := range sessions {
		l.ask("start", session, `,"folder":"~"`)
	}
}

func (l *lines) ask(op, session, more string) {
	l.t.Helper()
	l.send(fmt.Sprintf(`{"rec":{"t":"req","id":"%s-%s","op":"%s","session":"%s"%s}}`, op, session, op, session, more))
	l.until(fmt.Sprintf(`"id":"%s-%s"`, op, session), `"ok":true`)
}

// abort stops the run of a session as the person does.
func (b *box) abort(a testApp, session string) {
	b.t.Helper()
	l := a.lines(b.id)
	defer l.conn.Close()
	l.ask("attach", session, "")
	l.send(`{"session":"` + session + `","rec":{"t":"hello","v":2}}`)
	l.until(`"session":"`+session+`"`, `"t":"snapshot"`)
	l.send(`{"session":"` + session + `","rec":{"t":"req","id":"a","op":"abort"}}`)
	l.until(`"session":"`+session+`"`, `"id":"a"`, `"ok":true`)
}

// texts returns the messages that pi of a session got.
func (b *box) texts(session string) []string { return b.textsOf(session, "user") }

// textsOf returns the texts of all messages of this role in a session.
func (b *box) textsOf(session, role string) (texts []string) {
	var chat struct{ SessionFile string }
	j, _ := os.ReadFile(filepath.Join(b.state, "chats", session+".json"))
	json.Unmarshal(j, &chat)
	file, _ := os.ReadFile(chat.SessionFile)
	for line := range strings.Lines(string(file)) {
		var l struct {
			Message struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal([]byte(line), &l) != nil || l.Message.Role != role {
			continue
		}
		var text string
		if json.Unmarshal(l.Message.Content, &text) != nil {
			var blocks []struct{ Text string }
			json.Unmarshal(l.Message.Content, &blocks)
			for _, b := range blocks {
				text += b.Text
			}
		}
		texts = append(texts, text)
	}
	return texts
}

// has says how many lines of the messages of a session have all of these texts.
func (b *box) has(session string, texts ...string) (n int) {
	for _, message := range b.texts(session) {
		for line := range strings.Lines(message) {
			if !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(line, text) }) {
				n++
			}
		}
	}
	return n
}

// aboutMessages counts the reports that a session has, by a piece that each of them has.
const aboutMessages = "our message "

// reported waits for a report to a session about a message to another one.
func (b *box) reported(to, about string, texts ...string) {
	b.t.Helper()
	texts = append(texts, "("+about+" on the machine ")
	eventually(b.t, 40*time.Second, fmt.Sprintf("%s has a report with %q", to, texts), func() bool { return b.has(to, texts...) > 0 })
}

// settled waits until no session waits for a message, and then a little longer, for reports that come twice.
func (b *box) settled() {
	b.t.Helper()
	eventually(b.t, 60*time.Second, "no session waits for a message", func() bool {
		j, _ := os.ReadFile(filepath.Join(b.state, "reports.json"))
		return strings.TrimSpace(string(j)) == "{}"
	})
	time.Sleep(1500 * time.Millisecond)
}

// key returns the runner's key for the server.
func (b *box) key() string {
	b.t.Helper()
	j, err := os.ReadFile(filepath.Join(b.state, "server.json"))
	check(b.t, err)
	var saved struct{ Key string }
	check(b.t, json.Unmarshal(j, &saved))
	return saved.Key
}

// agent is an MCP client that runs the tools of a session, as pi does.
type agent struct {
	t       *testing.T
	session *mcp.ClientSession
}

func (b *box) agent(session string) *agent {
	b.t.Helper()
	cmd := exec.Command(runnerProgram, "mcp", "--session", session, "--state-dir", b.state)
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	check(b.t, err)
	b.t.Cleanup(func() { cs.Close() })
	return &agent{b.t, cs}
}

type args = map[string]any

// call returns the text of a tool's answer, and whether it is an error.
func (a *agent) call(tool string, in args) (string, bool) {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := a.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in})
	check(a.t, err)
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func (a *agent) must(tool string, in args) string {
	a.t.Helper()
	text, failed := a.call(tool, in)
	if failed {
		a.t.Fatalf("%s %v: %s", tool, in, text)
	}
	return text
}

func (a *agent) refused(want, tool string, in args) {
	a.t.Helper()
	if text, failed := a.call(tool, in); !failed || !strings.Contains(text, want) {
		a.t.Errorf("%s %v: %q (an error: %v), want the error %q", tool, in, text, failed, want)
	}
}

func TestToolsOnAnotherMachine(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Alan's Mac")
	a, b := ada.newBox("a"), ada.newBox("b")
	foreign := alan.addMachine("foreign").join().connect()
	// Both machines have a session with the same ID, as after a VM was cloned.
	a.open(ada, "me")
	b.open(ada, "me", "quiet")
	me := a.agent("me")
	on := func(machine string, in args) args {
		in["machine"] = machine
		return in
	}

	calls := map[string]args{
		"list_sessions": {}, "read_session": {"session": "me"}, "start_session": {"folder": "~", "message": "work"},
		"send_message": {"session": "me", "message": "hi"}, "stop_run": {"session": "me"}, "close_session": {"session": "me"},
		"archive_session": {"session": "me"},
	}
	for tool, in := range calls {
		me.refused("does not allow this machine", tool, on(b.id, in))
	}
	listed := me.must("list_machines", nil)
	for _, want := range []string{
		`{"machine":"` + a.id + `","name":"a","you":true,"connected":true,"allowed":true}`,
		`{"machine":"` + b.id + `","name":"b","connected":true,"allowed":false}`,
	} {
		if !strings.Contains(listed, want) || strings.Contains(listed, "foreign") {
			t.Errorf("list_machines answered %s, want %s", listed, want)
		}
	}

	// The runner of the sender ended before the message went out, and the agent did not repeat it.
	a.stop()
	check(t, os.WriteFile(filepath.Join(a.state, "reports.json"), []byte(`{"me":{"waits":[{"machine":"`+b.id+`","session":"quiet","message":"never"}]}}`), 0o600))
	ada.allow(a.id, true)
	a.start()
	eventually(t, 10*time.Second, "a is connected again", func() bool { return ada.connected(a.id) })

	if text := me.must("list_machines", nil); strings.Contains(text, `"allowed":false`) {
		t.Errorf("with the permission, list_machines answered %s", text)
	}
	for tool, in := range calls {
		me.refused("no such machine", tool, on(foreign.id, in))
	}

	text := me.must("start_session", on(b.id, args{"folder": "~", "message": "work", "title": "Fix the parser"}))
	var started struct{ Session, Machine string }
	check(t, json.Unmarshal([]byte(text), &started))
	equal(t, started.Machine, b.id)
	id := started.Session
	a.reported("me", id, "has finished", `the session "Fix the parser"`)
	equal(t, b.has(id, `machine="`+a.id+`"`, `session="me"`), 1)
	equal(t, a.has("me", `machine="`+b.id+`"`, `session="`+id+`"`), 1)
	sessions := me.must("list_sessions", on(b.id, args{}))
	if !strings.Contains(sessions, `"startedBy":"me","startedByMachine":"`+a.id+`"`) || strings.Contains(sessions, `"you"`) {
		t.Errorf("list_sessions answered %s", sessions)
	}
	if text := me.must("list_sessions", on(a.id, args{})); !strings.Contains(text, `"you":true`) || strings.Contains(text, `"session":"`+id) {
		t.Errorf("list_sessions with the agent's own machine answered %s", text)
	}
	if text := me.must("read_session", on(b.id, args{"session": id})); !strings.Contains(text, "Session me on the machine "+a.id) || !strings.HasSuffix(text, "Worked.") {
		t.Errorf("read_session answered %s", text)
	}

	// The session with the agent's own ID is another one there. The person started it.
	me.must("send_message", on(b.id, args{"session": "me", "message": "ask"}))
	a.reported("me", "me", "Delete it?")
	me.refused("the person started this session", "stop_run", on(b.id, args{"session": "me"}))
	me.refused("your own session", "send_message", on(a.id, args{"session": "me", "message": "hi"}))
	// The question stays while the session has no host, and so does the wait for the end.
	l := ada.lines(b.id)
	l.ask("close", "me", "")
	time.Sleep(2 * time.Second)
	equal(t, a.has("me", aboutMessages, "(me on the machine "), 1)
	l.ask("open", "me", "")
	l.conn.Close()
	b.abort(ada, "me")
	a.reported("me", "me", "was stopped")

	// The agent's own stops cause no report, and a start that fails leaves nothing.
	me.must("send_message", on(b.id, args{"session": id, "message": "long"}))
	me.must("stop_run", on(b.id, args{"session": id}))
	me.must("send_message", on(b.id, args{"session": id, "message": "long"}))
	me.must("close_session", on(b.id, args{"session": id}))
	me.refused("this session is closed", "send_message", on(b.id, args{"session": id, "message": "hi"}))
	me.refused("not in the list", "send_message", on(b.id, args{"session": "none", "message": "hi"}))
	me.refused("there is no model", "start_session", on(b.id, args{"folder": "~", "message": "x", "model": "no/model"}))
	equal(t, strings.Count(me.must("list_sessions", on(b.id, args{})), "\n"), 2)
	me.refused("the person started this session", "archive_session", on(b.id, args{"session": "me"}))
	equal(t, me.must("archive_session", on(b.id, args{"session": id})), "The session is archived.")
	equal(t, strings.Count(me.must("list_sessions", on(b.id, args{})), "\n"), 1)
	a.reported("me", "quiet", "did not reach the agent")
	a.settled()
	equal(t, a.has("me", aboutMessages), 4)

	// The other one can only answer with a permission of its own.
	theirs := b.agent("me")
	answer := on(a.id, args{"session": "me", "message": "the result"})
	theirs.refused("does not allow this machine", "send_message", answer)
	ada.allow(b.id, true)
	theirs.must("send_message", answer)
	eventually(t, 10*time.Second, "the answer comes", func() bool { return a.has("me", "the result") == 1 })
	b.settled()

	// The other runner takes the asker's machine from the server, whatever a request says.
	conn, err := s.dial("/api/runner/machines/"+b.id+"/connect", a.key())
	check(t, err)
	l = newLines(t, conn)
	l.ask("start", "posing", `,"folder":"~","by":{"machine":"","session":"me"}`)
	l.ask("start", "posing2", `,"folder":"~","by":{"machine":"`+foreign.id+`","session":"me"}`)
	sessions = me.must("list_sessions", on(b.id, args{}))
	equal(t, strings.Count(sessions, `"startedBy":"me","startedByMachine":"`+a.id+`"`), 2)
	l.send(`{"rec":{"t":"req","id":"on","op":"connect_machine","machine":"` + a.id + `"}}`)
	l.until(`"id":"on"`, `"ok":false`)
	conn.Close()

	eventually(t, 5*time.Second, "no connection between the machines stays once no session waits", func() bool {
		reached, left := 0, 0
		for line := range strings.Lines(s.log.String()) {
			if strings.Contains(line, " to others") {
				reached += strings.Count(line, "machine reached")
				left += strings.Count(line, "machine left")
			}
		}
		return reached > 0 && reached == left
	})
}

func TestReportsEndWithThePermission(t *testing.T) {
	s := newServer(t, "ada")
	ada := s.signIn("ada", "Mac")
	a, b := ada.newBox("a"), ada.newBox("b")
	a.open(ada, "me")
	b.open(ada, "one", "two")
	me := a.agent("me")
	ada.allow(a.id, true)
	me.must("send_message", args{"machine": b.id, "session": "one", "message": "ask"})
	a.reported("me", "one", "Delete it?")
	l := ada.lines(a.id)
	ada.allow(a.id, false)
	a.reported("me", "one", "not known what became of it", "does not allow this machine")
	a.settled()
	equal(t, a.has("me", aboutMessages), 2)
	l.ask("detach", "me", "") // the person's own connection goes on

	ada.allow(a.id, true)
	me.must("send_message", args{"machine": b.id, "session": "two", "message": "long"})
	equal(t, ada.call("DELETE", "/api/machines/"+b.id).StatusCode, http.StatusNoContent)
	a.reported("me", "two", "not known what became of it", "does not know that machine")
	a.settled()
	equal(t, a.has("me", aboutMessages), 3)
}

// cut is a way in which the sender loses the other machine, and what brings it back.
type cut struct {
	name      string
	cut, mend func()
}

func cuts(s *testServer, a, b *box) []cut {
	return []cut{
		{"the server ends", s.stop, s.start},
		{"the sender's runner ends", a.stop, a.start},
		{"the other runner ends", b.stop, b.start},
		{"the sender's network is cut", a.network.cut, a.network.mend},
		{"the other network is cut", b.network.cut, b.network.mend},
	}
}

// Each question and each end is reported once, whatever was cut before the report or while the run went on.
func TestReportsAfterACut(t *testing.T) {
	for i, way := range cuts(&testServer{}, &box{realRunner: &realRunner{}, network: &network{}}, &box{realRunner: &realRunner{}, network: &network{}}) {
		t.Run(way.name, func(t *testing.T) {
			s := newServer(t, "ada")
			ada := s.signIn("ada", "Mac")
			a, b := ada.newBox("a"), ada.newBox("b")
			a.open(ada, "me")
			b.open(ada, "works", "asks", "done", "removed")
			ada.allow(a.id, true)
			me := a.agent("me")
			send := func(session, text string) {
				t.Helper()
				me.must("send_message", args{"machine": b.id, "session": session, "message": text})
			}
			way := cuts(s, a, b)[i]

			send("done", "hello")
			a.reported("me", "done", "has finished")
			send("asks", "ask")
			a.reported("me", "asks", "Delete it?")
			send("removed", "long")
			send("works", "work")
			way.cut()
			time.Sleep(2500 * time.Millisecond) // the run ends meanwhile
			way.mend()
			a.reported("me", "works", "has finished")
			eventually(t, 20*time.Second, "both are connected again", func() bool { return ada.connected(a.id) && ada.connected(b.id) })
			l := ada.lines(b.id)
			l.ask("remove", "removed", "")
			a.reported("me", "removed", "was stopped", "The session was removed")
			b.abort(ada, "asks")
			a.reported("me", "asks", "was stopped")
			a.settled()
			equal(t, a.has("me", aboutMessages), 5)
		})
	}
}

// An agent sends messages to sessions on another machine, while all that lies between them ends at random times.
func TestRandomReportsBetweenMachines(t *testing.T) {
	s := newServer(t, "ada")
	ada := s.signIn("ada", "Mac")
	a, b := ada.newBox("a"), ada.newBox("b")
	a.open(ada, "me")
	sessions := []string{"one", "two", "three"}
	b.open(ada, sessions...)
	ada.allow(a.id, true)
	me := a.agent("me")
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	pauses := make([]time.Duration, 20)
	for i := range pauses {
		pauses[i] = time.Duration(random.IntN(1500)) * time.Millisecond
	}

	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for i, pause := range pauses {
			in := args{"machine": b.id, "session": sessions[i%3], "message": fmt.Sprintf("%s m%d.", []string{"hello", "work"}[i%2], i)}
			// An agent calls again after an error, as the tool tells it to.
			for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
				text, failed := me.call("send_message", in)
				if !failed {
					break
				}
				if time.Now().After(end) {
					t.Errorf("m%d does not go out: %s", i, text)
					return
				}
			}
			time.Sleep(pause)
		}
	}()
	ways := cuts(s, a, b)
	for done := false; !done; {
		way := ways[random.IntN(len(ways))]
		t.Log(way.name)
		way.cut()
		time.Sleep(time.Duration(random.IntN(1500)) * time.Millisecond)
		way.mend()
		select {
		case <-sent:
			done = true
		case <-time.After(time.Duration(1000+random.IntN(3000)) * time.Millisecond):
		}
	}
	a.settled()
	got := 0
	for _, session := range sessions {
		for _, text := range b.texts(session) {
			got += strings.Count(text, ".\n</hc>")
		}
	}
	equal(t, got, len(pauses))
	equal(t, a.has("me", aboutMessages, "has finished"), len(pauses))
	equal(t, a.has("me", aboutMessages), len(pauses))
}
