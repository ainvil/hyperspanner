package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// What the programs of plugins do with sessions and machines.

// managing is the code of a part whose function "do" calls any function of `hyperspanner/program`.
const managing = `import * as program from "hyperspanner/program";
export default () => program.addFunction("do", (name: string, ...args: unknown[]) => (program as any)[name](...args));`

func managingPlugin() map[string]string {
	return map[string]string{
		"plugin.json": `{"name": "Triage", "api": 2, "server": "server.ts", "machine": "machine.ts"}`,
		"server.ts":   managing,
		"machine.ts":  managing,
	}
}

// manager has one of the parts manage sessions.
type manager struct {
	t    *testing.T
	call func(args string) string
}

func (a testApp) onServer(p Plugin) manager {
	return manager{a.s.t, func(args string) string { return a.callsPart(p, "do", args) }}
}

func (a testApp) onMachine(p Plugin, machine string) manager {
	return manager{a.s.t, func(args string) string { return a.callsOn(p, machine, "do", args) }}
}

// try decodes the answer into value, which can be nil, and returns the error.
func (m manager) try(value any, function string, in ...any) string {
	m.t.Helper()
	b, err := json.Marshal(append([]any{function}, in...))
	check(m.t, err)
	text := m.call(string(b))
	var got struct {
		Value json.RawMessage
		Error string
	}
	if json.Unmarshal([]byte(text), &got) != nil {
		return text // the code of a refusal
	}
	if got.Error == "" && value != nil {
		check(m.t, json.Unmarshal(got.Value, value))
	}
	return got.Error
}

func (m manager) must(value any, function string, in ...any) {
	m.t.Helper()
	if problem := m.try(value, function, in...); problem != "" {
		m.t.Fatalf("%s %v: %s", function, in, problem)
	}
}

func (m manager) refused(want, function string, in ...any) {
	m.t.Helper()
	if problem := m.try(nil, function, in...); !strings.Contains(problem, want) {
		m.t.Errorf("%s %v: the error is %q, want %q", function, in, problem, want)
	}
}

type managedSession struct {
	ID, Machine, Folder, Title, Phase, StartedBy, StartedByPlugin string
	Open, Running, Asks                                           bool
}

func (m manager) sessions(in ...any) (ids []string, byID map[string]managedSession) {
	m.t.Helper()
	var list []managedSession
	m.must(&list, "listSessions", in...)
	byID = map[string]managedSession{}
	for _, s := range list {
		ids = append(ids, s.ID)
		byID[s.ID] = s
	}
	slices.Sort(ids)
	return ids, byID
}

type readConversation struct {
	Title, Phase, Question string
	HasOlder               bool
	Items                  []struct{ ID, Kind, Text, From, FromPlugin, FromSessionID string }
}

// answered waits until the agent has said this at the end, and returns the conversation.
func (m manager) answered(session, text string) (c readConversation) {
	m.t.Helper()
	eventually(m.t, 30*time.Second, "the session has the answer "+text, func() bool {
		c = readConversation{}
		m.must(&c, "readSession", session)
		return len(c.Items) > 0 && c.Items[len(c.Items)-1].Kind == "assistant" && c.Items[len(c.Items)-1].Text == text && c.Phase == "idle"
	})
	return c
}

func (a testApp) newManaging(author *testRunner) Plugin {
	a.s.t.Helper()
	list := a.followPlugins()
	p := a.link(author.id, "/triage")
	author.saves(p, managingPlugin())
	equal(a.s.t, a.allowServer(p).StatusCode, http.StatusNoContent)
	equal(a.s.t, a.allowMachine(p).StatusCode, http.StatusNoContent)
	serverPart(a.s.t, list, p.ID, wire.ProgramRuns)
	return p
}

