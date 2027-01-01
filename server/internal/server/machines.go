package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

const (
	// answerTimeout is how long a runner has to open the connection for an app, and to say hello.
	answerTimeout = 10 * time.Second
	// probeTimeout is how long a connected runner has to show that it is there, if another one comes with its key.
	probeTimeout = 2 * time.Second
	// sameKeyFor is how long an app sees that a runner was refused with refusedSameKey.
	// That runner tries again once a minute, so the app sees it until the runner has given up.
	sameKeyFor = 90 * time.Second
	// updatingFor is how long a machine without a connection counts as updating.
	// A new runner has a minute to reach the server, and then the old one starts again.
	updatingFor = 2 * time.Minute
)

// The reasons for which the server ends one side of a joined connection after the other.
var (
	closeOther     = websocket.CloseError{Code: websocket.StatusGoingAway, Reason: "the other side has ended"}
	closeUpdating  = websocket.CloseError{Code: websocket.StatusGoingAway, Reason: refusedUpdating.Code}
	closeNoMachine = websocket.CloseError{Code: 4004, Reason: refusedNoMachine.Code}
)

func (s *server) listMachines(w http.ResponseWriter, r *http.Request, app App) {
	machines, err := s.store.machines(r.Context(), app.owner)
	if err != nil {
		fail(w, err)
		return
	}
	for i := range machines {
		s.runners.describe(&machines[i])
	}
	answer(w, http.StatusOK, map[string]any{"machines": machines})
}

func (s *server) addMachine(w http.ResponseWriter, r *http.Request, app App) {
	name, err := readName(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	token := newSecret()
	m, err := s.store.addMachine(r.Context(), app.owner, name, token)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner)
	slog.Info("machine added", "machine", m.ID, "name", m.Name, "by", app.ID)
	answer(w, http.StatusOK, map[string]any{"machine": m, "token": token})
}

// renewToken is for a machine that was set up anew, or whose last token ended.
func (s *server) renewToken(w http.ResponseWriter, r *http.Request, app App) {
	token := newSecret()
	m, err := s.store.renewToken(r.Context(), app.owner, r.PathValue("id"), token)
	if err != nil {
		fail(w, err)
		return
	}
	s.runners.describe(&m)
	slog.Info("machine gets a new token", "machine", m.ID, "name", m.Name, "by", app.ID)
	answer(w, http.StatusOK, map[string]any{"machine": m, "token": token})
}

func (s *server) renameMachine(w http.ResponseWriter, r *http.Request, app App) {
	name, err := readName(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	m, err := s.store.renameMachine(r.Context(), app.owner, r.PathValue("id"), name)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner)
	s.runners.describe(&m)
	slog.Info("machine renamed", "machine", m.ID, "name", m.Name, "by", app.ID)
	answer(w, http.StatusOK, map[string]any{"machine": m})
}

func readName(w http.ResponseWriter, r *http.Request) (string, error) {
	var q struct{ Name string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		return "", refusedRequest
	}
	if !wire.ValidName(q.Name) {
		return "", refusedName
	}
	return q.Name, nil
}

