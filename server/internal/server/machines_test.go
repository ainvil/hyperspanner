package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// testMachine is a machine on the server, with the token for its runner.
type testMachine struct {
	s     *testServer
	id    string
	token string
}

func (a testApp) addMachine(name string) testMachine {
	a.s.t.Helper()
	return a.machineWithToken(a.call("POST", "/api/machines", fmt.Sprintf(`{"name":%q}`, name)))
}

func (a testApp) newToken(id string) testMachine {
	a.s.t.Helper()
	return a.machineWithToken(a.call("POST", "/api/machines/"+id+"/token"))
}

func (a testApp) machineWithToken(res reply) testMachine {
	a.s.t.Helper()
	equal(a.s.t, res.StatusCode, http.StatusOK)
	var got struct {
		Machine Machine
		Token   string
	}
	check(a.s.t, json.Unmarshal([]byte(res.body), &got))
	return testMachine{a.s, got.Machine.ID, got.Token}
}

func (a testApp) machines() []Machine {
	a.s.t.Helper()
	var list struct{ Machines []Machine }
	check(a.s.t, json.Unmarshal([]byte(a.call("GET", "/api/machines").body), &list))
	return list.Machines
}

// reach opens a connection to the machine.
func (a testApp) reach(machine string) (*wire.Conn, error) {
	return a.s.dial("/api/machines/"+machine+"/connect", a.token)
}

func (a testApp) mustReach(machine string) *wire.Conn {
	a.s.t.Helper()
	conn, err := a.reach(machine)
	check(a.s.t, err)
	return conn
}

// dial opens a WebSocket that sends pings, as an app and a runner do.
func (s *testServer) dial(path, secret string) (*wire.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := wire.Dial(ctx, s.url+path, secret)
	if err != nil {
		return nil, err
	}
	pinging, stop := context.WithCancel(context.Background())
	go conn.KeepPinging(pinging)
	s.t.Cleanup(func() {
		stop()
		conn.End(nil)
	})
	return conn, nil
}

func (s *testServer) exchangeToken(token string) reply {
	s.t.Helper()
	body, _ := json.Marshal(map[string]string{"token": token})
	req, err := http.NewRequest("POST", s.url+"/api/runner/join", bytes.NewReader(body))
	check(s.t, err)
	return do(s.t, http.DefaultClient, req)
}

// testRunner has a runner's key, and the test plays the runner.
type testRunner struct {
	s    *testServer
	id   string
	key  string
	conn *wire.Conn
	// welcome is the server's answer to the hello.
	welcome struct {
		T, Version, SHA256 string
		Asleep             bool
		Machine            namedMachine
	}
	v        int // the version in its hello, or 0 for the newest
	apps     chan connectRecord
	lost     chan error
	plugins  atomic.Pointer[[]wire.LinkedPlugin] // the newest list
	projects atomic.Int32                        // counts how often the server has said that the projects have changed
}

type connectRecord struct {
	T, ID, App string
	Machine    namedMachine
}

