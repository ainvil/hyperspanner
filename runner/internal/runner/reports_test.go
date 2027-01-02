package runner

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// newReportService starts a runner whose fake pi does what the first word of a message says.
func newReportService(t *testing.T) *service {
	t.Helper()
	s := newService(t)
	say := func(text string) any { return map[string]any{"assistant": map[string]any{"text": text}} }
	tool := func(ms int) []any {
		return []any{
			map[string]any{"assistant": map[string]any{"text": "Working.", "tools": []any{map[string]any{"name": "bash", "args": map[string]any{"command": "true"}}}}},
			map[string]any{"tool": map[string]any{"name": "bash", "output": "ok", "duration": ms}},
			say("Worked."),
		}
	}
	scenario, _ := json.Marshal(map[string]any{
		"default": []any{say("ok")},
		"prompts": []any{
			map[string]any{"match": `>\n(- )?(The run with|In the run with|Your message)`, "once": false, "steps": []any{say("I see.")}},
			map[string]any{"match": ">\nwork", "once": false, "steps": tool(1500)},
			map[string]any{"match": ">\nlong", "once": false, "steps": tool(60000)},
			map[string]any{"match": "^busy", "once": false, "steps": tool(4000)},
			map[string]any{"match": ">\nfail", "once": false, "steps": []any{map[string]any{"assistant": map[string]any{"text": "", "stopReason": "error", "errorMessage": "overloaded"}}}},
			map[string]any{"match": ">\nask", "once": false, "steps": []any{map[string]any{"dialog": map[string]any{"id": "q1", "method": "confirm", "title": "Delete it?"}}, say("Asked.")}},
		},
	})
	write(t, filepath.Join(s.home, "scenario.json"), string(scenario))
	return s
}

func (a *app) start(sessions ...string) {
	a.s.t.Helper()
	for _, session := range sessions {
		a.must("start", session, a.s.folder("project"))
	}
}

func sending(from, to, id, text string) map[string]any {
	return map[string]any{"op": "send_message", "session": to, "by": ref{Session: from}, "message": id, "text": text}
}

// tell sends a message of one session to another.
func (a *app) tell(from, to, id, text string) {
	a.s.t.Helper()
	if _, err := a.request(sending(from, to, id, text)); err != "" {
		a.s.t.Fatalf("send_message %s: %s", id, err)
	}
}

