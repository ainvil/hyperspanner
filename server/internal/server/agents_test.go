package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
)

// The tools with which an agent manages the person's machines, called by an MCP client on a machine with a real runner.

// described is what these tools say about a machine.
type described struct {
	Machine, Name, State, Error, Deletion string
	Ready                                 bool
	Needs                                 []need
	Size                                  *Size
}

func (a *agent) describes(tool string, in args) described {
	a.t.Helper()
	text := a.must(tool, in)
	text, _, _ = strings.Cut(text, "\n")
	var d described
	check(a.t, json.NewDecoder(strings.NewReader(text)).Decode(&d))
	return d
}

func on(machine string) args { return args{"machine": machine} }

// until waits until get_machine says this.
func (a *agent) until(machine, what string, ok func(described) bool) (d described) {
	a.t.Helper()
	eventually(a.t, 60*time.Second, "get_machine says "+what, func() bool {
		d = a.describes("get_machine", on(machine))
		return ok(d)
	})
	return d
}

// boss is a machine whose agent may manage the others, in a session with a title.
func (a testApp) boss() (*box, *agent) {
	a.s.t.Helper()
	b := a.newBox("boss")
	a.allow(b.id, true)
	b.open(a, "me")
	l := a.lines(b.id)
	defer l.conn.Close()
	l.send(`{"rec":{"t":"req","id":"m","op":"send_message","session":"me","by":{"machine":"","session":"me"},"message":"first","text":"x","report":false}}`)
	return b, b.agent("me")
}

