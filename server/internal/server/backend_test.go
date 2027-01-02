package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// backendFiles is the folder of a fake backend, whose main.go says what is in it.
type backendFiles struct {
	t   *testing.T
	dir string
}

// newBackendServer starts a server with a fake backend, and signs in an app.
func newBackendServer(t *testing.T, more ...string) (*testServer, testApp, backendFiles) {
	t.Helper()
	f := backendFiles{t, t.TempDir()}
	env := map[string]string{"HYPERSPANNER_BACKEND": fakeBackend, "FAKE_BACKEND_DIR": f.dir}
	for i := 0; i < len(more); i += 2 {
		env[more[i]] = more[i+1]
	}
	s := newServerWith(t, "ada", env)
	return s, s.signIn("ada", "Mac"), f
}

func (f backendFiles) read(name string) string {
	text, _ := os.ReadFile(filepath.Join(f.dir, name))
	return string(text)
}

func (f backendFiles) write(name, text string) {
	f.t.Helper()
	check(f.t, os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0o600))
}

func (f backendFiles) remove(name string) {
	f.t.Helper()
	check(f.t, os.Remove(filepath.Join(f.dir, name)))
}

// count returns how often the file has this line.
func (f backendFiles) count(file, line string) (n int) {
	for got := range strings.Lines(f.read(file)) {
		if strings.TrimSpace(got) == line {
			n++
		}
	}
	return n
}

// rounds waits until the server has begun to call list so many times more.
func (f backendFiles) rounds(n int) {
	f.t.Helper()
	want := f.count("calls", "list") + n
	eventually(f.t, 20*time.Second, "the server calls list", func() bool { return f.count("calls", "list") >= want })
}

func (f backendFiles) hangs(step string) {
	f.t.Helper()
	eventually(f.t, 10*time.Second, "the backend hangs", func() bool { return f.count("hanging", step) == 1 })
	f.remove("hanging")
}

// power is what the backend's infrastructure says about a machine.
func (f backendFiles) power(id string) string {
	var m struct{ State string }
	json.Unmarshal([]byte(f.read(id+".json")), &m)
	return m.State
}

// setPower is somebody who starts or stops a machine without the server.
// The fake backend can write the file at the same time, so each has a name of its own for the new one.
func (f backendFiles) setPower(id, state string) {
	f.write(id+".json.set", fmt.Sprintf(`{"id":%q,"state":%q}`, id, state))
	check(f.t, os.Rename(filepath.Join(f.dir, id+".json.set"), filepath.Join(f.dir, id+".json")))
}

func (a testApp) create(name string) string {
	a.s.t.Helper()
	res := a.call("POST", "/api/machines", fmt.Sprintf(`{"name":%q,"size":{}}`, name))
	equal(a.s.t, res.StatusCode, http.StatusOK)
	var got struct {
		Machine Machine
		Token   *string
	}
	check(a.s.t, json.Unmarshal([]byte(res.body), &got))
	equal(a.s.t, got.Token == nil, true)
	equal(a.s.t, *got.Machine.State, stateCreating)
	return got.Machine.ID
}

func (a testApp) machine(id string) Machine {
	a.s.t.Helper()
	for _, m := range a.machines() {
		if m.ID == id {
			return m
		}
	}
	a.s.t.Fatalf("there is no machine %s", id)
	return Machine{}
}

func (a testApp) reaches(id, state string) Machine {
	a.s.t.Helper()
	var m Machine
	eventually(a.s.t, 15*time.Second, "the machine is "+state, func() bool { m = a.machine(id); return m.is(state) })
	return m
}

func (a testApp) order(id, what string) reply {
	a.s.t.Helper()
	return a.call("POST", "/api/machines/"+id+"/"+what)
}

func (a testApp) must(id, what string) {
	a.s.t.Helper()
	equal(a.s.t, a.order(id, what).StatusCode, http.StatusOK)
}