// userTexts returns the messages that pi has in the session's file. It works for a closed session too.
func (s *service) userTexts(session string) (texts []string) {
	h, _ := s.readHost(session)
	if h.SessionFile == nil {
		return nil
	}
	b, _ := os.ReadFile(*h.SessionFile)
	for line := range strings.Lines(string(b)) {
		var l struct {
			Message struct {
				Role    string
				Content json.RawMessage
			}
		}
		if json.Unmarshal([]byte(line), &l) != nil || l.Message.Role != "user" {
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

// reports returns the lines of the session's reports that are about a message.
func (s *service) reports(session, id string) (lines []string) {
	for _, text := range s.userTexts(session) {
		for line := range strings.Lines(text) {
			line = strings.TrimPrefix(strings.TrimSpace(line), "- ")
			// A title in the line can quote another report.
			start, rest, _ := strings.Cut(line, "our message ")
			about, _, _ := strings.Cut(rest, " ")
			if slices.Contains([]string{"The run with y", "In the run with y", "Y"}, start) && strings.TrimSuffix(about, ",") == id {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// reported waits until the session has exactly these reports about a message, each named by a piece of its text.
func (s *service) reported(session, id string, want ...string) {
	s.t.Helper()
	var got []string
	defer func() {
		if s.t.Failed() {
			s.t.Logf("%s has these reports about %s: %q", session, id, got)
		}
	}()
	s.eventually(fmt.Sprintf("%s has %d reports about %s", session, len(want), id), func() bool {
		got = s.reports(session, id)
		return len(got) >= len(want)
	})
	if !slices.EqualFunc(got, want, strings.Contains) {
		s.t.Errorf("%s has the reports %q about %s, want %q", session, got, id, want)
	}
}

// settled waits until no session waits for a message, and then a little longer, for reports that come twice.
func (s *service) settled() {
	s.t.Helper()
	s.eventually("no session waits for a message", func() bool {
		b, _ := os.ReadFile(s.reportsPath())
		return strings.TrimSpace(string(b)) == "{}"
	})
	time.Sleep(3 * watchInterval)
}

func (s *service) phase(session string) string {
	if h, running := s.readHost(session); running && h.Phase != nil {
		return *h.Phase
	}
	return ""
}

func (s *service) kill(what string) {
	s.t.Helper()
	kind, session, _ := strings.Cut(what, " ")
	if kind == "runner" {
		exec.Command("systemctl", "--user", "kill", "--signal=KILL", s.unit).Run()
		// Systemd takes the unit's name again only once it has removed the unit, a moment after the runner has ended.
		s.eventually("systemd has removed the runner's unit", func() bool {
			out, _ := exec.Command("systemctl", "--user", "show", "--property=LoadState", "--value", s.unit).Output()
			return strings.TrimSpace(string(out)) == "not-found"
		})
		return
	}
	h, running := s.readHost(session)
	if !running {
		s.t.Fatalf("%s does not run", session)
	}
	pid := h.Pid
	if kind == "pi" {
		// As the host starts, it also runs `pi --version`.
		s.eventually("the host of "+session+" has one pi", func() bool {
			out, _ := exec.Command("pgrep", "-P", strconv.Itoa(h.Pid), "-x", "pi").Output()
			pid, _ = strconv.Atoi(strings.TrimSpace(string(out)))
			return pid != 0
		})
	}
	syscall.Kill(pid, syscall.SIGKILL)
	s.eventually(what+" has ended", func() bool { return !s.inScope(pid, session) })
}

func TestReports(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b")
	a.attach("a")
	a.attach("b")

	a.tell("a", "b", "m1", "work")
	a.tell("a", "b", "m1", "work") // a repeat
	s.reported("a", "m1", "has finished")
	a.tell("a", "b", "m1", "work") // one after the report
	a.tell("a", "b", "m2", "fail")
	s.reported("a", "m2", "has failed")
	a.tell("a", "b", "m3", "ask")
	s.reported("a", "m3", "Delete it?")
	a.toHost("b", map[string]any{"t": "req", "id": "x", "op": "abort"})
	s.reported("a", "m3", "Delete it?", "was stopped")

	// The report about the report's run would come now.
	a.prompt("b", "from the person")
	quiet := sending("a", "b", "m4", "hello")
	quiet["report"] = false
	if _, err := a.request(quiet); err != "" {
		t.Fatal(err)
	}
	s.settled()
	for id, want := range map[string]int{"m1": 1, "m2": 1, "m3": 2, "m4": 0} {
		if got := s.reports("a", id); len(got) != want {
			t.Errorf("%s has the reports %q", id, got)
		}
	}
	if texts := s.userTexts("a"); len(texts) != 4 {
		t.Errorf("a got %q", texts)
	}
	if texts := s.userTexts("b"); len(texts) != 5 {
		t.Errorf("b got %q", texts)
	}
	if text := s.userTexts("a")[0]; !strings.Contains(text, `session="b"`) {
		t.Errorf("the report does not name its session: %q", text)
	}
}

// The runner, a host or pi ends at one of four steps, and each question and each end is still reported once.
// The exception is a host that is killed before it has noted that pi took a message, so the test waits for that.
func TestReportsAfterAnEnd(t *testing.T) {
	type test struct{ step, victim string }
	tests := []test{}
	for _, victim := range []string{"runner", "host a", "pi a", "host b", "pi b"} {
		for _, step := range []string{"the run goes on", "a question is open", "the report waits", "the report has come"} {
			tests = append(tests, test{step, victim})
		}
	}
	for _, test := range tests {
		t.Run(test.victim+" ends while "+test.step, func(t *testing.T) {
			s := newReportService(t)
			a := s.connect()
			a.start("a", "b")
			text, want := "work", []string{"has finished"}
			if strings.HasSuffix(test.victim, " b") {
				want = []string{"has failed"}
			}
			switch test.step {
			case "a question is open":
				text, want = "ask", []string{"Delete it?", "was stopped"}
			case "the report waits":
				a.attach("a")
				a.prompt("a", "busy")
				s.eventually("a is busy", func() bool { return s.phase("a") == "working" })
				want = []string{"has finished"}
			case "the report has come":
				want = []string{"has finished"}
			}
			a.tell("a", "b", "m1", text)
			switch test.step {
			case "a question is open":
				s.reported("a", "m1", "Delete it?")
			case "the report waits":
				s.eventually("the report is in a's queue", func() bool {
					b, _ := os.ReadFile(filepath.Join(s.StateDir, "messages", "a.jsonl"))
					return strings.Contains(string(b), `"id":"report-`)
				})
			case "the report has come":
				s.reported("a", "m1", "has finished")
			}
			if test.step == "the run goes on" {
				s.eventually("b's pi has the message", func() bool {
					b, _ := os.ReadFile(filepath.Join(s.StateDir, "messages", "b.jsonl"))
					return strings.Contains(string(b), `"taken":true`)
				})
			}
			if test.step == "a question is open" || test.step == "the report has come" {
				// A host that is killed before it writes this down has the report sent again (host/docs/protocol.md).
				s.eventually("a's host has noted that pi has the report", func() bool {
					b, _ := os.ReadFile(filepath.Join(s.StateDir, "messages", "a.jsonl"))
					return strings.Contains(string(b), `"taken":true`)
				})
			}
			s.kill(test.victim)
			if test.victim == "runner" {
				s.start()
				a = s.connect()
			}
			if test.victim == "host a" { // b stays without a host: the runner says what became of the message
				a.must("open", "a")
			}
			if text == "ask" { // the question stays, whoever ended
				if test.victim == "host b" {
					time.Sleep(3 * watchInterval)
					s.reported("a", "m1", "Delete it?")
					a.must("open", "b")
				}
				a.attach("b")
				a.toHost("b", map[string]any{"t": "req", "id": "x", "op": "abort"})
			}
			s.reported("a", "m1", want...)
			s.settled()
			s.reported("a", "m1", want...)
		})
	}
}

// The runner ends between two of its own steps. Its files then say how far it was.
func TestReportsGoOnFromTheFile(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b")
	a.tell("a", "b", "m1", "hello")
	s.reported("a", "m1", "has finished")
	s.settled()
	messages, _ := os.ReadFile(filepath.Join(s.StateDir, "messages", "a.jsonl"))
	_, id, _ := strings.Cut(string(messages), `"id":"`)
	id, _, _ = strings.Cut(id, `"`)
	about := []news{{Session: "b", Message: "m1", Ended: true}}
	for name, o := range map[string]outbox{
		"pi has the report, and the file does not say so yet": {
			Waits: []wait{{Session: "b", Message: "m1"}}, Sending: &report{ID: id, From: "b", Session: "b", Text: "twice", About: about}},
		"the message never went out": {Waits: []wait{{Session: "b", Message: "never"}}},
	} {
		s.kill("runner")
		b, _ := json.Marshal(map[string]outbox{"a": o})
		write(t, s.reportsPath(), string(b))
		s.start()
		if name == "the message never went out" {
			a = s.connect()
			time.Sleep(2 * watchInterval)
			a.tell("a", "b", "never", "hello") // the sender repeats it, since it got no answer
			s.reported("a", "never", "has finished")
		}
		s.settled()
		if n := len(s.reports("a", "m1")); n != 1 {
			t.Errorf("%s: %d reports", name, n)
		}
	}
	// A report that was written down and did not go out.
	a = s.connect()
	a.must("close", "a")
	a.must("open", "a")
	s.kill("runner")
	b, _ := json.Marshal(map[string]outbox{"a": {
		Waits:   []wait{{Session: "b", Message: "m1"}},
		Sending: &report{ID: "report-new", From: "b", Session: "b", Text: "The run with your message new in b has finished.", About: about}}})
	write(t, s.reportsPath(), string(b))
	s.start()
	s.reported("a", "new", "has finished")
	s.settled()
	if texts := s.userTexts("a"); len(texts) != 3 {
		t.Errorf("a got %q", texts)
	}
}

func TestReportsForAClosedSession(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b", "c")
	a.must("close", "a") // before the messages, since a report could be faster than the close
	a.tell("a", "b", "m1", "work")
	a.tell("a", "c", "m2", "ask")
	a.tell("a", "b", "m3", "work")
	s.eventually("both runs of b have ended", func() bool { return s.phase("b") == "idle" })
	s.eventually("c has asked", func() bool { h, _ := s.readHost("c"); return h.Asks })
	a.must("close", "c")
	s.kill("runner")
	s.start()
	a = s.connect()
	a.must("open", "a")
	s.reported("a", "m1", "has finished")
	s.reported("a", "m2", "Delete it?")
	s.reported("a", "m3", "has finished")
	time.Sleep(3 * watchInterval)
	if texts := s.userTexts("a"); len(texts) != 1 || !strings.Contains(texts[0], `from="2 sessions"`) {
		t.Errorf("a got %q, want one message", texts)
	}
	// The question would have been there for the session's next host.
	a.must("remove", "c")
	s.reported("a", "m2", "Delete it?", "was stopped. The session was removed.")
	s.settled()
}

// The messages of other sessions in a chat's queue outlive its host, and nobody has to open the session for them.
func TestQueueOutlivesItsHost(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b")
	queue := func(steer, followUp string) {
		t.Helper()
		a.attach("b")
		a.prompt("b", "busy")
		s.eventually("b is busy", func() bool { return s.phase("b") == "working" })
		a.tell("a", "b", steer, "hello")
		rec := sending("a", "b", followUp, "hello")
		rec["mode"] = "followUp"
		if _, err := a.request(rec); err != "" {
			t.Fatal(err)
		}
	}
	queue("steer", "follow-up")
	s.kill("host b")
	s.reported("a", "steer", "has finished")
	s.reported("a", "follow-up", "has finished")

	queue("closed-steer", "closed-follow-up")
	s.kill("runner") // which would start a host, and the session would not have any messages in its queue
	s.kill("host b")
	s.start()
	a = s.connect()
	a.must("close", "b")
	s.settled()
	a.must("open", "b")
	s.settled()
	for _, id := range []string{"closed-steer", "closed-follow-up"} {
		if got := s.reports("a", id); len(got) != 1 {
			t.Errorf("%s has the reports %q", id, got)
		}
	}
	if n := len(s.userTexts("b")); n > 6 {
		t.Errorf("pi has %d messages", n)
	}
	a.must("remove", "b")
	s.noFilesOf("b")
}

func TestReportsOnAClosedOrRemovedSession(t *testing.T) {
	s := newReportService(t)
	a, waiting := s.connect(), s.connect()
	a.start("a", "b", "c", "d")
	for _, session := range []string{"b", "c", "d"} {
		a.tell("a", session, "to-"+session, "long")
	}
	await := func(session string, seen int) string {
		return waiting.sendRequest(map[string]any{"op": "await_message", "session": session, "message": "to-" + session, "questions": seen})
	}
	onB, onC := await("b", 0), await("c", 0)
	a.must("close", "b")
	s.reported("a", "to-b", "was stopped. The session is closed.")
	a.must("remove", "c")
	s.reported("a", "to-c", "was stopped. The session was removed.")
	for id, want := range map[string]string{onB: "closed", onC: "removed"} {
		data, err := waiting.answer(id)
		if d, ok := data.(map[string]any); !ok || d["end"] != "stopped" || d["session"] != want {
			t.Errorf("await_message on a session that was %s: %v, %q", want, data, err)
		}
	}

	// The sender is closed until the runner has ended, so only its file knows about the removed session.
	a.must("close", "a")
	s.kill("host d")
	a.must("remove", "d")
	s.kill("runner")
	s.start()
	a = s.connect()
	a.must("open", "a")
	s.reported("a", "to-d", "in the session \"long\" (d) has failed. The session was removed.")
	s.settled()

	data, err := a.request(map[string]any{"op": "await_message", "session": "d", "message": "to-d"})
	if d, ok := data.(map[string]any); !ok || d["end"] != nil || d["session"] != "removed" {
		t.Errorf("await_message for a session that the last runner removed: %v, %q", data, err)
	}

	// A sender that is removed leaves nothing behind.
	a.must("open", "b")
	a.tell("a", "b", "last", "long")
	a.must("remove", "a")
	s.settled()
	s.noFilesOf("a")
}

func TestNoReportOnTheSendersOwnStop(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b", "c")
	stop := func(op, session string) {
		t.Helper()
		if _, err := a.request(map[string]any{"op": op, "session": session, "by": ref{Session: "a"}}); err != "" {
			t.Fatalf("%s: %s", op, err)
		}
	}
	a.tell("a", "b", "m1", "long")
	a.tell("c", "b", "m2", "long") // this sender did not stop it
	stop("stop_run", "b")
	s.reported("c", "m2", "did not reach")
	a.tell("a", "b", "m3", "fail") // the stop was not for this one
	s.reported("a", "m3", "has failed")
	a.tell("a", "b", "m4", "long")
	stop("close", "b")
	s.settled()
	if texts := s.userTexts("a"); len(texts) != 1 {
		t.Errorf("a got %q", texts)
	}
	if a.list()["b"].Open {
		t.Error("b is open")
	}
}

func TestAwaitMessage(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b")
	await := func(seen int) map[string]any {
		t.Helper()
		data, err := a.request(map[string]any{"op": "await_message", "session": "b", "message": "m1", "questions": seen})
		if err != "" {
			t.Fatal(err)
		}
		return data.(map[string]any)
	}
	a.tell("a", "b", "m1", "ask")
	if got := await(0); fmt.Sprint(got["questions"]) != "[Delete it?]" || got["end"] != nil || got["session"] != "open" {
		t.Errorf("after the question: %v", got)
	}
	// The question stays open without a host, and the message ends with the run that its answer starts.
	s.kill("host b")
	waiting := s.connect()
	id := waiting.sendRequest(map[string]any{"op": "await_message", "session": "b", "message": "m1", "questions": 1})
	time.Sleep(3 * watchInterval)
	a.must("open", "b")
	a.attach("b")
	a.toHost("b", map[string]any{"t": "req", "id": "x", "op": "dialog_answer", "dialog": "q1", "confirmed": true})
	data, err := waiting.answer(id)
	if got, ok := data.(map[string]any); !ok || len(got["questions"].([]any)) != 0 || got["end"] != "done" || got["session"] != "open" {
		t.Errorf("after the host's end and the answer: %v, %q", data, err)
	}
}

func TestReportAtTheLimitOfRuns(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b")
	a.tell("a", "b", "m1", "ask")
	s.reported("a", "m1", "Delete it?")
	a.must("close", "a")
	path := s.hostFilePath("a")
	b, _ := os.ReadFile(path)
	write(t, path, strings.Replace(string(b), `"runsWithoutPerson": 1`, `"runsWithoutPerson": 100`, 1))
	a.must("open", "a")
	if _, err := a.request(sending("b", "a", "x", "hello")); !strings.Contains(err, "100 runs") {
		t.Errorf("a message at the limit: %q", err)
	}
	a.attach("b")
	a.toHost("b", map[string]any{"t": "req", "id": "x", "op": "abort"}) // ends m1, which is the second report
	time.Sleep(6 * watchInterval)
	if n := len(s.reports("a", "m1")); n != 1 {
		t.Errorf("%d reports at the limit", n)
	}
	a.attach("a")
	a.prompt("a", "from the person")
	s.reported("a", "m1", "Delete it?", "was stopped")
	s.settled()
}

func TestSendMessageErrors(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("a", "b", "c")
	a.must("close", "b")
	path := s.hostFilePath("c")
	s.eventually("c is idle", func() bool { return s.phase("c") == "idle" })
	// The host would write the file again once it learns pi's version, so it stands still meanwhile.
	c, _ := s.readHost("c")
	syscall.Kill(c.Pid, syscall.SIGSTOP)
	s.eventually("the host of c stands still", func() bool {
		stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", c.Pid))
		return strings.Contains(string(stat), ") T ")
	})
	b, _ := os.ReadFile(path)
	write(t, path, strings.Replace(string(b), `"runsWithoutPerson"`, `"old"`, 1))
	for _, test := range []struct{ from, to, text, want string }{
		{"a", "b", "hello", "closed"},
		{"a", "none", "hello", "not in the list"},
		{"none", "a", "hello", "not in the list"},
		{"a", "c", "hello", "too old"},
		{"a", "a", "/compact", "Only the person"},
	} {
		if _, err := a.request(sending(test.from, test.to, "m", test.text)); !strings.Contains(err, test.want) {
			t.Errorf("from %s to %s: %q, want %q", test.from, test.to, err, test.want)
		}
	}
	syscall.Kill(c.Pid, syscall.SIGCONT)
	s.settled()

	// A wait that cannot be written down: writeFile cannot replace a folder.
	if err := os.Remove(s.reportsPath()); err != nil {
		t.Fatal(err)
	}
	s.folder("state/reports.json/folder")
	if _, err := a.request(sending("b", "a", "unwritten", "hello")); !strings.Contains(err, "did not go out") {
		t.Errorf("without a place for the wait: %q", err)
	}
	if texts := s.userTexts("a"); len(texts) != 0 {
		t.Errorf("a got %q", texts)
	}
}

func TestLimitOfStartedSessions(t *testing.T) {
	s := newReportService(t)
	a := s.connect()
	a.start("person")
	start := func(id string) string {
		return a.sendRequest(map[string]any{"op": "start", "session": id, "folder": s.home, "by": ref{Session: "person"}})
	}
	var ids []string
	for i := range maxStartedSessions + 3 {
		ids = append(ids, start(fmt.Sprintf("s%d", i)))
	}
	refused := 0
	for _, id := range ids {
		if _, err := a.answer(id); strings.Contains(err, "limit") {
			refused++
		} else if err != "" {
			t.Error(err)
		}
	}
	list := a.list()
	if refused != 3 || len(list) != maxStartedSessions+1 {
		t.Errorf("%d starts were refused, and the list has %d sessions", refused, len(list))
	}
	delete(list, "person")
	one := slices.Sorted(maps.Keys(list))[0]
	if by := list[one].StartedBy; by == nil || *by != (ref{Session: "person"}) {
		t.Errorf("%s was started by %v", one, by)
	}
	a.start("another") // the person is never refused
	a.must("close", one)
	if _, err := a.answer(start("new")); err != "" {
		t.Errorf("after a close: %s", err)
	}
	a.must("open", one) // nor here
	s.stop()
	s.start()
	a = s.connect()
	if _, err := a.answer(start("more")); !strings.Contains(err, "9 sessions") {
		t.Errorf("after a restart of the runner: %q", err)
	}
	if a.list()["another"].StartedBy != nil {
		t.Error("the person's session has a starter")
	}
}

// Three sessions send each other messages while the runner, the hosts, pi and the sessions end at random times.
func TestRandomReports(t *testing.T) {
	s := newReportService(t)
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	a := s.connect()
	sessions := []string{"a", "b", "c"}
	a.start(sessions...)
	sent := map[string][2]string{}
	var failed sync.Map
	for step := range 40 {
		from, to := sessions[random.IntN(3)], sessions[random.IntN(3)]
		op := []string{"send", "send", "send", "close", "open", "pi", "host", "runner"}[random.IntN(8)]
		t.Logf("%d: %s %s %s", step, op, from, to)
		switch op {
		case "send":
			id := fmt.Sprintf("m%d", step)
			rec := sending(from, to, id, []string{"hello", "work", "fail"}[random.IntN(3)])
			if random.IntN(3) == 0 {
				rec["mode"] = "followUp"
			}
			if _, err := a.request(rec); err != "" {
				failed.Store(id, err)
			} else {
				sent[id] = [2]string{from, to}
			}
		case "close", "open":
			a.must(op, to)
		case "pi":
			if s.phase(to) == "working" || s.phase(to) == "idle" {
				s.kill("pi " + to)
			}
		case "host":
			if _, running := s.readHost(to); running {
				s.kill("host " + to)
			}
		case "runner":
			s.kill("runner")
			s.start()
			a = s.connect()
		}
		time.Sleep(time.Duration(random.IntN(800)) * time.Millisecond)
	}
	for _, session := range sessions {
		a.must("open", session)
	}
	s.settled()
	if len(sent) == 0 {
		t.Error("no message went out")
	}
	for id, pair := range sent {
		if got := s.reports(pair[0], id); len(got) != 1 {
			t.Errorf("%s from %s to %s has the reports %q", id, pair[0], pair[1], got)
		}
	}
}