func TestAgentCreatesAMachine(t *testing.T) {
	s, app, f := newBackendServer(t, "HYPERSPANNER_MAX_MACHINES", "2")
	boss, me := app.boss()
	f.write("fault", "create begun fail always")
	d := me.describes("create_machine", args{"name": "box", "cpus": 2})
	equal(t, d.Name, "box")
	equal(t, *d.Size, Size{2, 8192, 40})
	equal(t, d.State, "the server creates it (step 1 of 2)")
	equal(t, d.Ready, false)
	me.until(d.Machine, "why the create failed", func(d described) bool { return strings.Contains(d.Error, "it failed at begun") })
	f.remove("fault")
	me.until(d.Machine, "the second step", func(d described) bool { return strings.Contains(d.State, "step 2 of 2") })

	box := app.sleeperOf(f, d.Machine)
	d = me.until(d.Machine, "it is ready", func(d described) bool { return d.Ready })
	equal(t, d.State, "connected")
	equal(t, d.Error, "")
	me.must("start_session", args{"machine": d.Machine, "folder": "~", "message": "long", "title": "The work"})
	d = me.until(d.Machine, "what keeps it awake", func(d described) bool { return len(d.Needs) > 0 && d.Needs[0].Kind == "agent" })
	equal(t, app.machine(box.id).ReachesOthers, false) // the person has not said so

	// A call whose answer gets lost can be repeated.
	ctx := context.Background()
	lock := func() pgx.Tx {
		tx, err := s.db.Begin(ctx)
		check(t, err)
		_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7203119)`)
		check(t, err)
		return tx
	}
	tx := lock()
	lost := make(chan string, 1)
	go func() {
		text, _ := me.call("create_machine", args{"name": "second"})
		lost <- text
	}()
	time.Sleep(time.Second)
	boss.network.cut()
	equal(t, strings.Contains(<-lost, "may be done or not"), true)
	check(t, tx.Rollback(ctx))
	boss.network.mend()
	eventually(t, 20*time.Second, "the boss is back", func() bool { return app.connected(boss.id) })
	equal(t, strings.Contains(me.must("create_machine", args{"name": "second"}), "It was not done twice"), true)
	equal(t, len(app.machines()), 3)
	me.refused("no more than 2 machines", "create_machine", args{"name": "third"})
	me.refused("A name has", "create_machine", args{"name": ""})

	if log := s.log.String(); !strings.Contains(log, "session me on "+boss.id) {
		t.Error("the log does not say who asked")
	}
}

// The server itself knows a repeat, whatever became of its answer.
func TestRepeatedCreateOfAnAgent(t *testing.T) {
	_, app, _ := newBackendServer(t, "HYPERSPANNER_MAX_MACHINES", "2")
	first, second := app.addMachine("a").join(), app.addMachine("b").join()
	app.allow(first.id, true)
	app.allow(second.id, true)
	create := func(from *testRunner, attempt string) reply {
		body := fmt.Sprintf(`{"by":{"session":"me"},"attempt":%q,"name":"box"}`, attempt)
		return testApp{s: app.s, token: from.key}.call("POST", "/api/runner/machines", body)
	}
	answers := make(chan reply, 6)
	for range cap(answers) {
		go func() { answers <- create(first, "x") }()
	}
	ids := map[string]bool{}
	for range cap(answers) {
		var got struct{ Machine Machine }
		res := <-answers
		equal(t, res.StatusCode, http.StatusOK)
		check(t, json.Unmarshal([]byte(res.body), &got))
		ids[got.Machine.ID] = true
	}
	equal(t, len(ids), 1)
	equal(t, create(second, "x").StatusCode, http.StatusOK) // another machine's attempt is not this one
	equal(t, create(second, "y").refusedWith(), "too_many")
	equal(t, create(first, "x").StatusCode, http.StatusOK)
	equal(t, create(first, "").refusedWith(), "bad_request")
	equal(t, len(app.machines()), 4)
	for id := range ids {
		app.deletes(id, "")
		eventually(t, 20*time.Second, "the machine is deleted", func() bool { return !app.has(id) })
	}
	equal(t, create(first, "x").refusedWith(), "no_machine")
}

func TestToolsForMachinesNeedThePermission(t *testing.T) {
	s, _, f := newBackendServer(t, "HYPERSPANNER_ALLOWED_SUBS", "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	id, foreign := ada.created(f, "box").connect().id, alan.create("foreign")
	boss, me := ada.boss()
	tools := []string{"get_machine", "start_machine", "stop_machine", "delete_machine"}
	for _, tool := range tools {
		me.refused("There is no such machine", tool, on(foreign))
		me.refused("There is no such machine", tool, on("nonsense"))
		if tool != "get_machine" {
			me.refused("has no backend that could do this", tool, on(boss.id))
		}
	}
	ada.allow(boss.id, false)
	for _, tool := range tools {
		for _, machine := range []string{id, boss.id, foreign} {
			me.refused("does not allow this machine to reach their other machines", tool, on(machine))
		}
	}
	me.refused("does not allow this machine to reach their other machines", "create_machine", args{"name": "x"})
	equal(t, len(ada.machines()), 2)
	m := ada.machine(id)
	equal(t, m.Deletion == nil && *m.Wanted == stateRunning, true)
	equal(t, alan.machine(foreign).Deletion == nil, true)
}

func TestAgentStopsAMachine(t *testing.T) {
	_, app, f := newBackendServer(t)
	_, me := app.boss()
	m := app.newSleeper(f, "box")
	m.open(app, "one")
	l := m.attached("one")
	m.toSession(l, "one", says("long"))
	m.needed("agent")
	// Its runner is also busy with requests of its own for moments.
	eventually(t, 20*time.Second, "only the agent needs it", func() bool {
		text, failed := me.call("stop_machine", on(m.id))
		return failed && text == "Something needs this machine, so it keeps running: An agent works in session one."
	})
	m.toSession(l, "one", `"op":"abort"`)
	m.login(`Remote=yes\nState=active`) // the server hears of it only now and then, so it has to ask
	me.refused("Somebody is logged in over SSH (1)", "stop_machine", on(m.id))
	m.login("")
	app.allow(m.id, true)
	m.agent("one").refused("Something needs this machine", "stop_machine", on(m.id)) // the agent itself
	equal(t, m.stops(), 0)

	m.needed()
	eventually(t, 20*time.Second, "nothing needs it", func() bool {
		text, failed := me.call("stop_machine", on(m.id))
		return !failed && (strings.Contains(text, "shuts down") || strings.Contains(text, "asleep"))
	})
	me.until(m.id, "it is asleep", func(d described) bool { return d.State == "asleep" && !d.Ready })
	me.must("stop_machine", on(m.id))
	me.must("start_machine", on(m.id))
	me.until(m.id, "it is back", func(d described) bool { return d.Ready })
	equal(t, m.stops(), 1)
}

// If nobody can say whether something needs a machine, it goes on.
func TestAgentCannotStopWithoutAnAnswer(t *testing.T) {
	_, app, f := newBackendServer(t)
	_, me := app.boss()
	id := app.create("new")
	me.refused("still creating", "stop_machine", on(id))

	r := app.created(f, "box")
	me.refused("not connected", "stop_machine", on(r.id))
	r.connect()
	stop := func() chan string {
		answer := make(chan string, 1)
		go func() { text, _ := me.call("stop_machine", on(r.id)); answer <- text }()
		return answer
	}
	asked := func() string {
		for q := range r.apps {
			if q.T == "sleep" {
				return q.ID
			}
		}
		return ""
	}
	// Two at once ask one after the other, and somebody wakes the machine meanwhile.
	one, two := stop(), stop()
	for range 2 {
		q := asked()
		app.must(r.id, "start")
		r.says(fmt.Sprintf(`{"t":"sleep","id":%q,"needs":[]}`, q))
	}
	equal(t, <-one+<-two, strings.Repeat("The machine is starting.", 2))
	lost := stop()
	asked()
	r.conn.End(nil)
	equal(t, strings.Contains(<-lost, "did not answer"), true)
	equal(t, *app.machine(r.id).Wanted, stateRunning)
	f.rounds(3)
	equal(t, f.count("calls", "stop "+r.id), 0)
}

// The whole way with real runners: nothing would be lost, and the machine still waits for the person.
func TestAgentAsksToDeleteAMachine(t *testing.T) {
	s, app, f := newBackendServer(t)
	boss, me := app.boss()
	m := app.newSleeper(f, "box")
	repo := m.repo("x")
	m.archiveScript("true")
	m.open(app, "one")
	equal(t, me.describes("get_machine", on(m.id)).Deletion, "")
	m.sleeps()

	d := me.describes("delete_machine", on(m.id))
	equal(t, d.Deletion, "The server looks for what would be lost, and then asks the person.")
	first := app.asks(m.id)
	equal(t, first.Loss.IsEmpty(), true)
	equal(t, first.By.Machine+first.By.MachineName+first.By.Session, boss.id+"boss"+"me")
	equal(t, first.By.Title != "", true)
	again := me.describes("delete_machine", on(m.id))
	equal(t, again.Deletion, "The person has not answered yet.")
	equal(t, app.machine(m.id).Deletion.ID, first.ID)
	f.rounds(5)
	equal(t, app.machine(m.id).Deletion.ID, first.ID)
	m.open(app, "two") // the machine goes on

	// The person says no.
	equal(t, app.call("DELETE", "/api/machines/"+m.id+"/deletion").StatusCode, http.StatusOK)
	equal(t, me.describes("get_machine", on(m.id)).Deletion, "The person has said no: the machine stays.")
	me.must("delete_machine", on(m.id))
	second := app.asks(m.id)
	equal(t, second.ID != first.ID, true)
	equal(t, app.deletion(m.id, first.ID).refusedWith(), "other_loss")

	// They say yes to a loss that is not the one of now, so they are asked again.
	check(t, os.WriteFile(filepath.Join(repo, "newer"), nil, 0o600))
	app.deletes(m.id, second.ID)
	third := app.asks(m.id)
	equal(t, third.Confirms, second.ID)
	equal(t, third.By.Session, "me")
	equal(t, fmt.Sprint(third.Loss.Repos[0].Changes), "[?? newer]")
	equal(t, f.count("calls", "delete "+m.id), 0)
	app.deletes(m.id, third.ID)
	app.deleted(f, m.id)
	me.refused("There is no such machine", "get_machine", on(m.id))
	equal(t, len(app.archived()[0].Sessions), 2)
	if strings.Contains(s.log.String(), first.By.Title+`"`) && first.By.Title != "me" {
		t.Error("the log has a title")
	}
}