// boots plays the service on a new machine, which joins with what the backend has given it.
func (a testApp) boots(f backendFiles, id string) *testRunner {
	a.s.t.Helper()
	address, token, _ := strings.Cut(f.read(id+".token"), "\n")
	equal(a.s.t, address, a.s.url)
	return testMachine{a.s, id, token}.join()
}

func (a testApp) created(f backendFiles, name string) *testRunner {
	a.s.t.Helper()
	id := a.create(name)
	a.reaches(id, stateJoining)
	runner := a.boots(f, id)
	a.reaches(id, stateRunning)
	return runner
}

func TestCreatedMachine(t *testing.T) {
	s, app, f := newBackendServer(t, "HYPERSPANNER_PROXMOX_TOKEN", "of another backend")
	f.write("fault", "create begun hang")
	id := app.create("box")
	f.hangs("begun")
	path := "/api/machines/" + id

	// The entry is there at once, and nothing takes the machine away from the backend.
	m := app.machine(id)
	equal(t, *m.Size, Size{4, 8192, 40})
	equal(t, *m.Backend, "fake-backend")
	equal(t, *m.Wanted, stateRunning)
	equal(t, m.Error == nil, true)
	equal(t, app.order(id, "token").refusedWith(), "creating")
	equal(t, app.call("DELETE", path).refusedWith(), "exists")
	equal(t, app.call("PATCH", path, `{"reachesOthers":true}`).StatusCode, http.StatusOK)

	// The backend gets its own variables only.
	var names []string
	for line := range strings.Lines(f.read("env")) {
		name, _, _ := strings.Cut(line, "=")
		names = append(names, name)
	}
	slices.Sort(names)
	equal(t, strings.Join(names, " "), "FAKE_BACKEND_DIR")

	s.stop()
	s.start()
	app.reaches(id, stateJoining)
	equal(t, strings.Contains(f.read(id+".json"), `"size":{"cpus":4,"diskGiB":40,"memoryMiB":8192}`), true)
	var left float64
	check(t, s.db.QueryRow(context.Background(), `SELECT extract(epoch FROM token_expires - now()) / 60 FROM machines WHERE id = $1`, id).Scan(&left))
	equal(t, left > 58 && left <= 60, true)

	runner := app.boots(f, id).connect()
	m = app.machine(id)
	equal(t, m.is(stateRunning) && m.Connected && m.ReachesOthers, true)

	app.must(id, "stop")
	app.reaches(id, stateStopped)
	equal(t, f.power(id), stateStopped)
	app.must(id, "start")
	app.reaches(id, stateRunning)
	equal(t, f.power(id), stateRunning)
	equal(t, app.call("DELETE", path).refusedWith(), "exists")

	// A new token of the person is for any computer, as for a machine that joined with a command.
	app.newToken(id).join()
	m = app.machine(id)
	equal(t, m.is(stateRunning) && !m.ReachesOthers, true)
	equal(t, refusedWith(runner.tryConnect()), "unknown_key")

	size := app.call("POST", "/api/machines", `{"name":"big","size":{"cpus":16,"diskGiB":100}}`)
	equal(t, strings.Contains(size.body, `"size":{"cpus":16,"memoryMiB":8192,"diskGiB":100}`), true)
	for body, code := range map[string]string{
		`{"name":"x","size":{"cpus":-1}}`: "bad_size", `{"name":"x","size":{"diskGiB":99999999999}}`: "bad_request",
		`{"name":"","size":{}}`: "bad_name", `{"name":"x","size":4}`: "bad_request",
	} {
		equal(t, app.call("POST", "/api/machines", body).refusedWith(), code)
	}
}