func (s *server) removeMachine(w http.ResponseWriter, r *http.Request, app App) {
	// If the caller goes away meanwhile, the removed machine still loses its connections.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	m, err := s.store.removeMachine(ctx, app.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	s.conns.end(m.ID, closeRemoved)
	s.changes.tell(app.owner) // also of its mods, which stay, and whose links have ended
	slog.Info("machine removed", "machine", m.ID, "name", m.Name, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}

// joinRunner exchanges a token for a key. It ends the connections that a runner has opened with the machine's last key.
func (s *server) joinRunner(w http.ResponseWriter, r *http.Request) {
	var q struct{ Token string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil || q.Token == "" {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	key := newSecret()
	m, err := s.store.takeToken(ctx, q.Token, key, s.Allowed)
	if err != nil {
		fail(w, err)
		return
	}
	s.conns.end(m.ID, closeReplaced)
	s.runners.forgetRefusal(m.ID)
	slog.Info("machine joined", "machine", m.ID, "name", m.Name)
	answer(w, http.StatusOK, map[string]any{"key": key, "machine": map[string]string{"id": m.ID, "name": m.Name}})
}

// runnerLink is the control connection of a runner.
type runnerLink struct {
	*link
	ready chan struct{} // closed once the runner has said hello
	asked sync.Map      // a chan found for each question about a folder, by its ID
}

// answers says whether the runner is there.
func (c *runnerLink) answers() bool {
	ctx, cancel := context.WithTimeout(c.ctx, probeTimeout)
	defer cancel()
	select {
	case <-c.ready:
		return c.conn.Ping(ctx, probeTimeout) == nil
	case <-ctx.Done():
		return false
	}
}

// runners has the control connection of each machine's runner.
type runners struct {
	mu   sync.Mutex
	open map[string]*runnerLink // by the machine's ID
	// refused has the time at which a second runner with the machine's key was refused last.
	refused map[string]time.Time
	// updates has what each runner said last about its update, on its last connection.
	updates map[string]runnerUpdate
}

type runnerUpdate struct {
	Update
	lost time.Time // the end of the runner's connection, or zero while it is open
}

// running says whether the runner updates itself now.
func (u runnerUpdate) running() bool {
	return u.Version != "" && u.Error == "" && (u.lost.IsZero() || time.Since(u.lost) < updatingFor)
}

// describe fills in what the database does not know.
func (rs *runners) describe(m *Machine) {
	m.Connected = rs.get(m.ID) != nil
	rs.mu.Lock()
	defer rs.mu.Unlock()
	at, ok := rs.refused[m.ID]
	m.SameKey = ok && time.Since(at) < sameKeyFor
	if u := rs.updates[m.ID]; u.Error != "" || u.running() {
		m.Update = &u.Update
	}
}

// noteUpdate keeps what the runner at the end of c says about its update. An empty one means that it has said nothing yet.
func (rs *runners) noteUpdate(machine string, c *runnerLink, update Update) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.open[machine] != c {
		return // another runner has taken its place
	}
	if rs.updates == nil {
		rs.updates = map[string]runnerUpdate{}
	}
	rs.updates[machine] = runnerUpdate{Update: update}
}

func (rs *runners) updating(machine string) bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.updates[machine].running()
}

// forgetRefusal is for a machine that has a new key.
func (rs *runners) forgetRefusal(machine string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	delete(rs.refused, machine)
}

// claim makes c the connection of its machine, unless another one answers.
func (rs *runners) claim(machine string, c *runnerLink) error {
	for {
		rs.mu.Lock()
		if rs.open == nil {
			rs.open = map[string]*runnerLink{}
		}
		last := rs.open[machine]
		if last == nil || last.ctx.Err() != nil {
			rs.open[machine] = c
			rs.mu.Unlock()
			return nil
		}
		rs.mu.Unlock()
		if last.answers() {
			rs.mu.Lock()
			if rs.refused == nil {
				rs.refused = map[string]time.Time{}
			}
			rs.refused[machine] = time.Now()
			rs.mu.Unlock()
			return refusedSameKey
		}
		last.end(errors.New("it did not answer, and another runner with its key came"))
	}
}

func (rs *runners) leave(machine string, c *runnerLink) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.open[machine] != c {
		return
	}
	delete(rs.open, machine)
	if u, ok := rs.updates[machine]; ok {
		u.lost = time.Now()
		rs.updates[machine] = u
	}
}

// get returns nil if the machine is not connected.
func (rs *runners) get(machine string) *runnerLink {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	c := rs.open[machine]
	if c == nil || c.ctx.Err() != nil {
		return nil
	}
	select {
	case <-c.ready:
		return c
	default:
		return nil
	}
}

func (s *server) checkRunner(r *http.Request) func() error {
	return func() error { _, err := s.authorizeRunner(r); return err }
}