// asksToDelete sends the request of an agent on the machine of r.
func (r *testRunner) asksToDelete(id string) Machine {
	r.s.t.Helper()
	res := testApp{s: r.s, token: r.key}.call("POST", "/api/runner/machines/"+id+"/deletion", `{"by":{"session":"me","title":"Tidy \u0000up"}}`)
	equal(r.s.t, res.StatusCode, http.StatusOK)
	var got struct{ Machine Machine }
	check(r.s.t, json.Unmarshal([]byte(res.body), &got))
	return got.Machine
}

func (a testApp) asker() *testRunner {
	a.s.t.Helper()
	r := a.addMachine("boss").join()
	a.allow(r.id, true)
	return r
}

// An app hears that a deletion waits for the person, and when it does not any more, without asking for the list.
func TestAppHearsOfARequestToDelete(t *testing.T) {
	_, app, f := newBackendServer(t)
	boss := app.asker()
	d := app.deletionRunner(f, "box")
	d.serves()
	conn := app.connect(websocket.DialOptions{})
	hears := func(asks bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		for {
			_, record, err := conn.Read(ctx)
			check(t, err)
			var list struct{ Machines []namedMachine }
			check(t, json.Unmarshal(record, &list))
			if slices.Contains(list.Machines, namedMachine{ID: d.id, Name: "box", Asks: asks, ShortName: "box"}) {
				return
			}
		}
	}
	for range 2 {
		boss.asksToDelete(d.id)
		hears(true)
		equal(t, app.call("DELETE", "/api/machines/"+d.id+"/deletion").StatusCode, http.StatusOK)
		hears(false)
	}
	boss.asksToDelete(d.id)
	hears(true)
	app.deletes(d.id, app.asks(d.id).ID)
	hears(false)
}