func (r *testRunner) readPlugins() {
	req, _ := http.NewRequest("GET", r.s.url+"/api/runner/plugins", nil)
	req.Header.Set("Authorization", "Bearer "+r.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var q struct{ Plugins []wire.LinkedPlugin }
	if json.NewDecoder(res.Body).Decode(&q) == nil && res.StatusCode == http.StatusOK {
		r.plugins.Store(&q.Plugins)
	}
}

// findFolder answers as a runner on a machine with every folder but /none.
func findFolder(folder string) map[string]any {
	if folder == "/none" {
		return map[string]any{"error": "the folder /none does not exist"}
	}
	return map[string]any{"folder": strings.Replace(folder, "~", "/home/ada", 1)}
}

func (m testMachine) join() *testRunner {
	m.s.t.Helper()
	res := m.s.exchangeToken(m.token)
	equal(m.s.t, res.StatusCode, http.StatusOK)
	var got struct {
		Key     string
		Machine struct{ ID string }
	}
	check(m.s.t, json.Unmarshal([]byte(res.body), &got))
	equal(m.s.t, got.Machine.ID, m.id)
	return &testRunner{s: m.s, id: m.id, key: got.Key}
}

// tryConnect returns once the server counts the machine as connected, which is only after its welcome.
func (r *testRunner) tryConnect() error {
	conn, err := r.s.dial("/api/runner/control", r.key)
	if err != nil {
		return err
	}
	if err := conn.WriteRecord(map[string]any{"t": "hello", "v": cmp.Or(r.v, 2), "version": "test"}); err != nil {
		return err
	}
	if err := conn.ReadRecord(context.Background(), &r.welcome); err != nil {
		return err
	}
	apps, lost := make(chan connectRecord, 100), make(chan error, 1)
	r.conn, r.apps, r.lost = conn, apps, lost
	connected := make(chan error, 1)
	settle := func(err error) {
		select {
		case connected <- err:
		default:
		}
	}
	go func() {
		for {
			var q struct {
				connectRecord
				Folder string
			}
			if err := conn.ReadRecord(context.Background(), &q); err != nil {
				lost <- err
				settle(err)
				return
			}
			switch q.T {
			case "plugins":
				r.readPlugins()
			case "projects": // it sets up none
				r.projects.Add(1)
				settle(nil) // the server says this to each runner as soon as it counts the machine as connected
			case "folder":
				answer := findFolder(q.Folder)
				answer["t"], answer["id"] = "folder", q.ID
				conn.WriteRecord(answer)
			default:
				apps <- q.connectRecord
			}
		}
	}()
	return <-connected
}

func (r *testRunner) connect() *testRunner {
	r.s.t.Helper()
	check(r.s.t, r.tryConnect())
	return r
}

func (r *testRunner) answer(id string) (*wire.Conn, error) {
	return r.s.dial("/api/runner/connect/"+id, r.key)
}

// joined returns both ends of a connection from the app to the runner.
func (r *testRunner) joined(app testApp) (atApp, atRunner *wire.Conn) {
	r.s.t.Helper()
	opened := make(chan *wire.Conn, 1)
	go func() {
		q := <-r.apps
		for q.T == "sleep" { // the server can ask that at any time
			q = <-r.apps
		}
		conn, err := r.answer(q.ID)
		if err != nil {
			r.s.t.Error(err)
		}
		opened <- conn
	}()
	return app.mustReach(r.id), <-opened
}

func refusedWith(err error) string {
	var why *wire.Refusal
	if errors.As(err, &why) {
		return why.Code
	}
	return fmt.Sprint(err)
}

// within fails if the call takes longer.
func within[T any](t *testing.T, limit time.Duration, what string, call func() T) (result T) {
	t.Helper()
	done := make(chan T, 1)
	go func() { done <- call() }()
	select {
	case result = <-done:
	case <-time.After(limit):
		t.Fatalf("not within %v: %s", limit, what)
	}
	return result
}

// ends returns how the stream ends, which has to be soon.
func ends(t *testing.T, conn *wire.Conn) error {
	t.Helper()
	return within(t, time.Second, "the connection ends", func() error {
		_, err := io.ReadAll(conn)
		return err
	})
}

func TestTokenOfAMachine(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")

	m := app.addMachine("box")
	got := make(chan reply, 10)
	var exchanges sync.WaitGroup
	for range cap(got) {
		exchanges.Go(func() { got <- s.exchangeToken(m.token) })
	}
	exchanges.Wait()
	close(got)
	worked := 0
	for res := range got {
		if res.StatusCode == http.StatusOK {
			worked++
			if strings.Contains(s.log.String(), m.token) {
				t.Error("the log has the token")
			}
		} else {
			equal(t, res.refusedWith(), "bad_token")
		}
	}
	equal(t, worked, 1)

	late := app.addMachine("late")
	s.sql(`UPDATE machines SET token_expires = token_expires - interval '9 minutes 50 seconds' WHERE id = $1`, late.id)
	late.join()
	late = app.newToken(late.id)
	s.sql(`UPDATE machines SET token_expires = token_expires - interval '10 minutes' WHERE id = $1`, late.id)
	equal(t, s.exchangeToken(late.token).refusedWith(), "bad_token")

	// Only the newest token works, and none of a removed machine.
	first, second := app.newToken(m.id), app.newToken(m.id)
	equal(t, s.exchangeToken(first.token).refusedWith(), "bad_token")
	equal(t, app.call("DELETE", "/api/machines/"+m.id).StatusCode, http.StatusNoContent)
	equal(t, s.exchangeToken(second.token).refusedWith(), "bad_token")
	equal(t, app.call("POST", "/api/machines/"+m.id+"/token").refusedWith(), "no_machine")
	equal(t, s.exchangeToken("").refusedWith(), "bad_request")

	// The database and the log have neither a token nor a key.
	last := app.addMachine("last")
	runner := last.join().connect()
	open := app.addMachine("open")
	var dump string
	check(t, s.db.QueryRow(context.Background(), `SELECT string_agg(machines::text, '') FROM machines`).Scan(&dump))
	for name, value := range map[string]string{"used token": last.token, "token": open.token, "key": runner.key} {
		if strings.Contains(s.log.String(), value) || strings.Contains(dump, value) {
			t.Errorf("the log or the database has the %s", name)
		}
	}
}

func TestTokenOfAPersonWhoLeftTheList(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runner, waiting := app.addMachine("box").join(), app.addMachine("new")
	s.stop()
	s.env["HYPERSPANNER_ALLOWED_SUBS"] = ""
	s.start()
	equal(t, s.exchangeToken(waiting.token).refusedWith(), "bad_token")
	equal(t, refusedWith(runner.tryConnect()), "not_allowed")
}

func TestNewTokenReplacesTheKey(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	old := app.addMachine("box").join().connect()
	atApp, atRunner := old.joined(app)

	m := app.newToken(old.id)
	equal(t, m.id, old.id)
	equal(t, app.machines()[0].Connected, true) // until the token is used
	equal(t, app.machines()[0].UnusedToken, true)

	replaced := m.join().connect() // at once, although the old runner was there
	equal(t, websocket.CloseStatus(within(t, time.Second, "the old runner is lost", func() error { return <-old.lost })), 4001)
	equal(t, websocket.CloseStatus(ends(t, atRunner)), 4001)
	equal(t, ends(t, atApp), nil)
	equal(t, refusedWith(old.tryConnect()), "unknown_key")
	equal(t, len(app.machines()), 1)
	equal(t, app.machines()[0].UnusedToken, false)
	replaced.joined(app)
}

func TestLostDatabase(t *testing.T) {
	s := newServer(t, "ada")
	box := s.signIn("ada", "Mac").addMachine("box").join()
	s.stop()
	s.sql(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	s.start()
	_, asHost := s.dial("/api/plugin-host/control", "the-key-of-a-plugin-host")
	for _, err := range []error{box.tryConnect(), asHost} {
		equal(t, refusedWith(err), "unknown_key")
		if !strings.Contains(err.Error(), "the server's database was lost, or restored from a backup") {
			t.Errorf("the refusal does not name this case: %v", err)
		}
	}
}

func TestMachinesOfAPerson(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Alan's Mac")
	runner := ada.addMachine("box").join().connect()
	ada.addMachine("other")
	path := "/api/machines/" + runner.id

	// Another person gets nothing of it.
	equal(t, len(alan.machines()), 0)
	equal(t, alan.call("PATCH", path, `{"name":"mine"}`).refusedWith(), "no_machine")
	equal(t, alan.call("DELETE", path).refusedWith(), "no_machine")
	equal(t, alan.call("POST", path+"/token").refusedWith(), "no_machine")
	_, err := alan.reach(runner.id)
	equal(t, refusedWith(err), "no_machine")
	equal(t, len(runner.apps), 0)

	equal(t, ada.call("PATCH", path, `{"name":"new name"}`).StatusCode, http.StatusOK)
	for body, code := range map[string]string{
		``: "bad_request", `{}`: "bad_name", `{"name":"a\nb"}`: "bad_name", `{"name":"` + strings.Repeat("x", 101) + `"}`: "bad_name",
	} {
		equal(t, ada.call("PATCH", path, body).refusedWith(), code)
		equal(t, ada.call("POST", "/api/machines", body).refusedWith(), code)
	}
	list := ada.machines()
	equal(t, len(list), 2)
	equal(t, list[0].Name, "new name")
	equal(t, list[0].Connected, true)
	equal(t, list[1].Connected, false)
	_, err = ada.reach(list[1].ID)
	equal(t, refusedWith(err), "not_connected")
	_, err = ada.reach("nonsense")
	equal(t, refusedWith(err), "no_machine")
}

func TestAppFollowsTheMachines(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Alan's Mac")
	box := ada.addMachine("box")
	conn, other := ada.welcomed(websocket.DialOptions{}), alan.welcomed(websocket.DialOptions{})
	next := func(conn *websocket.Conn) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, record, err := conn.Read(ctx)
		check(t, err)
		for range 4 { // the plugins, the projects, and the requests for both
			_, _, err = conn.Read(ctx)
			check(t, err)
		}
		return string(record)
	}
	named := func(machines ...string) string {
		return `{"machines":[` + strings.Join(machines, ",") + `],"t":"machines"}`
	}
	first := `{"id":"` + box.id + `","name":"box","shortName":"box","setup":null}`
	equal(t, next(conn), named(first))
	second := ada.addMachine("second")
	equal(t, next(conn), named(first, `{"id":"`+second.id+`","name":"second","shortName":"second","setup":null}`))
	equal(t, ada.call("PATCH", "/api/machines/"+second.id, `{"name":"new"}`).StatusCode, http.StatusOK)
	equal(t, next(conn), named(first, `{"id":"`+second.id+`","name":"new","shortName":"second","setup":null}`))
	equal(t, ada.call("DELETE", "/api/machines/"+box.id).StatusCode, http.StatusNoContent)
	equal(t, next(conn), named(`{"id":"`+second.id+`","name":"new","shortName":"second","setup":null}`))

	// Another person hears only of their own.
	equal(t, next(other), named())
	own := alan.addMachine("own")
	equal(t, next(other), named(`{"id":"`+own.id+`","name":"own","shortName":"own","setup":null}`))
}

func TestJoinedConnection(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Ada's Mac")
	runner, other := app.addMachine("box").join().connect(), app.addMachine("other").join().connect()

	t.Run("carries everything in both directions", func(t *testing.T) {
		atApp, atRunner := runner.joined(app)
		for _, ends := range [][2]*wire.Conn{{atApp, atRunner}, {atRunner, atApp}} {
			sent := make([]byte, 5<<20)
			rand.NewChaCha8([32]byte{}).Read(sent)
			go func() {
				for rest := sent; len(rest) > 0; {
					n := min(len(rest), rand.IntN(100<<10))
					ends[0].Write(rest[:n])
					rest = rest[n:]
				}
			}()
			got := make([]byte, len(sent))
			_, err := io.ReadFull(ends[1], got)
			check(t, err)
			equal(t, sha256.Sum256(got), sha256.Sum256(sent))
		}
	})
	t.Run("ends on both sides", func(t *testing.T) {
		for _, end := range []func(*wire.Conn){
			func(c *wire.Conn) { c.Close() },
			func(c *wire.Conn) { c.End(nil) }, // without a close
		} {
			atApp, atRunner := runner.joined(app)
			end(atApp)
			equal(t, ends(t, atRunner), nil)
			atApp, atRunner = runner.joined(app)
			atRunner.Write([]byte("the last words"))
			end(atRunner)
			got := within(t, time.Second, "the app's side ends", func() string { b, _ := io.ReadAll(atApp); return string(b) })
			equal(t, got, "the last words")
		}
		equal(t, len(runner.lost), 0)
	})
	t.Run("needs an ID made for the machine, which works once", func(t *testing.T) {
		reached := make(chan *wire.Conn, 1)
		go func() { conn, _ := app.reach(runner.id); reached <- conn }()
		q := <-runner.apps
		equal(t, q.T, "connect")
		equal(t, q.App, "Ada's Mac")
		_, err := other.answer(q.ID)
		equal(t, refusedWith(err), "no_call")
		_, err = s.dial("/api/runner/connect/"+q.ID, app.token)
		equal(t, refusedWith(err), "unknown_key")
		_, err = runner.answer(q.ID)
		check(t, err)
		_, err = runner.answer(q.ID)
		equal(t, refusedWith(err), "no_call")
		if <-reached == nil {
			t.Fatal("the app is not connected")
		}
	})
	t.Run("says if the machine does not answer", func(t *testing.T) {
		began := time.Now()
		_, err := app.reach(runner.id)
		equal(t, refusedWith(err), "no_answer")
		if took := time.Since(began); took < 9*time.Second || took > 12*time.Second {
			t.Errorf("the server gave up after %v", took)
		}
		_, err = runner.answer((<-runner.apps).ID)
		equal(t, refusedWith(err), "no_call")
	})
	t.Run("ends with the app", func(t *testing.T) {
		old := s.signIn("ada", "Old Mac")
		atApp, atRunner := runner.joined(old)
		waiting := make(chan error, 1)
		go func() { _, err := old.reach(runner.id); waiting <- err }()
		<-runner.apps
		equal(t, app.call("DELETE", "/api/apps/"+old.id).StatusCode, http.StatusNoContent)
		equal(t, websocket.CloseStatus(ends(t, atApp)), 4001)
		equal(t, ends(t, atRunner), nil)
		equal(t, refusedWith(within(t, time.Second, "the app is refused", func() error { return <-waiting })), "removed")
	})
}

func TestRemoveMachine(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runner, stays := app.addMachine("box").join().connect(), app.addMachine("other").join().connect()
	atApp, atRunner := runner.joined(app)
	stuckApp, stuckRunner := runner.joined(app)
	go stuckRunner.Write(make([]byte, 50<<20)) // nobody reads it
	time.Sleep(500 * time.Millisecond)
	waiting := make(chan error, 1)
	go func() { _, err := app.reach(runner.id); waiting <- err }()
	join := <-runner.apps

	equal(t, app.call("DELETE", "/api/machines/"+runner.id).StatusCode, http.StatusNoContent)
	deadline := time.Now().Add(time.Second)
	equal(t, websocket.CloseStatus(within(t, time.Until(deadline), "the runner is lost", func() error { return <-runner.lost })), 4001)
	equal(t, websocket.CloseStatus(ends(t, atRunner)), 4001)
	equal(t, websocket.CloseStatus(ends(t, atApp)), 4004)
	equal(t, refusedWith(within(t, time.Until(deadline), "the app is refused", func() error { return <-waiting })), "not_connected")
	within(t, time.Until(deadline), "the stuck runner is lost", func() error { _, err := io.ReadAll(stuckRunner); return err })
	if time.Now().After(deadline) {
		t.Error("it took longer than a second")
	}
	ends(t, stuckApp)

	_, err := runner.answer(join.ID)
	equal(t, refusedWith(err), "removed")
	equal(t, refusedWith(runner.tryConnect()), "removed")
	_, err = app.reach(runner.id)
	equal(t, refusedWith(err), "no_machine")
	equal(t, len(app.machines()), 1)
	equal(t, app.call("DELETE", "/api/machines/"+runner.id).StatusCode, http.StatusNoContent)
	stays.joined(app)
}

// TestRemoveMachineWhileConnecting finds connections that open between the check of the key and the removal.
func TestRemoveMachineWhileConnecting(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	for range 15 {
		runner := app.addMachine("box").join().connect()
		go func() {
			for q := range runner.apps {
				go runner.answer(q.ID)
			}
		}()
		var connecting sync.WaitGroup
		for i := range 8 {
			connecting.Go(func() {
				time.Sleep(time.Duration(i) * time.Millisecond)
				conn, err := app.reach(runner.id)
				if err != nil {
					return // refused already
				}
				ended := make(chan struct{})
				go func() { io.ReadAll(conn); close(ended) }()
				select {
				case <-ended:
				case <-time.After(2 * time.Second):
					t.Error("a connection to a removed machine stays open")
				}
			})
		}
		time.Sleep(time.Duration(rand.IntN(10)) * time.Millisecond)
		equal(t, app.call("DELETE", "/api/machines/"+runner.id).StatusCode, http.StatusNoContent)
		connecting.Wait()
	}
}

func TestTwoRunnersWithOneKey(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	first := app.addMachine("box").join().connect()
	clone := &testRunner{s: s, id: first.id, key: first.key}
	equal(t, app.machines()[0].SameKey, false)
	equal(t, refusedWith(clone.tryConnect()), "same_key")
	equal(t, app.machines()[0].SameKey, true)
	equal(t, app.machines()[0].Connected, true)
	equal(t, len(first.lost), 0)
	first.joined(app)

	first.conn.Close()
	<-first.lost
	clone.connect()

	// A runner whose network was cut does not answer, and the new one takes its place.
	m := app.addMachine("cut")
	cut := m.join()
	silent := testApp{s, "", cut.key}.connectDeafTo("/api/runner/control")
	defer silent.Close()
	began := time.Now()
	cut.connect()
	equal(t, app.machines()[1].SameKey, false)
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the new runner waited for %v", took)
	}
	cut.joined(app)

	app.newToken(first.id).join()
	equal(t, app.machines()[0].SameKey, false)
}