// Each action goes wrong at each of its steps, in each way, and the machine still gets there.
func TestFaultsOfABackend(t *testing.T) {
	for _, how := range []string{"fail", "exit", "restart", "kill"} {
		t.Run(how, func(t *testing.T) {
			s, app, f := newBackendServer(t)
			// goesWrong has the next action go wrong at the step, after order has asked for it.
			goesWrong := func(id func() string, action, step string) {
				t.Helper()
				if action != "create" && step == "done" && (how == "fail" || how == "exit") {
					// It has worked, which the next list shows, so the error may end before anybody sees it.
					f.write("fault", action+" "+step+" "+how)
					id()
					eventually(t, 10*time.Second, "the action fails", func() bool { return f.read("fault") == "" })
					return
				}
				if how == "fail" || how == "exit" {
					f.write("fault", action+" "+step+" "+how+" always")
					m := id()
					want := map[string]string{"fail": "it failed at " + step + " with the token ", "exit": "exit status 1"}[how]
					eventually(t, 10*time.Second, "the app gets the error", func() bool {
						got := app.machine(m).Error
						return got != nil && strings.Contains(*got, want) && strings.Contains(*got, "at "+step)
					})
					n := f.count("calls", action+" "+m)
					eventually(t, 10*time.Second, "the server tries again", func() bool { return f.count("calls", action+" "+m) > n })
					f.remove("fault")
					return
				}
				f.write("fault", action+" "+step+" hang")
				id()
				f.hangs(step)
				if how == "restart" {
					s.stop()
				} else {
					check(t, s.proc.Process.Kill())
					s.proc.Wait()
				}
				s.start()
			}
			var last string
			for _, step := range []string{"begun", "made", "started", "done"} {
				goesWrong(func() string { last = app.create(step); return last }, "create", step)
				app.reaches(last, stateJoining)
				app.allow(last, true)
				app.boots(f, last)
				m := app.reaches(last, stateRunning)
				equal(t, m.Error == nil && m.ReachesOthers, true)
				creates := f.count("calls", "create "+last)
				f.rounds(3)
				equal(t, f.count("calls", "create "+last), creates)
				equal(t, f.count("clones", last), 1)
				equal(t, app.machine(last).ReachesOthers, true)
			}
			for _, step := range []string{"begun", "done"} {
				for action, state := range map[string]string{"stop": stateStopped, "start": stateRunning} {
					// Whichever comes first, the machine is not there yet.
					if app.machine(last).is(state) {
						app.must(last, map[string]string{"stop": "start", "start": "stop"}[action])
						app.reaches(last, map[string]string{"stop": stateRunning, "start": stateStopped}[action])
					}
					goesWrong(func() string { app.must(last, action); return last }, action, step)
					eventually(t, 10*time.Second, "the machine is as wanted", func() bool {
						m := app.machine(last)
						return m.is(state) && m.Error == nil && f.power(last) == state
					})
				}
			}
			equal(t, f.read("overlaps"), "")
			for _, line := range strings.Split(s.log.String(), "\n") {
				if _, after, ok := strings.Cut(line, "with the token "); ok && !strings.HasPrefix(after, "[removed]") && strings.Contains(line, "create") {
					t.Fatalf("the log has a token: %s", line)
				}
			}
		})
	}
}

// An action that fails only after the next list does not keep the server from taking over the state.
func TestSlowFailureOfABackend(t *testing.T) {
	_, app, f := newBackendServer(t)
	id := app.created(f, "box").id
	app.must(id, "stop")
	app.reaches(id, stateStopped)
	f.write("fault", "start begun late always")
	app.must(id, "start")
	eventually(t, 10*time.Second, "the start fails", func() bool { return app.machine(id).Error != nil })
	f.setPower(id, stateRunning)
	equal(t, app.reaches(id, stateRunning).Error == nil, true)
}

// A start whose answer is lost is not somebody else's, whose machine the server would let run.
func TestStopAfterAStartWithoutAnswer(t *testing.T) {
	s, app, f := newBackendServer(t)
	id := app.created(f, "box").id
	app.must(id, "stop")
	app.reaches(id, stateStopped)
	f.write("fault", "start done hang")
	app.must(id, "start")
	f.hangs("done")
	app.must(id, "stop")
	s.stop()
	s.start()
	eventually(t, 10*time.Second, "the machine is stopped", func() bool { return f.power(id) == stateStopped })
	f.rounds(3)
	equal(t, *app.machine(id).Wanted, stateStopped)

	f.setPower(id, stateRunning)
	app.reaches(id, stateRunning)
	f.rounds(3)
	equal(t, *app.machine(id).Wanted, stateRunning)
}

