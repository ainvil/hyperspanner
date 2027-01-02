package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// TestSessionEvents has random things happen to sessions, with any number of them between two lists, and counts the events.
func TestSessionEvents(t *testing.T) {
	type runs struct{ Finished, Failed, Questions int }
	type session struct {
		ID   string `json:"id"`
		Runs *runs  `json:"runs,omitempty"`
		old  bool   // its chat host does not count
	}
	newIn := func(before, after []byte) []event {
		events, err := sessionEvents("m", before, after)
		check(t, err)
		return events
	}
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		var open, archived []*session // the archived ones with the last one first
		pause := 0                    // how many were archived since the last list
		want, got := map[string]int{}, map[string]int{}
		listed := map[string]bool{} // those that the server knew as open
		list := func() []byte {
			room := len(archived)
			if r.IntN(4) == 0 { // the list got too long, and the runner has left out old ones
				room = min(room, pause+3+r.IntN(5))
			}
			b, err := json.Marshal(map[string]any{"sessions": append([]*session{}, open...), "archived": append([]*session{}, archived[:room]...)})
			check(t, err)
			for _, s := range open {
				listed[s.ID] = true
			}
			return b
		}
		before, n, log := list(), 0, []string{}
		for range 60 {
			pause = 0
			for range r.IntN(8) {
				what := r.IntN(8)
				if what > 1 && len(open) == 0 {
					continue
				}
				switch what {
				case 0:
					n++
					s := &session{ID: fmt.Sprint(n), Runs: &runs{}, old: r.IntN(5) == 0}
					if s.old {
						s.Runs = nil
					}
					open = append(open, s)
					want[sessionStarted+s.ID]++
					log = append(log, "start "+s.ID)
				case 1: // only one that the last list had as archived, since a restart takes its time
					if len(archived) > 0 && pause == 0 {
						open, archived = append(open, archived[0]), archived[1:]
						log = append(log, "restore "+open[len(open)-1].ID)
						b := list()
						for _, e := range newIn(before, b) {
							got[e.Type+e.Session.ID]++
						}
						before = b
					}
				case 2:
					i := r.IntN(len(open))
					s := open[i]
					open = slices.Delete(slices.Clone(open), i, i+1)
					at := 0 // by when its archiving began, which can take longer than that of another one
					if listed[s.ID] {
						at = r.IntN(min(len(archived), 3) + 1)
					}
					archived = slices.Insert(slices.Clone(archived), at, s)
					pause++
					want[sessionArchived+s.ID]++
					log = append(log, "archive "+s.ID)
				default:
					s := open[r.IntN(len(open))]
					if s.old {
						continue
					}
					kind, count := sessionFinished, &s.Runs.Finished
					if what == 3 {
						kind, count = sessionFailed, &s.Runs.Failed
					} else if what == 4 {
						kind, count = sessionAsks, &s.Runs.Questions
					}
					*count++
					want[kind+s.ID]++
					log = append(log, kind+" "+s.ID)
				}
			}
			for range 1 + r.IntN(2) { // also the same list twice
				b := list()
				for _, e := range newIn(before, b) {
					equal(t, e.On, "m")
					got[e.Type+e.Session.ID]++
				}
				before = b
			}
		}
		if !maps.Equal(got, want) {
			t.Fatalf("seed %d: after %q\nthe events are %v\nwant           %v", seed, log, got, want)
		}
	}
}

func TestSessionEventsWithoutCounts(t *testing.T) {
	lists := func(before, after string) string {
		var b []byte
		if before != "" {
			b = []byte(before)
		}
		var kinds []string
		events, err := sessionEvents("m", b, []byte(after))
		check(t, err)
		for _, e := range events {
			kinds = append(kinds, e.Type)
		}
		return strings.Join(kinds, " ")
	}
	with := func(runs string) string { return `{"sessions":[{"id":"a"` + runs + `}],"archived":[]}` }
	five := `,"runs":{"finished":5,"failed":0,"questions":0}`
	equal(t, lists("", with(five)), "")       // the first list of a machine
	equal(t, lists(with(""), with(five)), "") // the chat host is new
	equal(t, lists(with(five), with("")), "")
	equal(t, lists(with(five), with(`,"runs":{"finished":1,"failed":0,"questions":0}`)), "")
	equal(t, strings.Count(lists(with(five), with(`,"runs":{"finished":1000000000,"failed":0,"questions":0}`)), "finished"), maxRepeats)
	const worktrees = `"worktrees":[{"checkout":"/a","path":"/b","branch":"c"}]`
	events, err := sessionEvents("m", []byte(`{"sessions":[],"archived":[]}`), []byte(with(","+worktrees)))
	check(t, err)
	said, err := json.Marshal(events[0].Session)
	check(t, err)
	equal(t, strings.Contains(string(said), worktrees), true)
	if _, err := sessionEvents("m", []byte(`{"sessions":[{"id":"a"}],"archived":[]}`), []byte(`{"sessions":[{"id":1}],"archived":[]}`)); err == nil {
		t.Error("nobody hears of a list that the server cannot read")
	}
}

