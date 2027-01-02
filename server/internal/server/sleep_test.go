package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// In these tests, a minute without use takes a second (helpers_test.go).

// sleepsAfter sets the time of a machine, or that of all machines if there is no ID.
func (a testApp) sleepsAfter(id, value string) {
	a.s.t.Helper()
	path := "/api/settings"
	if id != "" {
		path = "/api/machines/" + id
	}
	equal(a.s.t, a.call("PATCH", path, `{"sleepAfter":`+value+`}`).StatusCode, http.StatusOK)
}

// sleepBox is a machine of the fake backend with a real runner, which loses its power and gets it back as the backend says.
type sleepBox struct {
	*box
	a testApp
	f backendFiles
}

func (a testApp) newSleeper(f backendFiles, name string) *sleepBox {
	a.s.t.Helper()
	return a.sleeperOf(f, a.create(name))
}

// sleeperOf has a machine boot that the server creates.
func (a testApp) sleeperOf(f backendFiles, id string) *sleepBox {
	a.s.t.Helper()
	a.sleepsAfter(id, `"never"`)
	a.reaches(id, stateJoining)
	_, token, _ := strings.Cut(f.read(id+".token"), "\n")
	s := &sleepBox{a.boxOf(id, token), a, f}
	s.login("")
	f.write(id+".on", "") // the fake backend starts the machine again only once it is off
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		on := true
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if now := f.power(id) == stateRunning; now != on {
				on = now
				if on {
					f.write(id+".on", "")
					s.start()
				} else {
					s.powerOff()
					f.remove(id + ".on")
				}
			}
		}
	}()
	a.s.t.Cleanup(func() {
		close(done)
		<-ended
		os.Remove(filepath.Join(f.dir, id+".on"))
	})
	return s
}

// powerOff ends all that runs on the machine.
func (s *sleepBox) powerOff() {
	s.proc.Process.Kill()
	s.proc.Wait()
	s.proc = nil
	hash := sha256.Sum256([]byte(s.state))
	stop := exec.Command("systemctl", "--user", "stop", fmt.Sprintf("hyperspanner-%x-*.scope", hash[:4]))
	stop.Env = s.env
	stop.Run()
}

// login has loginctl say this about the only login, or that there is none.
func (s *sleepBox) login(about string) {
	s.t.Helper()
	dir := filepath.Join(filepath.Dir(s.state), "bin")
	check(s.t, os.MkdirAll(dir, 0o700))
	list := ""
	if about != "" {
		list = "7 1000 ada - 99 user - no -"
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = list-sessions ]; then echo '%s'; else printf '%s\\n'; fi\n", list, about)
	check(s.t, os.WriteFile(filepath.Join(dir, "new"), []byte(script), 0o700))
	check(s.t, os.Rename(filepath.Join(dir, "new"), filepath.Join(dir, "loginctl")))
}

func (s *sleepBox) stops() int { return s.f.count("calls", "stop "+s.id) }

// needed waits until the app sees that this needs the machine, and nothing else does.
func (s *sleepBox) needed(kinds ...string) {
	s.t.Helper()
	var got []string
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		got = nil
		needs := s.a.machine(s.id).Needs
		for _, n := range needs {
			if !slices.Contains(got, n.Kind) {
				got = append(got, n.Kind)
			}
		}
		if needs != nil && slices.Equal(got, kinds) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the machine is needed for %v, want %v", got, kinds)
		}
	}
}

// stays checks that the machine does not go to sleep for what needs it now.
func (s *sleepBox) stays(kinds ...string) {
	s.t.Helper()
	s.needed(kinds...)
	before := s.stops()
	s.a.sleepsAfter(s.id, "1")
	time.Sleep(2500 * time.Millisecond)
	equal(s.t, s.stops(), before)
	equal(s.t, *s.a.machine(s.id).Wanted, stateRunning)
	s.a.sleepsAfter(s.id, `"never"`)
	s.needed(kinds...)
}