// A machine can join before the backend's answer has come.
func TestMachineJoinsBeforeTheCreateEnds(t *testing.T) {
	s, app, f := newBackendServer(t)
	f.write("fault", "create done hang")
	id := app.create("box")
	f.hangs("done")
	runner := app.boots(f, id).connect()
	app.reaches(id, stateRunning)
	s.stop()
	s.start()
	f.rounds(3)
	equal(t, f.count("calls", "create "+id), 1)
	check(t, runner.tryConnect())
}

func TestMachineThatDoesNotJoin(t *testing.T) {
	s, app, f := newBackendServer(t)
	id := app.create("box")
	app.reaches(id, stateJoining)
	old := f.read(id + ".token")
	f.rounds(2)
	equal(t, f.count("calls", "create "+id), 1)

	s.sql(`UPDATE machines SET token_expires = now() WHERE id = $1`, id)
	eventually(t, 10*time.Second, "the machine gets another token", func() bool { return f.read(id+".token") != old })
	m := app.reaches(id, stateJoining)
	equal(t, strings.Contains(*m.Error, "has not joined"), true)

	// Somebody cuts its power before it joins, and only another create gives it a token that works.
	f.setPower(id, stateStopped)
	eventually(t, 10*time.Second, "the server creates it again", func() bool { return f.count("calls", "create "+id) == 3 })
	app.reaches(id, stateJoining)
	app.boots(f, id)
	equal(t, app.reaches(id, stateRunning).Error == nil, true)
	equal(t, f.count("clones", id), 1)
}

func TestListOfABackend(t *testing.T) {
	_, app, f := newBackendServer(t)
	id := app.created(f, "box").id
	other := app.created(f, "other").id
	f.setPower("unknown", stateRunning)

	// A list that fails or is not complete says nothing.
	file := f.read(id + ".json")
	for _, how := range []string{"fail", "exit"} {
		f.write("fault", "list begun "+how+" always")
		f.rounds(1)
		f.remove(id + ".json")
		f.rounds(3)
		equal(t, app.machine(id).is(stateRunning), true)
		f.write(id+".json", file)
		f.remove("fault")
		f.rounds(2)
	}

	f.remove(id + ".json")
	app.reaches(id, stateGone)
	f.rounds(3)
	for _, what := range []string{"start", "stop", "token"} {
		equal(t, app.order(id, what).refusedWith(), "gone")
	}
	equal(t, app.deletion(id, "").refusedWith(), "gone")
	equal(t, app.machine(other).is(stateRunning), true)
	equal(t, f.count("clones", id), 1)

	// It can come back, as after somebody took it out of the pool for a while.
	f.write(id+".json", file)
	app.reaches(id, stateRunning)
	f.remove(id + ".json")
	app.reaches(id, stateGone)
	equal(t, app.call("DELETE", "/api/machines/"+id).StatusCode, http.StatusNoContent)
	equal(t, app.call("DELETE", "/api/machines/"+id).StatusCode, http.StatusNoContent)
	equal(t, len(app.machines()), 1)
	f.rounds(2)
	equal(t, f.power("unknown"), stateRunning)
	for line := range strings.Lines(f.read("calls")) {
		if strings.Contains(line, "unknown") || strings.HasPrefix(line, "delete") {
			t.Errorf("the server has called %s", line)
		}
	}
}