func TestServerPartManagesSessions(t *testing.T) {
	s, app, f := newBackendServer(t)
	author := app.addMachine("author").join().connect()
	host := newPluginHost(s, s.pluginHostToken("ada"))
	p := app.newManaging(author)
	m := app.onServer(p)
	awake, sleeper := app.newBox("awake"), app.newSleeper(f, "sleeper")
	awake.open(app, "mine")
	sleeper.open(app, "asks")
	sleeper.says(app, "asks", "ask me")
	mine, asks := awake.id+"/mine", sleeper.id+"/asks"
	eventually(t, 20*time.Second, "the server knows of the question", func() bool { _, all := m.sessions(); return all[asks].Asks })
	sleeper.sleeps()
	stops, starts := sleeper.stops(), f.count("calls", "start "+sleeper.id)

	// The lists have the machine that sleeps, and do not wake it.
	ids, all := m.sessions()
	want := []string{mine, asks}
	slices.Sort(want)
	equal(t, fmt.Sprint(ids), fmt.Sprint(want))
	got := all[asks]
	equal(t, fmt.Sprint(got.Machine, got.Title, got.Asks, got.Open, all[mine].Asks, all[mine].Running), fmt.Sprint(sleeper.id, "ask me", true, true, false, true))
	equal(t, strings.HasPrefix(got.Folder, "/"), true)
	ids, _ = m.sessions(args{"machine": sleeper.id})
	equal(t, fmt.Sprint(ids), fmt.Sprint([]string{asks}))
	m.refused("no such machine", "listSessions", args{"machine": "none"})
	var machines []struct {
		Name                    string
		Connected, Asleep, Self bool
	}
	m.must(&machines, "listMachines")
	equal(t, fmt.Sprint(machines), "[{author true false false} {awake true false false} {sleeper false true false}]")
	m.refused("asleep", "readSession", asks)
	f.rounds(3)
	equal(t, *app.machine(sleeper.id).Wanted, stateStopped)
	equal(t, f.count("calls", "start "+sleeper.id), starts)

	// It starts a session, and reads the answer.
	var started string
	m.must(&started, "startSession", args{"machine": awake.id, "folder": "~", "title": "Nightly check", "message": "look at the logs"})
	c := m.answered(started, "ok")
	equal(t, c.Title, "Nightly check")
	equal(t, c.HasOlder, false)
	equal(t, c.Items[0].Text, "look at the logs")
	equal(t, c.Items[0].FromPlugin, p.ID)
	eventually(t, 10*time.Second, "the list has who started it", func() bool {
		_, all = m.sessions()
		return all[started].StartedByPlugin == p.ID && all[started].Title == "Nightly check"
	})
	_, id, _ := strings.Cut(started, "/")
	equal(t, awake.has(id, `<hc from="triage" plugin="triage" note="Sent by a plugin of the user, not by the user.">`), 1)

	// It also writes to a session of the person, and stops its run.
	m.must(nil, "sendMessage", mine, "long")
	eventually(t, 10*time.Second, "the agent works", func() bool { _, all := m.sessions(); return all[mine].Phase == "working" })
	m.must(nil, "sendMessage", mine, "after that", args{"afterRun": true})
	m.must(nil, "stopRun", mine)
	eventually(t, 20*time.Second, "the run has ended", func() bool { _, all := m.sessions(); return all[mine].Phase == "idle" })
	m.must(&c, "readSession", mine)
	var before readConversation
	m.must(&before, "readSession", mine, args{"before": c.Items[1].ID})
	equal(t, len(before.Items), 1)
	equal(t, before.Items[0].ID, c.Items[0].ID)

	// Only now does the machine wake up, and its chat host asks again.
	eventually(t, 50*time.Second, "the question", func() bool {
		c = readConversation{}
		m.must(&c, "readSession", asks, args{"wake": true})
		return c.Question == "Delete it?"
	})
	equal(t, sleeper.stops(), stops)

	m.must(nil, "archiveSession", started)
	eventually(t, 10*time.Second, "it is archived", func() bool { ids, _ := m.sessions(); return !slices.Contains(ids, started) })

	// What cannot work says why, and leaves no session behind.
	m.refused("too old", "startSession", args{"machine": author.id, "folder": "~", "message": "x"})
	m.refused("no such machine", "startSession", args{"machine": "none", "folder": "~", "message": "x"})
	m.refused("is missing", "startSession", args{"machine": awake.id, "folder": "~", "message": " "})
	m.refused("does-not-exist", "startSession", args{"machine": awake.id, "folder": "~/does-not-exist", "message": "x"})
	m.refused("none/none", "startSession", args{"machine": awake.id, "folder": "~", "message": "x", "model": "none/none"})
	m.refused("Only the person", "startSession", args{"machine": awake.id, "folder": "~", "message": "/compact"})
	m.refused("Only the person", "sendMessage", mine, "/compact")
	m.refused("is not the ID", "readSession", "mine")
	time.Sleep(1500 * time.Millisecond) // longer than it takes until the server has the list
	ids, _ = m.sessions()
	equal(t, fmt.Sprint(ids), fmt.Sprint(want))

	// The key of the plugin host opens only what a plugin may do, and only in its name.
	conn, err := s.dial("/api/plugin-host/machines/"+awake.id+"/connect", host.pluginKey())
	check(t, err)
	l := newLines(t, conn)
	defer conn.Close()
	for i, request := range []string{
		`"op":"attach","session":"mine"`,
		`"op":"attach","session":"mine","by":{"plugin":"triage"}`,
		`"op":"hold","by":{"plugin":"triage"}`,
		`"op":"find_loss","by":{"plugin":"triage"}`,
		`"op":"start","session":"new","folder":"~","by":{"plugin":"triage"}`,
		`"op":"send_message","session":"mine","message":"a","text":"x"`,
		`"op":"send_message","session":"mine","message":"a","text":"x","by":{"session":"mine"}`,
		`"op":"send_message","session":"mine","message":"a","text":"x","by":{"plugin":"../x"}`,
	} {
		l.send(fmt.Sprintf(`{"rec":{"t":"req","id":"r%d",%s}}`, i, request))
		l.until(fmt.Sprintf(`"id":"r%d"`, i), `"ok":false`)
	}
	_, err = s.dial("/api/plugin-host/machines/"+awake.id+"/connect", awake.key())
	equal(t, refusedWith(err), "unknown_key")
}