// While the server looks, the machine is as before, and the person can still do all with it.
func TestRequestToDeleteIsInNobodysWay(t *testing.T) {
	s, app, f := newBackendServer(t)
	boss := app.asker()
	d := app.deletionRunner(f, "box")
	reached, goOn := make(chan struct{}), make(chan struct{})
	var holds atomic.Int32
	d.before = func(op string) {
		if op == "find_loss" {
			reached <- struct{}{}
			<-goOn
		} else {
			holds.Add(1)
		}
	}
	d.serves()
	first := boss.asksToDelete(d.id).Deletion
	equal(t, first.Step, stepChecking)
	equal(t, first.By.Title, "Tidy up")
	<-reached
	app.must(d.id, "start")
	equal(t, boss.asksToDelete(d.id).Deletion.ID, first.ID)
	equal(t, app.deletion(d.id, first.ID).refusedWith(), "other_loss") // the person has not seen the loss yet
	equal(t, app.order(d.id, "token").StatusCode, http.StatusOK)

	// The server restarts, and looks again.
	s.stop()
	s.start()
	goOn <- struct{}{}
	<-reached
	equal(t, app.machine(d.id).Deletion.ID, first.ID)
	goOn <- struct{}{}
	equal(t, app.asks(d.id).ID, first.ID)
	equal(t, holds.Load(), 0)

	// The person gives it up while the server looks, and then deletes the machine on their own.
	app.call("DELETE", "/api/machines/"+d.id+"/deletion")
	boss.asksToDelete(d.id)
	<-reached
	equal(t, app.call("DELETE", "/api/machines/"+d.id+"/deletion").StatusCode, http.StatusOK)
	goOn <- struct{}{}
	f.rounds(3)
	equal(t, app.machine(d.id).Deletion == nil, true)
	boss.asksToDelete(d.id)
	<-reached
	own := app.deletes(d.id, "")
	equal(t, own.Step == stepLooking && own.By != nil, true)
	equal(t, boss.asksToDelete(d.id).Deletion.ID, own.ID)
	go func() {
		for range reached { // the next looks
			goOn <- struct{}{}
		}
	}()
	goOn <- struct{}{}
	app.deleted(f, d.id)
}