func (s *server) runnerControl(w http.ResponseWriter, r *http.Request, m Machine) {
	l, err := s.newLink(m.ID, s.checkRunner(r))
	if err != nil {
		fail(w, err)
		return
	}
	defer l.close()
	c := &runnerLink{link: l, ready: make(chan struct{})}
	if err := s.runners.claim(m.ID, c); err != nil {
		slog.Warn("a second runner has the machine's key", "machine", m.ID, "name", m.Name)
		fail(w, err)
		return
	}
	defer s.runners.leave(m.ID, c)
	if err := l.accept(w, r); err != nil {
		slog.Warn("no WebSocket", "machine", m.ID, "error", err)
		return
	}
	var hello struct {
		T       string
		V       int
		Version string
	}
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	if err := l.conn.ReadRecord(ctx, &hello); err != nil || hello.T != "hello" {
		slog.Warn("a runner did not say hello", "machine", m.ID, "error", err)
		l.end(websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "the first record has to be the hello"})
		return
	}
	// Forget what the last connection said. A runner says again if its update runs or has failed.
	s.runners.noteUpdate(m.ID, c, Update{})
	welcome := s.welcome()
	if s.runnerSHA256 != "" {
		welcome["sha256"] = s.runnerSHA256
	}
	if err := l.conn.WriteRecord(welcome); err != nil {
		l.end(err)
		return
	}
	close(c.ready)
	slog.Info("machine connected", "machine", m.ID, "name", m.Name, "protocol", hello.V, "version", hello.Version)
	go s.tellMods(l, m.ID)
	s.readRunner(c, m)
	slog.Info("machine lost", "machine", m.ID, "name", m.Name, "why", context.Cause(l.ctx))
}

// readRunner takes up what the runner says, until its connection ends.
func (s *server) readRunner(c *runnerLink, m Machine) {
	for {
		var q struct{ T, Version, ID, Folder, Error string }
		if err := c.conn.ReadRecord(context.Background(), &q); err != nil {
			c.end(err)
			return
		}
		if q.T == "folder" {
			if answer, ok := c.asked.LoadAndDelete(q.ID); ok {
				answer.(chan found) <- found{q.Folder, q.Error}
			}
		}
		if q.T != "update" {
			continue
		}
		s.runners.noteUpdate(m.ID, c, Update{q.Version, q.Error})
		if q.Error == "" {
			slog.Info("machine updates itself", "machine", m.ID, "name", m.Name, "version", q.Version)
		} else {
			slog.Warn("machine could not update itself", "machine", m.ID, "name", m.Name, "version", q.Version, "error", q.Error)
		}
	}
}

// updateMachine has the runner try an update again that has failed.
func (s *server) updateMachine(w http.ResponseWriter, r *http.Request, app App) {
	m, err := s.store.machine(r.Context(), app.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	c := s.runners.get(m.ID)
	if c == nil || c.conn.WriteRecord(map[string]any{"t": "update"}) != nil {
		fail(w, s.notConnected(m))
		return
	}
	slog.Info("machine has to try its update again", "machine", m.ID, "name", m.Name, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}

// notConnected is the refusal for a machine whose runner is not there.
func (s *server) notConnected(m Machine) error {
	if s.runners.updating(m.ID) {
		return refusedUpdating
	}
	return refusedNotConnected
}

// call is an app that waits for a machine's runner.
type call struct {
	machine string
	runner  chan *link
	gone    chan struct{} // closed once the app does not wait any more
}

type calls struct {
	mu      sync.Mutex
	waiting map[string]*call // by the ID that the runner gets
}

func (cs *calls) add(machine string) (id string, c *call) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.waiting == nil {
		cs.waiting = map[string]*call{}
	}
	id, c = newSecret(), &call{machine, make(chan *link), make(chan struct{})}
	cs.waiting[id] = c
	return id, c
}

// take returns the call with this ID once, and only to the machine that it was made for.
func (cs *calls) take(id, machine string) *call {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c := cs.waiting[id]
	if c == nil || c.machine != machine {
		return nil
	}
	delete(cs.waiting, id)
	return c
}

func (cs *calls) end(id string, c *call) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.waiting, id)
	close(c.gone)
}