func TestSameKeyEndsWithTheRetries(t *testing.T) {
	now := time.Now()
	rs := runners{refused: map[string]time.Time{"still there": now.Add(-time.Minute), "gone": now.Add(-2 * time.Minute)}}
	for id, want := range map[string]bool{"still there": true, "gone": false, "never": false} {
		m := Machine{ID: id}
		rs.describe(&m)
		equal(t, m.SameKey, want)
	}
}

func (r *testRunner) says(record string) {
	r.s.t.Helper()
	check(r.s.t, r.conn.WriteRecord(json.RawMessage(record)))
}

func TestUpdateOfARunner(t *testing.T) {
	s := newServer(t, "ada, alan")
	app := s.signIn("ada", "Mac")
	r := app.addMachine("box").join().connect()
	equal(t, r.welcome.Version, "dev")
	equal(t, r.welcome.Machine, namedMachine{ID: r.id, Name: "box"})
	equal(t, r.welcome.SHA256, fmt.Sprintf("%x", sha256.Sum256([]byte(releaseFiles[linuxArchive]))))
	equal(t, app.machines()[0].Update, nil)
	shows := func(what string, want Update) {
		t.Helper()
		eventually(t, time.Second, what, func() bool {
			got := app.machines()[0].Update
			return got != nil && *got == want
		})
	}

	// While the runner restarts, an app hears that it updates itself.
	atApp, atRunner := r.joined(app)
	r.says(`{"t":"of a later version"}`)
	r.says(`{"t":"update","version":"two"}`)
	shows("the update runs", Update{Version: "two"})
	r.conn.End(nil)
	atRunner.End(nil)
	err := within(t, time.Second, "the app loses the machine", func() error {
		_, err := io.ReadAll(atApp)
		return err
	})
	check(t, err)
	eventually(t, time.Second, "the machine is not connected", func() bool { return !app.machines()[0].Connected })
	shows("the update still runs", Update{Version: "two"})
	_, err = app.reach(r.id)
	equal(t, refusedWith(err), "updating")
	equal(t, app.call("POST", "/api/machines/"+r.id+"/update").refusedWith(), "updating")

	// It comes back, and tells how it went.
	r.connect()
	equal(t, app.machines()[0].Update, nil)
	r.says(`{"t":"update","version":"two","error":"no luck"}`)
	shows("the update has failed", Update{"two", "no luck"})

	// Only its person can have it try again.
	equal(t, s.signIn("alan", "Mac").call("POST", "/api/machines/"+r.id+"/update").refusedWith(), "no_machine")
	equal(t, len(r.apps), 0)
	equal(t, app.call("POST", "/api/machines/"+r.id+"/update").StatusCode, http.StatusNoContent)
	equal(t, within(t, time.Second, "the runner hears it", func() connectRecord { return <-r.apps }).T, "update")

	// A machine that is off still shows the error.
	r.conn.End(nil)
	eventually(t, time.Second, "the machine is not connected", func() bool { return !app.machines()[0].Connected })
	shows("the error", Update{"two", "no luck"})
	_, err = app.reach(r.id)
	equal(t, refusedWith(err), "not_connected")
}