// sleeps has the machine go to sleep, which it does by itself.
func (s *sleepBox) sleeps() {
	s.t.Helper()
	s.a.sleepsAfter(s.id, "1")
	s.a.reaches(s.id, stateStopped)
	eventually(s.t, 10*time.Second, "its programs have ended", func() bool {
		_, err := os.Stat(filepath.Join(s.f.dir, s.id+".on"))
		return err != nil
	})
	s.a.sleepsAfter(s.id, `"never"`)
}

// toSession has an app send a session's host something, and waits for the answer.
func (s *sleepBox) toSession(l *lines, session, request string) {
	s.t.Helper()
	l.send(`{"session":"` + session + `","rec":{"t":"req","id":"x",` + request + `}}`)
	l.until(`"session":"`+session+`"`, `"id":"x"`, `"ok":true`)
}

func (s *sleepBox) attached(session string) *lines {
	s.t.Helper()
	l := s.a.lines(s.id)
	s.t.Cleanup(func() { l.conn.Close() })
	l.ask("attach", session, "")
	l.send(`{"session":"` + session + `","rec":{"t":"hello","v":2}}`)
	l.until(`"session":"`+session+`"`, `"t":"snapshot"`)
	return l
}

func says(text string) string {
	b, _ := json.Marshal(text)
	return `"op":"send","text":` + string(b)
}

func TestWhatKeepsAMachineAwake(t *testing.T) {
	_, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	m.open(app, "one", "two")
	l := m.attached("one")
	m.needed()

	m.toSession(l, "one", says("long"))
	m.stays("agent")
	m.toSession(l, "one", `"op":"abort"`)
	m.needed()

	m.toSession(l, "one", says("/subagent"))
	m.stays("subagent")
	m.toSession(l, "one", says("/process"))
	m.stays("process")
	m.toSession(l, "one", says("/nothing"))
	m.needed()

	// Programs that outlive the shell that started them, which no extension counts.
	home := filepath.Dir(m.state)
	for _, start := range []string{"nohup sleep 60 & echo $! >", "setsid sleep 60 & echo $! >", "(sleep 60 & echo $! >%s) ; :"} {
		pid := filepath.Join(home, "pid")
		command := strings.ReplaceAll(start, "%s", pid)
		if command == start {
			command += pid
		}
		m.toSession(l, "one", says("/sh "+command))
		m.stays("process")
		// The runner can have looked before the shell's child became the program.
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			needs := app.machine(m.id).Needs
			if slices.Equal(needs, []need{{"process", "one", "sleep"}}) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the machine is needed for %v after %q", needs, command)
			}
		}
		text, err := os.ReadFile(pid)
		check(t, err)
		kill, err := exec.Command("kill", strings.TrimSpace(string(text))).CombinedOutput()
		if err != nil {
			t.Fatalf("kill: %s", kill)
		}
		m.needed()
	}

	repo := filepath.Join(home, "repo")
	check(t, os.MkdirAll(filepath.Join(repo, ".hyperspanner"), 0o700))
	check(t, os.WriteFile(filepath.Join(repo, ".hyperspanner", "setup"), []byte("#!/bin/sh\nwhile ! [ -e \"$HOME/go-on\" ]; do sleep 0.1; done\n"), 0o700))
	for _, in := range [][]string{{"init", "--quiet"}, {"add", "."}, {"-c", "user.name=a", "-c", "user.email=a@example.com", "commit", "--quiet", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, in...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", in, out)
		}
	}
	l.send(`{"rec":{"t":"req","id":"w","op":"create_worktree","session":"one","repo":"~/repo","branch":"new","base":"HEAD"}}`)
	m.stays("operation", "script")
	check(t, os.WriteFile(filepath.Join(home, "go-on"), nil, 0o600))
	l.until(`"id":"w"`, `"ok":true`)
	m.needed()

	m.login(`Remote=yes\nState=active`)
	m.stays("ssh")
	m.login(`Remote=yes\nState=closing`)
	m.needed()
	m.login(`Remote=no\nState=active`)
	m.needed()

	// The app says once a minute that the person uses a session.
	app.sleepsAfter(m.id, "1")
	before := m.stops()
	for range 5 {
		l.ask("use", "two", "")
		time.Sleep(time.Second)
	}
	equal(t, m.stops(), before)
	app.sleepsAfter(m.id, `"never"`)
	m.needed()

	// An open question, and a chat that is only open on the screen, here that of both sessions.
	m.attached("two")
	m.toSession(l, "one", says("ask"))
	eventually(t, 10*time.Second, "the question is open", func() bool { return m.asks("one") })
	m.sleeps()
	for range l.in { // the app's connection ends
	}

	// The person's answer wakes it.
	m.until("the answer arrives", func() bool { return m.answers("one") })
	eventually(t, 10*time.Second, "the question has its answer", func() bool { return !m.asks("one") })

	// A session waits for a report of another machine, which wakes this one.
	other := app.newBox("other")
	other.open(app, "works")
	app.allow(m.id, true)
	m.agent("one").must("send_message", args{"machine": other.id, "session": "works", "message": "long"})
	m.needed()
	m.sleeps()
	f.rounds(5)
	equal(t, *app.machine(m.id).Wanted, stateStopped)
	other.abort(app, "works")
	m.reported("one", "works", "was stopped")
}