const ears = `import { addFunction, listMachines, listSessions, onEvent, type PluginEvent } from "hyperspanner/program";
const heard: PluginEvent[] = [];
export default () => {
	onEvent(() => { throw new Error("a broken listener"); });
	onEvent((event) => { heard.push(event); });
	addFunction("heard", () => heard);
	addFunction("sessions", () => listSessions());
};`

type heardEvent struct {
	Type    string
	Session *struct{ ID, Machine, Title string }
	Machine *struct {
		ID, Name          string
		Connected, Asleep bool
	}
}

// listener compares the events that a server part has heard with those that a test expects.
type listener struct {
	app   testApp
	p     Plugin
	names map[string]string // of the machines
	want  []string
}

func (l *listener) heard() (events []string) {
	l.app.s.t.Helper()
	var got struct{ Value []heardEvent }
	if json.Unmarshal([]byte(l.app.callsPart(l.p, "heard", "[]")), &got) != nil {
		return []string{"no answer"}
	}
	for _, e := range got.Value {
		switch {
		case e.Session != nil:
			machine, id, _ := strings.Cut(e.Session.ID, "/")
			equal(l.app.s.t, e.Session.Machine, machine)
			events = append(events, fmt.Sprintf("%s %s/%s", e.Type, l.names[machine], id))
		case e.Machine != nil:
			events = append(events, e.Type+" "+e.Machine.Name)
		default:
			events = append(events, e.Type)
		}
	}
	return events
}

// hears waits until the server part has heard these events after those before, in any order, and no other ones.
func (l *listener) hears(events ...string) {
	t := l.app.s.t
	t.Helper()
	l.want = append(l.want, events...)
	slices.Sort(l.want)
	var got []string
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		got = slices.Sorted(slices.Values(l.heard()))
		if slices.Equal(got, l.want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after %q, the server part has heard\n%q, want\n%q", events, got, l.want)
		}
	}
}

// guideExample returns the example of the guide for plugins that begins like this.
func guideExample(t *testing.T, begin string) string {
	t.Helper()
	text, err := os.ReadFile("../../../app/docs/plugins.md")
	check(t, err)
	_, rest, found := strings.Cut(string(text), "\n"+begin)
	if !found {
		t.Fatalf("the guide has no example that begins with %q", begin)
	}
	rest, _, _ = strings.Cut(rest, "```")
	return begin + rest
}