func TestUpdateEndsIfTheRunnerStaysAway(t *testing.T) {
	now := time.Now()
	rs := runners{updates: map[string]runnerUpdate{
		"connected": {Update{Version: "two"}, time.Time{}},
		"away":      {Update{Version: "two"}, now.Add(-90 * time.Second)},
		"gone":      {Update{Version: "two"}, now.Add(-3 * time.Minute)},
	}}
	for id, want := range map[string]bool{"connected": true, "away": true, "gone": false, "never": false} {
		m := Machine{ID: id}
		rs.describe(&m)
		equal(t, m.Update != nil, want)
		equal(t, rs.updating(id), want)
	}
}

// TestSlowReader has one side of each direction not read for longer than the limit for a ping.
func TestSlowReader(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runner := app.addMachine("box").join().connect()
	a1, r1 := runner.joined(app)
	a2, r2 := runner.joined(app)
	quickApp, quickRunner := runner.joined(app)
	go io.Copy(quickRunner, quickRunner) // an echo

	before := s.memory()
	const size = 200 << 20
	var sent [2]atomic.Int64
	for i, ends := range [][2]*wire.Conn{{r1, a1}, {a2, r2}} {
		from := ends[0]
		go io.Copy(io.Discard, from) // it takes in the server's pings
		go func() {
			piece := make([]byte, 1<<20)
			for range size / len(piece) {
				if _, err := from.Write(piece); err != nil {
					t.Error(err)
					return
				}
				sent[i].Add(int64(len(piece)))
			}
		}()
	}
	var most int64
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		most = max(most, s.memory())
		within(t, time.Second, "another connection goes on", func() error {
			quickApp.Write([]byte("x"))
			_, err := io.ReadFull(quickApp, make([]byte, 1))
			return err
		})
	}
	for i := range sent {
		if n := sent[i].Load(); n > size/2 {
			t.Fatalf("the sender could send %d MiB to a side that reads nothing", n>>20)
		}
	}
	// Both are still connected, and nothing is lost.
	for _, conn := range []*wire.Conn{a1, r2} {
		n, err := io.Copy(io.Discard, io.LimitReader(conn, size))
		check(t, err)
		equal(t, n, size)
		most = max(most, s.memory())
	}
	t.Logf("the server's memory went from %d to at most %d MiB", before>>20, most>>20)
	if most-before > 30<<20 {
		t.Errorf("the server's memory grew by %d MiB", (most-before)>>20)
	}
}

// memory returns the size of the server's process.
func (s *testServer) memory() int64 {
	s.t.Helper()
	return memoryOf(s.t, s.proc.Process.Pid)
}

func TestStopWhileJoined(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runner := app.addMachine("box").join().connect()
	atApp, atRunner := runner.joined(app)
	check(t, s.proc.Process.Signal(syscall.SIGTERM))
	lost := func() error { return <-runner.lost }
	for _, err := range []error{within(t, time.Second, "the runner is lost", lost), ends(t, atApp), ends(t, atRunner)} {
		equal(t, websocket.CloseStatus(err), websocket.StatusServiceRestart)
	}
}