func (s *sleepBox) asks(session string) bool {
	var chat struct{ Asks bool }
	b, _ := os.ReadFile(filepath.Join(s.state, "chats", session+".json"))
	json.Unmarshal(b, &chat)
	return chat.Asks
}

func TestSleepTimes(t *testing.T) {
	s, app, f := newBackendServer(t)
	other := s.signIn("ada", "Another Mac")
	equal(t, app.call("GET", "/api/settings").body, `{"sleepAfter":30,"updateEvery":7,"personalUpdateEvery":null}`+"\n")
	quick, slow, never := app.created(f, "quick"), app.created(f, "slow"), app.created(f, "never")
	joined := app.addMachine("joined").join()
	equal(t, app.machine(quick.id).SleepAfter == nil && app.machine(quick.id).Needs == nil, true)

	for _, value := range []string{"0", "-1", "1.5", "525601", `"soon"`, "true"} {
		equal(t, app.call("PATCH", "/api/settings", `{"sleepAfter":`+value+`}`).refusedWith(), "bad_sleep_time")
		equal(t, app.call("PATCH", "/api/machines/"+quick.id, `{"sleepAfter":`+value+`}`).refusedWith(), "bad_sleep_time")
	}
	equal(t, app.call("PATCH", "/api/settings", `{"sleepAfter":null}`).refusedWith(), "bad_request")
	equal(t, app.call("PATCH", "/api/settings", `{}`).refusedWith(), "bad_request")
	equal(t, app.call("PATCH", "/api/machines/"+joined.id, `{"sleepAfter":1}`).refusedWith(), "no_backend")
	equal(t, app.call("GET", "/api/settings").body, `{"sleepAfter":30,"updateEvery":7,"personalUpdateEvery":null}`+"\n")

	app.sleepsAfter("", `"never"`)
	equal(t, other.call("GET", "/api/settings").body, `{"sleepAfter":"never","updateEvery":7,"personalUpdateEvery":null}`+"\n")
	app.sleepsAfter(slow.id, "525600")
	app.sleepsAfter(never.id, `"never"`)
	runners := []*testRunner{quick, slow, never, joined}
	for _, r := range runners {
		r.connect()
		check(t, r.conn.WriteRecord(map[string]any{"t": "needs", "needs": []need{}}))
	}
	eventually(t, 5*time.Second, "the app sees that nothing needs the machine", func() bool { return app.machine(never.id).Needs != nil })
	time.Sleep(2500 * time.Millisecond)
	for _, r := range runners {
		equal(t, len(r.apps), 0)
	}
	app.sleepsAfter("", "1")
	equal(t, (<-quick.apps).T, "sleep")
	time.Sleep(2 * time.Second)
	for _, r := range runners[1:] {
		equal(t, len(r.apps), 0)
	}

	// Without a time of its own, a machine has the person's again.
	app.sleepsAfter(slow.id, "null")
	equal(t, app.machine(slow.id).SleepAfter == nil, true)
	equal(t, (<-slow.apps).T, "sleep")
}