func TestEvents(t *testing.T) {
	s, app, f := newBackendServer(t)
	author := app.addMachine("author").join().connect()
	host := newPluginHost(s, s.pluginHostToken("ada"))
	list := app.followPlugins()
	p := app.installs(author, "/ears", withServer("Ears", ears))
	serverPart(t, list, p.ID, wire.ProgramRuns)
	guide := app.installs(author, "/guide", map[string]string{
		"plugin.json": guideExample(t, `{ "name": "Status page"`),
		"server.ts":   guideExample(t, "import { addFunction, listSessions, onEvent, type Program }"),
	})
	serverPart(t, list, guide.ID, wire.ProgramRuns)
	// It never reads what the plugin host tells it.
	hangs := app.installs(author, "/hangs", withServer("Hangs", `import { addFunction, onEvent } from "hyperspanner/program";
export default () => {
	onEvent(() => {});
	addFunction("hang", () => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0));
};`))
	serverPart(t, list, hangs.ID, wire.ProgramRuns)
	go app.callsPart(hangs, "hang", "[]")
	l := &listener{app: app, p: p, names: map[string]string{}}

	laptop := app.addMachine("laptop")
	for range 2 { // the second one is a repeat
		equal(t, app.call("DELETE", "/api/machines/"+laptop.id).StatusCode, http.StatusNoContent)
	}
	l.hears("machine_created laptop", "machine_deleted laptop")

	b := app.newSleeper(f, "box")
	l.names[b.id] = "box"
	l.hears("machine_created box", "machine_connected box")
	eventually(t, 10*time.Second, "the first list", func() bool { return app.sessions(b.id).StatusCode == http.StatusOK })
	check(t, os.WriteFile(filepath.Join(filepath.Dir(b.state), "scenario.json"), []byte(`{
		"default": [{"assistant": {"text": "ok"}}],
		"prompts": [
			{"match": "fail", "once": false, "steps": [{"assistant": {"text": "", "stopReason": "error", "errorMessage": "overloaded"}}]},
			{"match": "ask", "once": false, "steps": [{"dialog": {"method": "confirm", "title": "Delete it?", "timeout": 100}}, {"assistant": {"text": "ok"}}]},
			{"match": "long", "once": false, "steps": [{"assistant": {"text": "Working.", "tools": [{"name": "bash", "args": {"command": "true"}}]}}, {"tool": {"name": "bash", "output": "ok", "duration": 60000}}]}
		]}`), 0o600))
	b.open(app, "one")
	l.hears("session_started box/one")
	says := func(text string) {
		t.Helper()
		b.says(app, "one", text)
		eventually(t, 10*time.Second, "the run has ended", func() bool { return b.phase("one") == "idle" })
	}
	// Each of these runs takes far less than a second, and so does the question.
	began := time.Now()
	for _, text := range []string{"fail", "hello", "ask", "fail", "hello"} {
		says(text)
	}
	t.Logf("five runs took %v", time.Since(began))
	l.hears("session_failed box/one", "session_finished box/one", "session_asks box/one", "session_finished box/one", "session_failed box/one", "session_finished box/one")

	// A run that the person stops is no event, and one that ends with its chat host has failed.
	b.says(app, "one", "long")
	b.abort(app, "one")
	b.says(app, "one", "long")
	eventually(t, 10*time.Second, "the run", func() bool { return b.phase("one") == "working" })
	var chat struct{ Pid int }
	j, err := os.ReadFile(filepath.Join(b.state, "chats", "one.json"))
	check(t, err)
	check(t, json.Unmarshal(j, &chat))
	check(t, syscall.Kill(chat.Pid, syscall.SIGKILL))
	l.hears("session_failed box/one")
	eventually(t, 10*time.Second, "the guide's example names the session", func() bool {
		return app.callsPart(guide, "failed", "[]") == `{"value":["fail"]}`
	})
	b.local(`"op":"open","session":"one"`) // the next host has the same count
	says("hello")
	l.hears("session_finished box/one")

	b.open(app, "two")
	b.local(`"op":"archive","session":"two"`)
	l.hears("session_started box/two", "session_archived box/two")
	b.local(`"op":"restore","session":"two"`)

	b.sleeps()
	l.hears("machine_sleeps box")
	app.must(b.id, "start")
	eventually(t, 30*time.Second, "the box is connected", func() bool { return app.connected(b.id) })
	l.hears("machine_connected box")

	// The runner goes on while the server is away, and comes back to the next one.
	s.stop()
	s.start()
	eventually(t, 30*time.Second, "the box is connected", func() bool { return app.connected(b.id) })
	l.hears("events_missed")
	b.local(`"op":"open","session":"one"`)
	says("hello")
	l.hears("session_finished box/one")

	// The next plugin host hears only what happens from then on.
	host.stop()
	says("fail")
	eventually(t, 10*time.Second, "the server has the list", func() bool { return strings.Contains(app.sessions(b.id).body, `"failed":4`) })
	host.start()
	l.want = nil
	l.hears()
	says("hello")
	l.hears("session_finished box/one")

	app.deletes(b.id, "")
	app.deletes(b.id, app.asks(b.id).ID) // the conversation of the first session goes
	app.deleted(f, b.id)
	l.hears("session_archived box/one", "session_archived box/two", "machine_deleted box")
	time.Sleep(2 * listWait)
	l.hears()
	equal(t, strings.Contains(app.serverLog(p), "a broken listener"), true)
	if strings.Contains(s.log.String(), "hello") {
		t.Error("the server's log has the title of a session")
	}
}