// Nobody can look at these machines, or need not.
func TestRequestToDeleteWithoutALook(t *testing.T) {
	_, app, f := newBackendServer(t)
	boss := app.asker()

	// One that has never joined stays too.
	f.write("fault", "create begun fail always")
	id := app.create("new")
	d := boss.asksToDelete(id).Deletion
	equal(t, d.Step == stepAsking && d.Loss.IsEmpty(), true)
	f.rounds(3)
	f.remove("fault")
	app.reaches(id, stateJoining)
	equal(t, app.machine(id).Deletion.ID, d.ID)
	app.deletes(id, d.ID)
	app.deleted(f, id)

	// The runner does not come, the machine does not start, somebody shuts it down, or it is gone.
	silent := app.created(f, "silent")
	boss.asksToDelete(silent.id)
	equal(t, strings.Contains(app.asks(silent.id).Loss.Unchecked, "does not connect"), true)
	app.call("DELETE", "/api/machines/"+silent.id+"/deletion")
	app.must(silent.id, "stop")
	app.reaches(silent.id, stateStopped)
	f.write("fault", "start begun fail always")
	boss.asksToDelete(silent.id)
	equal(t, strings.Contains(app.asks(silent.id).Loss.Unchecked, "could not be started"), true)
	app.call("DELETE", "/api/machines/"+silent.id+"/deletion")
	f.remove("fault")
	app.must(silent.id, "start")
	app.reaches(silent.id, stateRunning)
	boss.asksToDelete(silent.id)
	app.must(silent.id, "stop")
	equal(t, strings.Contains(app.asks(silent.id).Loss.Unchecked, "was shut down"), true)
	app.call("DELETE", "/api/machines/"+silent.id+"/deletion")
	boss.asksToDelete(silent.id)
	f.remove(silent.id + ".json")
	equal(t, app.asks(silent.id).Loss.Unchecked != "", true)
	app.reaches(silent.id, stateGone)
	equal(t, app.has(silent.id), true)
	equal(t, f.count("calls", "delete "+silent.id), 0)
	app.deletes(silent.id, app.asks(silent.id).ID)
	eventually(t, 20*time.Second, "the yes takes it from the list", func() bool { return !app.has(silent.id) })
}