// wake opens a connection as an app does for something that needs the machine.
func (a testApp) wake(machine string) (*wire.Conn, error) {
	return a.s.dial("/api/machines/"+machine+"/connect?wake=true", a.token)
}

// The test plays the runner, and something happens at each step of the way to sleep.
func TestStepsToSleep(t *testing.T) {
	s, app, f := newBackendServer(t)
	r := app.created(f, "box")
	id := r.id
	app.sleepsAfter(id, "1")
	says := func(rec map[string]any) { t.Helper(); check(t, r.conn.WriteRecord(rec)) }
	idle := func() { t.Helper(); says(map[string]any{"t": "needs", "needs": []need{}}) }
	asked := func() connectRecord {
		t.Helper()
		return within(t, 10*time.Second, "the server asks", func() connectRecord {
			for q := range r.apps {
				if q.T == "sleep" {
					return q
				}
			}
			return connectRecord{}
		})
	}
	hears := func(what string) {
		t.Helper()
		equal(t, within(t, 10*time.Second, "the runner hears "+what, func() string { return (<-r.apps).T }), what)
	}
	yes := func(q connectRecord) { t.Helper(); says(map[string]any{"t": "sleep", "id": q.ID, "needs": []need{}}) }
	refused := func(call func(string) (*wire.Conn, error), code string) {
		t.Helper()
		_, err := call(id)
		equal(t, refusedWith(err), code)
	}
	r.connect()
	equal(t, r.welcome.Asleep, false)
	idle()

	// Something needs the machine after all, or somebody wakes it before the runner has answered.
	says(map[string]any{"t": "sleep", "id": asked().ID, "needs": []need{{Kind: "agent", Session: "one"}}})
	q := asked()
	refused(app.wake, "waking")
	yes(q)
	hears("wake")
	q = asked()
	app.must(id, "start")
	yes(q)
	hears("wake")
	yes(connectRecord{ID: "nonsense"})
	equal(t, f.count("calls", "stop "+id), 0)

	// The stop fails, and then hangs. Only the first leaves the machine for who wakes it.
	f.write("fault", "stop begun fail always")
	yes(asked())
	eventually(t, 10*time.Second, "the stop fails", func() bool { return app.machine(id).Error != nil })
	refused(app.reach, "asleep")
	f.write("fault", "stop begun hang")
	f.hangs("begun")
	refused(app.wake, "waking")
	equal(t, *app.machine(id).Wanted, stateRunning)
	refused(app.reach, "waking")

	// A server that ends now forgets nothing. The machine was not stopped, so its runner goes on.
	s.stop()
	s.start()
	r.connect()
	equal(t, r.welcome.Asleep, false)
	idle()
	yes(asked())
	app.reaches(id, stateStopped)
	r.conn.End(nil)
	refused(app.reach, "asleep")
	_, connected, _ := r.list()
	equal(t, len(connected), 0)

	// Somebody starts it directly. Its runner can be there before the server sees that.
	f.write("fault", "list begun fail always")
	f.rounds(1)
	f.setPower(id, stateRunning)
	r.connect()
	equal(t, r.welcome.Asleep, true)
	refused(app.reach, "asleep")
	f.remove("fault")
	hears("wake")
	f.rounds(3)
	m := app.machine(id)
	equal(t, m.is(stateRunning) && *m.Wanted == stateRunning && m.Connected, true)

	// It then goes to sleep as any other, and a connection with a wake starts it.
	idle()
	yes(asked())
	app.reaches(id, stateStopped)
	r.conn.End(nil)
	refused(app.wake, "waking")
	app.reaches(id, stateRunning)
	refused(app.wake, "waking")
	r.connect()
	equal(t, r.welcome.Asleep, false)
	r.joined(app)
}