func TestMostMachines(t *testing.T) {
	s, app, f := newBackendServer(t, "HYPERSPANNER_MAX_MACHINES", "2")
	app.addMachine("joins with a command")
	answers := make(chan reply, 8)
	for i := range cap(answers) {
		go func() { answers <- app.call("POST", "/api/machines", fmt.Sprintf(`{"name":"box %d","size":{}}`, i)) }()
	}
	made := 0
	for range cap(answers) {
		if res := <-answers; res.StatusCode == http.StatusOK {
			made++
		} else {
			equal(t, res.refusedWith(), "too_many")
		}
	}
	equal(t, made, 2)
	app.addMachine("joins with a command too")

	// A machine that is gone counts until the person removes it.
	var id string
	for _, m := range app.machines() {
		if m.Backend != nil {
			id = m.ID
		}
	}
	app.reaches(id, stateJoining)
	f.remove(id + ".json")
	app.reaches(id, stateGone)
	equal(t, app.call("POST", "/api/machines", `{"name":"x","size":{}}`).refusedWith(), "too_many")
	equal(t, app.call("DELETE", "/api/machines/"+id).StatusCode, http.StatusNoContent)
	app.create("next")

	s.stop()
	delete(s.env, "HYPERSPANNER_MAX_MACHINES")
	s.start()
	for i := range 8 {
		app.create(fmt.Sprint("more ", i))
	}
	equal(t, app.call("POST", "/api/machines", `{"name":"x","size":{}}`).refusedWith(), "too_many")
}

func TestMachinesWithoutABackend(t *testing.T) {
	s, app, f := newBackendServer(t)
	joined := app.addMachine("box").join().id
	made := app.created(f, "made").id
	equal(t, reflect.DeepEqual(app.machine(joined).backendFields, backendFields{}), true)
	refuse := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			equal(t, app.order(id, "start").refusedWith(), "no_backend")
			equal(t, app.order(id, "stop").refusedWith(), "no_backend")
		}
		equal(t, app.order("nonsense", "stop").refusedWith(), "no_machine")
	}
	refuse(joined)

	// Another backend, whose list does not have the machine, leaves it alone.
	link := filepath.Join(t.TempDir(), "another-backend")
	check(t, os.Symlink(fakeBackend, link))
	s.stop()
	s.env["HYPERSPANNER_BACKEND"] = link
	s.start()
	refuse(joined, made)
	equal(t, app.machine(made).is(stateRunning), true)

	s.stop()
	delete(s.env, "HYPERSPANNER_BACKEND")
	s.start()
	refuse(joined, made)
	equal(t, app.call("POST", "/api/machines", `{"name":"x","size":{}}`).refusedWith(), "no_backend")
	equal(t, app.deletion(joined, "").refusedWith(), "no_backend")
	lost := app.deletes(made, "")
	equal(t, lost.Step == stepAsking && lost.Loss.Forgets && strings.Contains(lost.Loss.Unchecked, `"fake-backend"`), true)
	equal(t, app.deletion(made, "nonsense").refusedWith(), "other_loss")
	equal(t, app.has(made), true)

	// What the person has confirmed for a server without the backend does not delete the machine on one that has it.
	s.stop()
	s.env["HYPERSPANNER_BACKEND"] = fakeBackend
	s.start()
	equal(t, app.deletion(made, lost.ID).refusedWith(), "other_loss")
	s.stop()
	delete(s.env, "HYPERSPANNER_BACKEND")
	s.start()
	equal(t, app.deletion(made, lost.ID).StatusCode, http.StatusNoContent)
	equal(t, f.power(made), stateRunning)
	equal(t, app.call("DELETE", "/api/machines/"+joined).StatusCode, http.StatusNoContent)
}