// The person says no and an agent asks again before the server has seen that the first request has ended.
func TestNextRequestToDeleteWaitsForTheRunnerAgain(t *testing.T) {
	s, app, f := newBackendServer(t)
	boss := app.asker()
	silent := app.created(f, "silent")
	boss.asksToDelete(silent.id)

	// The machine's row is locked, so that the server's question and the person's no come right after each other.
	ctx := context.Background()
	tx, err := s.db.Begin(ctx)
	check(t, err)
	t.Cleanup(func() { tx.Rollback(ctx) }) // the server could not stop otherwise
	_, err = tx.Exec(ctx, `SELECT FROM machines WHERE id = $1 FOR UPDATE`, silent.id)
	check(t, err)
	// The backend's list changes the row too, so each of the two is known by what it sets.
	waits := func(change string) func() bool {
		return func() (found bool) {
			_, err := tx.Exec(ctx, `SELECT pg_stat_clear_snapshot()`) // a transaction reads the same activity again otherwise
			check(t, err)
			check(t, tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock' AND strpos(query, 'UPDATE machines SET deletion = ' || $1) > 0)`, change).Scan(&found))
			return found
		}
	}
	eventually(t, 20*time.Second, "the server asks the person", waits("$3"))
	no := make(chan reply, 1)
	go func() { no <- app.call("DELETE", "/api/machines/"+silent.id+"/deletion") }()
	eventually(t, 5*time.Second, "the person says no", waits("NULL"))
	check(t, tx.Commit(ctx))
	equal(t, (<-no).StatusCode, http.StatusOK)
	equal(t, boss.asksToDelete(silent.id).Deletion.Step, stepChecking)

	f.rounds(5)
	equal(t, app.machine(silent.id).Deletion.Step, stepChecking)
	equal(t, strings.Contains(app.asks(silent.id).Loss.Unchecked, "does not connect"), true)
}

// An agent reads that the person has said no only if an agent had asked.
func TestAgentLearnsOnlyOfTheAnswerToAnAgent(t *testing.T) {
	_, app, f := newBackendServer(t)
	boss := app.asker()
	id := app.created(f, "box").id
	kept := func() bool {
		t.Helper()
		var got struct{ Kept bool }
		res := testApp{s: app.s, token: boss.key}.call("GET", "/api/runner/machines/"+id, "")
		check(t, json.Unmarshal([]byte(res.body), &got))
		return got.Kept
	}
	giveUp := func() {
		t.Helper()
		equal(t, app.call("DELETE", "/api/machines/"+id+"/deletion").StatusCode, http.StatusOK)
	}
	app.deletes(id, "")
	giveUp()
	equal(t, kept(), false)
	boss.asksToDelete(id)
	giveUp()
	equal(t, kept(), true)
	app.deletes(id, "")
	giveUp()
	equal(t, kept(), true)
	boss.asksToDelete(id)
	equal(t, kept(), false)
}

// Whatever happens in whatever order, no machine is deleted without the person's yes.
func TestRandomRequestsToDelete(t *testing.T) {
	s, app, f := newBackendServer(t)
	boss := app.asker()
	d := app.deletionRunner(f, "box")
	d.before = func(string) { time.Sleep(time.Duration(rand.IntN(50)) * time.Millisecond) }
	d.serves()
	app.sleepsAfter(d.id, `"never"`)
	path := "/api/machines/" + d.id + "/deletion"
	steps := map[string]func(){
		"request": func() { boss.asksToDelete(d.id) },
		"no":      func() { equal(t, app.call("DELETE", path).StatusCode, http.StatusOK) },
		"stop":    func() { app.must(d.id, "stop") },
		"start":   func() { app.must(d.id, "start") },
		"cut": func() {
			d.mu.Lock()
			last := d.last
			d.mu.Unlock()
			if last != nil {
				d.cut()
			}
		},
		"restart": func() { s.stop(); s.start() },
		"kill":    func() { check(t, s.proc.Process.Kill()); s.proc.Wait(); s.start() },
		"wait":    func() { time.Sleep(time.Second) },
	}
	names := []string{"request", "request", "request", "no", "stop", "start", "start", "cut", "restart", "kill", "wait"}
	var done []string
	for range 60 {
		name := names[rand.IntN(len(names))]
		done = append(done, name)
		steps[name]()
		time.Sleep(time.Duration(rand.IntN(200)) * time.Millisecond)
		if m := app.machine(d.id); m.Deletion.runs() || f.count("calls", "delete "+d.id) > 0 {
			t.Fatalf("the machine is being deleted after %v", done)
		}
	}
	t.Log(done)
	app.must(d.id, "start")
	boss.asksToDelete(d.id)
	asked := app.asks(d.id)
	d.mu.Lock()
	equal(t, len(d.archived), 0)
	d.mu.Unlock()
	app.deletes(d.id, asked.ID)
	eventually(t, 60*time.Second, "the machine is deleted after a yes", func() bool {
		machines := app.machines()
		at := slices.IndexFunc(machines, func(m Machine) bool { return m.ID == d.id })
		if at < 0 {
			return true
		}
		if now := machines[at].Deletion; now != nil && now.Step == stepAsking {
			app.deletes(d.id, now.ID)
		}
		return false
	})
}

func TestPagesShowTheRequestOfAnAgent(t *testing.T) {
	s, app, f := newBackendServer(t)
	boss := app.asker()
	d := app.deletionRunner(f, "box")
	reached, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	d.before = func(op string) {
		if op == "find_loss" {
			once.Do(func() { close(reached); <-goOn })
		}
	}
	d.serves()
	pages := s.openPages("ada")
	path := "/machines/" + d.id + "/deletion"
	boss.asksToDelete(d.id)
	<-reached
	pages.open("/", "An agent asks you to delete it")
	equal(t, pages.open(path, "The session “", "Tidy up", "boss", "asks you to delete this machine", "nothing without your yes").Header.Get("Refresh"), "3")
	close(goOn)
	first := app.asks(d.id)
	asks := pages.open(path, "Tidy up", "asks you to delete this machine", "found nothing that would be lost")
	equal(t, strings.Contains(asks.body, "and lose this"), false)
	equal(t, asks.Header.Get("Refresh"), "")
	pages.refuses(refusedOtherName, path, "confirm", first.ID)
	pages.goes("/machines/"+d.id, path+"/cancel")
	equal(t, app.machine(d.id).Deletion == nil, true)

	d.loss = Loss{Sessions: []LostSession{{ID: "one", Transcript: true, Work: []LostWork{}}}}
	boss.asksToDelete(d.id)
	app.asks(d.id)
	asks = pages.open(path, "Tidy up", "and lose this?", "Its transcript is only on this machine.")
	pages.goes(path, path, "name", "box", "confirm", confirmField.FindStringSubmatch(asks.body)[1])
	app.deleted(f, d.id)
}

func TestTextOfWhatNeedsAMachine(t *testing.T) {
	for _, n := range []int{1, 3, 50} {
		var needs []need
		for i := range n {
			needs = append(needs, need{"process", fmt.Sprint("session", i), strings.Repeat("é", 40*i)})
		}
		b, err := json.Marshal(refusedNeeded(needs))
		check(t, err)
		if len(b) > 1024 { // what a runner reads (wire.ReadRefusal)
			t.Errorf("%d needs take %d bytes", n, len(b))
		}
		equal(t, strings.Contains(string(b), "in session session0"), true)
	}
}