// Something wakes the machine during a stop that then fails, so the machine goes on.
func TestWakeDuringAStopThatFails(t *testing.T) {
	_, app, f := newBackendServer(t)
	r := app.created(f, "box").connect()
	app.sleepsAfter(r.id, "1")
	check(t, r.conn.WriteRecord(map[string]any{"t": "needs", "needs": []need{}}))
	q := <-r.apps
	f.write("fault", "stop begun late")
	check(t, r.conn.WriteRecord(map[string]any{"t": "sleep", "id": q.ID, "needs": []need{}}))
	eventually(t, 5*time.Second, "the backend begins to stop the machine", func() bool { return f.count("calls", "stop "+r.id) == 1 })
	_, err := app.wake(r.id)
	equal(t, refusedWith(err), "waking")
	equal(t, within(t, 5*time.Second, "the runner goes on", func() string { return (<-r.apps).T }), "wake")
	r.joined(app)
}

// Whoever wakes a machine hears why that does not work, instead of waiting for it.
func TestWakeThatCannotWork(t *testing.T) {
	_, app, f := newBackendServer(t)
	r := app.created(f, "box").connect()
	r.conn.End(nil)
	eventually(t, 5*time.Second, "the runner has left", func() bool { return !app.connected(r.id) })
	_, err := app.wake(r.id)
	equal(t, refusedWith(err), "not_connected")

	app.must(r.id, "stop")
	app.reaches(r.id, stateStopped)
	f.write("fault", "start begun fail always")
	_, err = app.wake(r.id)
	equal(t, refusedWith(err), "waking")
	eventually(t, 5*time.Second, "the start has failed", func() bool {
		_, err = app.wake(r.id)
		return refusedWith(err) == "not_connected" && strings.Contains(err.Error(), "it failed at begun")
	})
	f.remove("fault")
	app.reaches(r.id, stateRunning)
	_, err = app.wake(r.id)
	equal(t, refusedWith(err), "waking")
	r.connect()
	r.joined(app)
}

// A machine that has gone to sleep starts again, but its runner does not come back.
func TestWakeWithoutARunner(t *testing.T) {
	for _, when := range []string{"during the stop", "after the stop"} {
		t.Run(when, func(t *testing.T) {
			_, app, f := newBackendServer(t)
			// This connection stays open, as the server sees it for a while after a machine has lost its power.
			r := app.created(f, "box").connect()
			app.sleepsAfter(r.id, "1")
			check(t, r.conn.WriteRecord(map[string]any{"t": "needs", "needs": []need{}}))
			q := <-r.apps
			f.write("fault", "stop begun slow")
			check(t, r.conn.WriteRecord(map[string]any{"t": "sleep", "id": q.ID, "needs": []need{}}))
			eventually(t, 5*time.Second, "the backend is slow to stop the machine", func() bool { return f.read("fault") == "" })
			_, err := app.reach(r.id)
			equal(t, refusedWith(err), "asleep")
			if when == "after the stop" {
				app.reaches(r.id, stateStopped)
				_, err = app.reach(r.id)
				equal(t, refusedWith(err), "asleep")
			}
			f.write("fault", "start begun slow")

			// From the wake until the limit after the start, whoever wants the machine tries again.
			var codes []string
			var ran time.Time
			eventually(t, 20*time.Second, "the server says that the runner is not there", func() bool {
				_, err := app.wake(r.id)
				if code := refusedWith(err); !slices.Contains(codes, code) {
					codes = append(codes, code)
				}
				if ran.IsZero() && f.count("calls", "start "+r.id) == 1 && app.machine(r.id).is(stateRunning) {
					ran = time.Now()
				}
				return codes[len(codes)-1] != "waking"
			})
			equal(t, strings.Join(codes, " "), "waking not_connected")
			equal(t, !ran.IsZero() && time.Since(ran) > 4*time.Second, true)
			_, err = app.reach(r.id)
			equal(t, refusedWith(err), "not_connected")
			for len(r.apps) > 0 {
				equal(t, (<-r.apps).T == "connect", false)
			}

			r.connect()
			r.joined(app)
		})
	}
}