// connectMachine joins an app to the runner of one of its person's machines.
func (s *server) connectMachine(w http.ResponseWriter, r *http.Request, app App) {
	m, err := s.store.machine(r.Context(), app.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	l, err := s.newLink(app.ID, s.checkApp(r))
	if err != nil {
		fail(w, err)
		return
	}
	defer l.close()
	runner, err := s.callRunner(r, l, m, app.Name)
	if err != nil {
		fail(w, err)
		return
	}
	defer runner.end(closeOther)
	if err := l.accept(w, r); err != nil {
		slog.Warn("no WebSocket", "app", app.ID, "error", err)
		return
	}
	slog.Info("app reaches a machine", "app", app.ID, "machine", m.ID)
	var passing sync.WaitGroup
	pass := func(to, from *wire.Conn) {
		_, err := io.Copy(to, from) // with a buffer of 32 KiB
		slog.Debug("nothing more to pass on", "app", app.ID, "machine", m.ID, "error", err)
		s.endBoth(l, runner, m)
	}
	passing.Go(func() { pass(l.conn, runner.conn) })
	passing.Go(func() { pass(runner.conn, l.conn) })
	select {
	case <-l.ctx.Done():
	case <-runner.ctx.Done():
	}
	s.endBoth(l, runner, m)
	passing.Wait()
	slog.Info("app leaves a machine", "app", app.ID, "machine", m.ID)
}

// endBoth ends what has not ended yet of a joined connection, and tells the app why the runner's side ended.
func (s *server) endBoth(app, runner *link, m Machine) {
	why := closeOther
	if s.runners.updating(m.ID) {
		why = closeUpdating
	}
	switch context.Cause(runner.ctx) {
	case closeRemoved:
		why = closeNoMachine // not removed, which the app would take for itself
	case closeStop:
		why = closeStop
	}
	app.end(why)
	runner.end(closeOther)
}

// callRunner has the machine's runner open a connection for the app that waits with l.
func (s *server) callRunner(r *http.Request, l *link, m Machine, app string) (*link, error) {
	c := s.runners.get(m.ID)
	if c == nil {
		return nil, s.notConnected(m)
	}
	id, waiting := s.calls.add(m.ID)
	defer s.calls.end(id, waiting)
	if err := c.conn.WriteRecord(map[string]any{"t": "connect", "id": id, "app": app}); err != nil {
		return nil, s.notConnected(m)
	}
	select {
	case runner := <-waiting.runner:
		return runner, nil
	case <-time.After(answerTimeout):
		return nil, refusedNoAnswer
	case <-c.ctx.Done():
		return nil, s.notConnected(m)
	case <-r.Context().Done():
		return nil, refusedRequest // nobody is there to read it
	case <-l.ctx.Done():
		if err := s.checkApp(r)(); err != nil {
			return nil, err
		}
		return nil, refusedStop
	}
}

// connectRunner is the connection that a runner opens for an app.
func (s *server) connectRunner(w http.ResponseWriter, r *http.Request, m Machine) {
	l, err := s.newLink(m.ID, s.checkRunner(r))
	if err != nil {
		fail(w, err)
		return
	}
	defer l.close()
	waiting := s.calls.take(r.PathValue("id"), m.ID)
	if waiting == nil {
		fail(w, refusedNoCall)
		return
	}
	if err := l.accept(w, r); err != nil {
		slog.Warn("no WebSocket", "machine", m.ID, "error", err)
		return
	}
	select {
	case waiting.runner <- l:
		<-l.ctx.Done() // connectMachine passes its stream on
	case <-waiting.gone:
		l.end(closeOther)
	}
}