func TestMachinePartManagesSessions(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	newPluginHost(s, s.pluginHostToken("ada"))
	p := app.newManaging(author)
	one, two := app.newBox("one"), app.newBox("two")
	one.open(app, "a")
	two.open(app, "b")
	a, b := one.id+"/a", two.id+"/b"
	eventually(t, 10*time.Second, "the server has both lists", func() bool { ids, _ := app.onServer(p).sessions(); return len(ids) == 2 })

	m := app.onMachine(p, one.id)
	works := func(machine string) {
		t.Helper()
		var started string
		m.must(&started, "startSession", args{"machine": machine, "folder": "~", "message": "hello"})
		equal(t, m.answered(started, "ok").Items[0].FromPlugin, p.ID)
		m.must(nil, "sendMessage", started, "more")
		m.must(nil, "archiveSession", started)
	}
	elsewhere := func() {
		t.Helper()
		ids, _ := m.sessions()
		equal(t, fmt.Sprint(ids), fmt.Sprint([]string{a}))
		for function, in := range map[string][]any{
			"listSessions":   {args{"machine": two.id}},
			"startSession":   {args{"machine": two.id, "folder": "~", "message": "hello"}},
			"readSession":    {b},
			"sendMessage":    {b, "hello"},
			"stopRun":        {b},
			"archiveSession": {b},
		} {
			m.refused("does not allow this machine", function, in...)
		}
		equal(t, len(two.texts("b")), 0)
	}
	works(one.id)
	eventually(t, 10*time.Second, "the archived one has gone", func() bool { ids, _ := m.sessions(); return len(ids) == 1 })
	elsewhere()

	app.allow(one.id, true)
	ids, _ := m.sessions()
	want := []string{a, b}
	slices.Sort(want)
	equal(t, fmt.Sprint(ids), fmt.Sprint(want))
	works(two.id)
	app.allow(one.id, false)
	elsewhere()
}

func TestLimitsOfAPlugin(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	newPluginHost(s, s.pluginHostToken("ada"))
	p := app.newManaging(author)
	b := app.newBox("box")
	b.open(app, "mine")
	m := app.onServer(p)

	start := args{"machine": b.id, "folder": "~", "message": "hello"}
	var last string
	for range 8 {
		m.must(&last, "startSession", start)
	}
	m.refused("8 sessions that this plugin started are open", "startSession", start)
	// The limit is not that of the agents.
	b.local(`"op":"start","session":"child","folder":"~","by":{"machine":"","session":"mine"}`)
	m.must(nil, "archiveSession", last)
	m.must(&last, "startSession", start)

	// One that goes on for ever is stopped too, also if it ends what it has started.
	again := `"op":"send_message","session":"mine","message":"again","text":"long","by":{"plugin":"` + p.ID + `"}`
	b.local(again)
	sent, problem := 0, ""
	for ; sent < 200 && problem == ""; sent++ {
		problem = m.try(nil, "sendMessage", b.id+"/mine", "long")
	}
	if !strings.Contains(problem, "100 times within an hour") || sent > 100-9 {
		t.Errorf("after %d messages, the error is %q", sent, problem)
	}
	b.local(again) // a repeat of a message that has arrived
	m.must(nil, "archiveSession", last)
	m.refused("100 times within an hour", "startSession", start)
	// The person goes on.
	b.open(app, "another")
	m.must(nil, "stopRun", b.id+"/mine")
}

// The guide's example starts a session each morning at seven. Here, it does so at once.
func TestGuideStartsSession(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	newPluginHost(s, s.pluginHostToken("ada"))
	box := app.newBox("devbox")
	code := guideExample(t, "import { addFunction, listMachines, type Program, readSession, startSession, store }")
	for old, now := range map[string]string{
		"now.getHours() === 7 && now.getMinutes() === 0": "true",
		"setInterval(":    "setTimeout(",
		"60_000":          "0",
		"10_000":          "100",
		"~/projects/shop": "~",
	} {
		if !strings.Contains(code, old) {
			t.Fatalf("the example has no %q", old)
		}
		code = strings.ReplaceAll(code, old, now)
	}
	eventually(t, 10*time.Second, "the box is connected", func() bool { return app.machine(box.id).Connected })
	p := app.installs(author, "/guide", withServer("Guide", code))
	eventually(t, 30*time.Second, "the example has the answer", func() bool { return app.callsPart(p, "result", "[]") == `{"value":"ok"}` })
}