// The server wakes a machine for news about a session that one of its sessions waits for.
func TestListWakesAMachine(t *testing.T) {
	s, app, f := newBackendServer(t)
	waiting, works := app.created(f, "waiting"), app.addMachine("works").join()
	foreign := s.signIn("ada", "Mac").addMachine("another").join()
	save := func(r *testRunner, sessions string) {
		t.Helper()
		a := testApp{s: s, token: r.key}
		equal(t, a.call("PUT", "/api/runner/sessions", `{"sessions":[`+sessions+`],"archived":[]}`).StatusCode, http.StatusNoContent)
	}
	save(waiting, fmt.Sprintf(`{"id":"me","waitsFor":[{"machine":%q,"session":"one"}]}`, works.id))
	save(works, `{"id":"one","phase":"working","reports":2},{"id":"two"}`)
	// The first list of a machine is news too, so the machine is put to sleep after it.
	app.must(waiting.id, "stop")
	app.reaches(waiting.id, stateStopped)
	save(works, `{"id":"one","phase":"idle","title":"New","reports":2},{"id":"two","reports":1}`)
	save(foreign, `{"id":"one","reports":5}`)
	f.rounds(3)
	equal(t, *app.machine(waiting.id).Wanted, stateStopped)
	for _, list := range []string{`{"id":"one","reports":3}`, `{"id":"two"}`, `{"id":"one","reports":1}`} {
		save(works, list)
		equal(t, *app.machine(waiting.id).Wanted, stateRunning)
		app.reaches(waiting.id, stateRunning)
		app.must(waiting.id, "stop")
		app.reaches(waiting.id, stateStopped)
	}
}

// until repeats a call until it works, as a program does that keeps what it has to say.
func (s *sleepBox) until(what string, try func() bool) {
	s.t.Helper()
	eventually(s.t, 90*time.Second, what, try)
}

// gives has the app give a session something, whatever state the machine is in. The app repeats it until it has the answer.
func (s *sleepBox) gives(session, request string) bool {
	conn, err := s.a.wake(s.id)
	if err != nil {
		if code := refusedWith(err); code != "waking" && code != "not_connected" && code != "no_answer" {
			s.t.Errorf("the machine refuses with %s", code)
		}
		time.Sleep(200 * time.Millisecond)
		return false
	}
	defer conn.Close()
	defer time.AfterFunc(20*time.Second, func() { conn.Close() }).Stop()
	in := bufio.NewReader(conn)
	ask := func(record string, answer string) bool {
		if _, err := conn.Write([]byte(record + "\n")); err != nil {
			return false
		}
		for {
			line, err := in.ReadString('\n')
			if err != nil || strings.Contains(line, `"t":"detached"`) {
				return false
			}
			if strings.Contains(line, answer) {
				return !strings.Contains(line, `"ok":false`)
			}
		}
	}
	return ask(`{"rec":{"t":"req","id":"open","op":"open","session":"`+session+`"}}`, `"id":"open"`) &&
		ask(`{"rec":{"t":"req","id":"attach","op":"attach","session":"`+session+`"}}`, `"id":"attach"`) &&
		ask(`{"session":"`+session+`","rec":{"t":"hello","v":2}}`, `"t":"snapshot"`) &&
		ask(`{"session":"`+session+`","rec":{"t":"req","id":"x",`+request+`}}`, `"id":"x"`)
}