// Requests, deletions, faults, restarts and people who use the infrastructure directly, in any order.
// No runner connects, so a deletion asks the person, unless the machine has never joined.
func TestRandomOrdersForMachines(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("the seed is %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	pick := func(from ...string) string { return from[random.IntN(len(from))] }
	s, app, f := newBackendServer(t)
	joined := map[string]bool{}
	wanted := map[string]string{}
	var ids, deleted []string
	create := func() string {
		id := app.create("box")
		wanted[id] = stateRunning
		return id
	}
	for range 3 {
		ids = append(ids, create())
	}
	// A machine that is being deleted can be removed at any moment.
	find := func(id string) *Machine {
		for _, m := range app.machines() {
			if m.ID == id {
				return &m
			}
		}
		return nil
	}
	order := func(id, what, state string) {
		t.Helper()
		if res := app.order(id, what); res.StatusCode == http.StatusOK {
			wanted[id] = state
		} else if code := res.refusedWith(); code != "deleting" && code != "no_machine" {
			t.Fatalf("%s: %d %s", what, res.StatusCode, res.body)
		}
	}
	remove := func(id, confirm string) {
		t.Helper()
		res := app.deletion(id, confirm)
		if code := res.refusedWith(); res.StatusCode == http.StatusOK {
			wanted[id] = stateRunning // the server has to look at it
		} else if code != "other_loss" && code != "no_machine" && code != "gone" {
			t.Fatalf("the deletion is answered with %d %s", res.StatusCode, res.body)
		}
	}
	// cancel returns false if it is too late.
	cancel := func(id string) bool {
		t.Helper()
		res := app.call("DELETE", "/api/machines/"+id+"/deletion")
		if code := res.refusedWith(); res.StatusCode != http.StatusOK && code != "deleting" && code != "no_machine" {
			t.Fatalf("the end of the deletion is answered with %d %s", res.StatusCode, res.body)
		}
		return res.StatusCode == http.StatusOK
	}
	join := func(id string) {
		if m := find(id); !joined[id] && m != nil && m.is(stateJoining) {
			_, token, _ := strings.Cut(f.read(id+".token"), "\n")
			joined[id] = s.exchangeToken(token).StatusCode == http.StatusOK
		}
	}
	for range 200 {
		at := random.IntN(len(ids))
		id := ids[at]
		m := find(id)
		if m == nil {
			deleted = append(deleted, id)
			ids[at] = create()
			continue
		}
		switch random.IntN(12) {
		case 0, 1:
			order(id, "start", stateRunning)
		case 2, 3:
			order(id, "stop", stateStopped)
		case 4:
			f.write("fault", pick("create", "start", "stop", "list", "delete")+" "+pick("begun", "made", "started", "done")+" "+pick("fail", "exit"))
		case 5:
			if f.power(id) != "" && !m.Deletion.runs() {
				f.setPower(id, pick(stateRunning, stateStopped))
				wanted[id] = "" // a machine that somebody has started goes on, so it depends on what the server saw
			}
		case 6:
			if random.IntN(3) == 0 {
				s.stop()
				s.start()
			}
		case 7:
			join(id)
		case 8, 9:
			remove(id, "")
		case 10:
			if m.Deletion != nil && m.Deletion.Step == stepAsking {
				remove(id, m.Deletion.ID)
			}
		case 11:
			if m.Deletion != nil && random.IntN(3) == 0 {
				cancel(id)
			}
		}
		time.Sleep(time.Duration(random.IntN(150)) * time.Millisecond)
	}
	os.Remove(filepath.Join(f.dir, "fault"))
	for _, id := range ids {
		if random.IntN(2) == 0 || !cancel(id) {
			eventually(t, 60*time.Second, "the machine is deleted", func() bool {
				m := find(id)
				if m != nil && m.Deletion == nil {
					remove(id, "")
				} else if m != nil && m.Deletion.Step == stepAsking {
					remove(id, m.Deletion.ID)
				}
				return m == nil
			})
			deleted = append(deleted, id)
			continue
		}
		if wanted[id] == "" {
			f.rounds(3) // it takes over what somebody has done before the last order
			wanted[id] = pick(stateRunning, stateStopped)
			app.must(id, map[string]string{stateRunning: "start", stateStopped: "stop"}[wanted[id]])
		}
		for !joined[id] {
			app.reaches(id, stateJoining)
			join(id)
		}
		eventually(t, 15*time.Second, "the machine is as wanted", func() bool {
			m := app.machine(id)
			return *m.Wanted == wanted[id] && m.is(wanted[id]) && m.Error == nil && f.power(id) == wanted[id]
		})
		equal(t, f.count("clones", id), 1)
	}
	// A deleted machine stays deleted. Without any other, the server would not call list.
	app.create("last")
	f.rounds(3)
	for _, id := range deleted {
		equal(t, f.power(id), "")
		equal(t, f.count("clones", id) <= 1, true)
	}
	t.Logf("deleted machines: %d, and left: %d", len(deleted), len(app.machines()))
	equal(t, f.read("overlaps"), "")
}