// Messages and answers of the person, messages of other machines and reports reach a machine at any moment on its way to sleep.
func TestNothingIsLostAroundSleep(t *testing.T) {
	_, app, f := newBackendServer(t)
	m, sender := app.newSleeper(f, "sleeps"), app.newBox("sender")
	m.open(app, "person", "one", "waits")
	sender.open(app, "me", "works")
	app.allow(sender.id, true)
	app.allow(m.id, true)
	me := sender.agent("me")
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	app.sleepsAfter(m.id, "1")
	slept := func() { // and some time around it: before it, on the way, and after it
		time.Sleep(time.Duration(random.IntN(3500)) * time.Millisecond)
	}

	const rounds = 6
	questions := 0
	for i := range rounds {
		slept()
		m.until("the person's message arrives", func() bool {
			return m.gives("person", fmt.Sprintf(`"message":"p%d",`, i)+says(fmt.Sprintf("person %d.", i)))
		})
		slept()
		m.until("the other machine's message arrives", func() bool {
			_, failed := me.call("send_message", args{"machine": m.id, "session": "one", "message": fmt.Sprintf("hello %d.", i)})
			return !failed
		})
		slept()

		// A session of the machine waits for a report, and the machine sleeps meanwhile.
		m.until("the message to the other machine goes out", func() bool {
			if !m.gives("waits", `"op":"needs"`) {
				return false
			}
			cmd := fmt.Sprintf(`{"machine":%q,"session":"works","message":"work %d."}`, sender.id, i)
			return m.tool("waits", "send_message", cmd)
		})
		if i%2 == 0 {
			questions++
			slept()
			m.until("the person's other message arrives", func() bool {
				return m.gives("person", fmt.Sprintf(`"message":"q%d",`, i)+says("ask"))
			})
			eventually(t, 20*time.Second, "the question is open", func() bool { return m.asks("person") })
			slept()
			m.until("the person's answer arrives", func() bool { return !m.asks("person") || m.answers("person") })
		}
	}

	app.sleepsAfter(m.id, "1")
	sender.settled()
	m.until("each report arrives", func() bool { return m.has("waits", aboutMessages, "has finished") == rounds })
	for i := range rounds {
		equal(t, m.has("person", fmt.Sprintf("person %d.", i)), 1)
		equal(t, m.has("one", fmt.Sprintf("hello %d.", i)), 1)
		equal(t, sender.has("works", fmt.Sprintf("work %d.", i)), 1)
	}
	equal(t, sender.has("me", aboutMessages, "has finished"), rounds)
	app.reaches(m.id, stateStopped)
	if m.stops() < 2 {
		t.Errorf("the machine slept only %d times", m.stops())
	}
	t.Logf("the machine slept %d times, and %d questions were answered", m.stops(), questions)
}

// tool calls a tool as the agent of a session, which has no time to lose: the machine can go to sleep.
func (s *sleepBox) tool(session, name, in string) bool {
	cmd := exec.Command(runnerProgram, "mcp", "--session", session, "--state-dir", s.state)
	out, err := cmd.StdoutPipe()
	check(s.t, err)
	stdin, err := cmd.StdinPipe()
	check(s.t, err)
	check(s.t, cmd.Start())
	defer cmd.Wait()
	defer stdin.Close()
	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	fmt.Fprintf(stdin, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", name, in)
	for lines := bufio.NewReader(out); ; {
		line, err := lines.ReadString('\n')
		if err != nil {
			return false
		}
		if strings.Contains(line, `"id":2`) {
			return !strings.Contains(line, `"isError":true`)
		}
	}
}

// answers has the app answer the open question of a session.
func (s *sleepBox) answers(session string) bool {
	var chat struct {
		Questions []struct{ ID string }
	}
	b, _ := os.ReadFile(filepath.Join(s.state, "chats", session+".json"))
	json.Unmarshal(b, &chat)
	if len(chat.Questions) == 0 {
		return false
	}
	return s.gives(session, `"op":"dialog_answer","confirmed":true,"dialog":"`+chat.Questions[0].ID+`"`)
}

// typed has the app type in a terminal, which then shows the text.
func (l *lines) typed(terminal, text, shows string) {
	l.t.Helper()
	rec, _ := json.Marshal(map[string]any{"terminal": terminal, "rec": map[string]any{"t": "input", "text": text}})
	l.send(string(rec))
	var all []byte
	timeout := time.After(20 * time.Second)
	for !strings.Contains(string(all), shows) {
		select {
		case line := <-l.in:
			var got struct {
				Terminal string
				Rec      struct{ Data []byte }
			}
			if json.Unmarshal([]byte(line), &got) == nil && got.Terminal == terminal {
				all = append(all, got.Rec.Data...)
			}
		case <-timeout:
			l.t.Fatalf("the terminal shows %q, and not %q", all, shows)
		}
	}
}

// ended waits until the app has heard of the end of each of these terminals.
func (l *lines) ended(terminals ...string) {
	l.t.Helper()
	timeout := time.After(20 * time.Second)
	for len(terminals) > 0 {
		select {
		case line := <-l.in:
			terminals = slices.DeleteFunc(terminals, func(id string) bool {
				return strings.Contains(line, `"t":"detached"`) && strings.Contains(line, `"terminal":"`+id+`"`)
			})
		case <-timeout:
			l.t.Fatalf("the terminals %q go on", terminals)
		}
	}
}

func (l *lines) openTerminal(id, folder string) {
	l.t.Helper()
	l.send(`{"rec":{"t":"req","id":"open-` + id + `","op":"open_terminal","terminal":"` + id + `","folder":"` + folder + `"}}`)
	l.until(`"id":"open-`+id+`"`, `"ok":true`)
	l.send(`{"rec":{"t":"req","id":"attach-` + id + `","op":"attach_terminal","terminal":"` + id + `"}}`)
	l.until(`"id":"attach-`+id+`"`, `"ok":true`)
}

func TestTerminalsAndSleep(t *testing.T) {
	_, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	// What the start files leave running is not the person's.
	profile := filepath.Join(filepath.Dir(m.state), ".profile")
	text, err := os.ReadFile(profile)
	check(t, err)
	check(t, os.WriteFile(profile, append(text, "sleep 1000 &\n"...), 0o600))
	runs := func(command string) {
		t.Helper()
		m.stays("terminal")
		eventually(t, 10*time.Second, "the app sees the command "+command, func() bool {
			return slices.Equal(app.machine(m.id).Needs, []need{{Kind: "terminal", Text: command}})
		})
	}

	l := app.lines(m.id)
	l.openTerminal("one", "~")
	m.needed()
	l.typed("one", "echo re''ady\r", "ready")
	m.needed("terminal")
	m.needed() // a while after the last key

	l.typed("one", "echo lo''ng; sleep 300\r", "long")
	runs("sleep")
	l.typed("one", "\x03echo back''ground; sleep 400 &\r", "background")
	runs("sleep")
	l.typed("one", "kill %%; echo kil''led\r", "killed")
	m.needed()
	// A daemon has left the shell's jobs.
	l.typed("one", "setsid -f sleep 500; echo dae''mon\r", "daemon")
	m.needed("terminal")
	m.needed()

	// The person types for longer than the machine's time, which is a second here.
	app.sleepsAfter(m.id, "1")
	before := m.stops()
	for range 8 {
		l.typed("one", "x", "x")
		time.Sleep(time.Second)
	}
	equal(t, m.stops(), before)

	// Nobody uses the terminal now, which is still open on the screen.
	app.reaches(m.id, stateStopped)
	app.sleepsAfter(m.id, `"never"`)
	for range l.in { // the app's connection ends
	}

	// Opening one wakes the machine. The earlier one has ended with it.
	eventually(t, 60*time.Second, "the machine is there again", func() bool {
		conn, err := app.wake(m.id)
		if err == nil {
			l = newLines(t, conn)
		}
		return err == nil
	})
	l.until(`"t":"terminals"`, `"terminals":[]`)
	l.openTerminal("two", "~")
	l.typed("two", "echo aw''ake\r", "awake")
}
