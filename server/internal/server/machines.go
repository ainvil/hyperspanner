package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

const (
	// answerTimeout is how long a runner has to open the connection that it is asked for, and to say hello.
	answerTimeout = 10 * time.Second
	// probeTimeout is how long a connected runner has to show that it is there, if another one comes with its key.
	probeTimeout = 2 * time.Second
	// sameKeyFor is how long an app sees that a runner was refused with refusedSameKey.
	// That runner tries again once a minute, so the app sees it until the runner has given up.
	sameKeyFor = 90 * time.Second
	// updatingFor is how long a machine without a connection counts as updating.
	// A new runner has a minute to reach the server, and then the old one starts again.
	updatingFor = 2 * time.Minute
	// fromMachines is the version of a runner's protocol from which on the runner tells a machine that connects from an app.
	fromMachines = 2
	// runsParts is the one from which on a runner runs the machine parts of plugins.
	runsParts = 3
	// servesPorts is the one from which on a runner looks at what a connection is for, and can connect to a port.
	servesPorts = 4
	// knowsPlugins is the one from which on a runner can tell that a plugin asks for something.
	knowsPlugins = 5
	// servesSSH is the one from which on a runner starts an sshd for a connection.
	servesSSH = 6
	// sendsOutput is the one from which on a runner sends the output of the scripts of projects.
	sendsOutput = 7
)

// The reasons for which the server ends one side of a joined connection after the other.
var (
	closeOther        = websocket.CloseError{Code: websocket.StatusGoingAway, Reason: "the other side has ended"}
	closeUpdating     = websocket.CloseError{Code: websocket.StatusGoingAway, Reason: refusedUpdating.Code}
	closeNoMachine    = websocket.CloseError{Code: 4004, Reason: refusedNoMachine.Code}
	closeNoPermission = websocket.CloseError{Code: wire.CloseRefused, Reason: refusedNoPermission.Code}
)

func (s *server) listMachines(w http.ResponseWriter, r *http.Request, app App) {
	machines, err := s.machinesOf(r.Context(), app)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machines": machines})
}

func (s *server) machinesOf(ctx context.Context, app App) ([]Machine, error) {
	machines, err := s.store.machines(ctx, app.owner)
	for i := range machines {
		s.describe(&machines[i])
	}
	return machines, err
}

// addMachine adds a machine that joins with a command, or has the backend create one if the request has a size.
func (s *server) addMachine(w http.ResponseWriter, r *http.Request, app App) {
	var q struct {
		Name string
		Size *Size
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	if q.Size != nil {
		m, err := s.createMachine(r.Context(), app.owner, app.ID, "", q.Name, *q.Size)
		answerMachine(w, m, err)
		return
	}
	m, token, err := s.addJoining(r.Context(), app, q.Name)
	answerToken(w, m, token, err)
}

// answerMachine answers with a machine, or with why there is none.
func answerMachine(w http.ResponseWriter, m Machine, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machine": m})
}

func answerToken(w http.ResponseWriter, m Machine, token string, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machine": m, "token": token})
}

// addJoining adds a machine that joins with the token that it returns.
func (s *server) addJoining(ctx context.Context, app App, name string) (m Machine, token string, err error) {
	if !wire.ValidName(name) {
		return m, "", refusedName
	}
	token = newSecret()
	m, err = s.store.addMachine(ctx, app.owner, name, token)
	if err != nil {
		return m, "", err
	}
	s.changes.tell(app.owner)
	s.tellMachineEvent(machineCreated, m)
	slog.Info("machine added", "machine", m.ID, "name", m.Name, "by", app.ID)
	return m, token, nil
}

func (s *server) renewToken(w http.ResponseWriter, r *http.Request, app App) {
	m, token, err := s.renewMachineToken(r.Context(), app, r.PathValue("id"))
	answerToken(w, m, token, err)
}

// renewMachineToken is for a machine that was set up anew, or whose last token ended.
func (s *server) renewMachineToken(ctx context.Context, app App, id string) (m Machine, token string, err error) {
	token = newSecret()
	m, err = s.store.machine(ctx, app.owner, id)
	// The backend gives a new machine its token, which another one would end.
	if err == nil && m.is(stateCreating, stateJoining) {
		err = refusedCreating
	} else if err == nil && m.is(stateGone) {
		err = refusedGone
	} else if err == nil && m.Deletion.runs() {
		err = refusedDeleting
	}
	if err == nil {
		m, err = s.store.renewToken(ctx, app.owner, m.ID, token)
	}
	if err != nil {
		return m, "", err
	}
	s.describe(&m)
	slog.Info("machine gets a new token", "machine", m.ID, "name", m.Name, "by", app.ID)
	return m, token, nil
}

// machineChange has what a request changes about a machine. It leaves out the rest.
type machineChange struct {
	Name          *string
	ReachesOthers *bool           // whether its runner can connect to the person's other machines
	SleepAfter    json.RawMessage // after what time it goes to sleep
}

func (s *server) changeMachine(w http.ResponseWriter, r *http.Request, app App) {
	var q machineChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	m, err := s.applyMachineChange(r.Context(), app, r.PathValue("id"), q)
	answerMachine(w, m, err)
}

func (s *server) applyMachineChange(ctx context.Context, app App, id string, q machineChange) (Machine, error) {
	if q.Name == nil && q.ReachesOthers == nil && q.SleepAfter == nil || q.Name != nil && !wire.ValidName(*q.Name) {
		return Machine{}, refusedName
	}
	// If the caller goes away meanwhile, a machine without the permission still loses its connections.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	m, err := s.store.machine(ctx, app.owner, id)
	var after *sleepTime
	if err == nil && q.SleepAfter != nil {
		if !s.backend.has(m) {
			err = refusedNoBackend
		} else if json.Unmarshal(q.SleepAfter, &after) != nil {
			err = refusedSleepTime
		}
	}
	if err == nil {
		m, err = s.store.changeMachine(ctx, app.owner, m.ID, q.Name, q.ReachesOthers)
	}
	if err == nil && q.SleepAfter != nil {
		m, err = s.store.setSleepAfterOf(ctx, app.owner, m.ID, after)
	}
	if err != nil {
		return m, err
	}
	if q.SleepAfter != nil {
		slog.Info("machine goes to sleep after another time", "machine", m.ID, "name", m.Name, "minutes", string(q.SleepAfter), "by", app.ID)
	}
	if q.Name != nil {
		s.changes.tell(app.owner)
		slog.Info("machine renamed", "machine", m.ID, "name", m.Name, "by", app.ID)
	}
	if q.ReachesOthers != nil {
		if !m.ReachesOthers {
			s.conns.end(toOthers(m.ID), closeNoPermission)
		}
		slog.Info("machine gets or loses the permission for the others", "machine", m.ID, "name", m.Name, "allowed", m.ReachesOthers, "by", app.ID)
	}
	s.describe(&m)
	return m, nil
}

// toOthers is the key in conns of the connections that a machine has opened to others.
func toOthers(machine string) string { return machine + " to others" }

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
	s.conns.end(toOthers(m.ID), closeReplaced)
	s.runners.forgetRefusal(m.ID)
	slog.Info("machine joined", "machine", m.ID, "name", m.Name)
	answer(w, http.StatusOK, map[string]any{"key": key, "machine": map[string]string{"id": m.ID, "name": m.Name}})
}

// runnerLink is the control connection of a runner or a plugin host.
type runnerLink struct {
	*link
	ready chan struct{} // closed once the runner has said hello
	v     int           // the version of its protocol, once it is ready
	asked sync.Map      // a chan found for each question about a folder, by its ID, or a chan sentLog for one about a log
	// programs has the last wire.Program of each plugin, by its ID, if this is a plugin host.
	programs sync.Map
	called   partCalls // the calls for the programs of a plugin host or a runner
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

// runners has the control connection of each machine's runner, or of each person's plugin host.
type runners struct {
	mu   sync.Mutex
	open map[string]*runnerLink // by the ID of the machine or person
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
func (s *server) describe(m *Machine) {
	s.runners.describe(m)
	if s.backend.has(*m) {
		m.Needs = s.backend.needsOf(m.ID)
	}
}

// describe does the same for what the runners' connections say.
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
	welcome["machine"] = namedMachine{ID: m.ID, Name: m.Name, Web: s.webFormOf(m)}
	if s.runnerSHA256 != "" {
		welcome["sha256"] = s.runnerSHA256
	}
	write := func(asleep bool) error {
		welcome["asleep"] = asleep
		return l.conn.WriteRecord(welcome)
	}
	if s.backend.has(m) {
		err = s.backend.welcome(m.ID, c, write)
	} else {
		err = write(false)
	}
	if err != nil {
		l.end(err)
		return
	}
	c.v = hello.V
	close(c.ready)
	slog.Info("machine connected", "machine", m.ID, "name", m.Name, "protocol", hello.V, "version", hello.Version)
	s.noteConnected(m)
	defer s.noteLost(m, c)
	go s.tellPlugins(l, m.ID)
	go s.tellProjects(l, m.owner)
	if c.v >= runsParts {
		// What a runner can run changes together with what the plugin host runs.
		go s.afterChanges(l, pluginHost{m.owner}.key(), func() error { return l.conn.WriteRecord(map[string]any{"t": "parts"}) })
	}
	s.readRunner(c, m)
	slog.Info("machine lost", "machine", m.ID, "name", m.Name, "why", context.Cause(l.ctx))
}

// readRunner takes up what the runner says, until its connection ends.
func (s *server) readRunner(c *runnerLink, m Machine) {
	for {
		var q struct {
			T, Version, ID, Folder, Error, Plugin string
			Needs                                 []need
			Asleep                                bool // the machine is about to be stopped
			Value                                 json.RawMessage
		}
		if err := c.conn.ReadRecord(context.Background(), &q); err != nil {
			c.end(err)
			return
		}
		if q.T == "folder" {
			if answer, ok := c.asked.LoadAndDelete(q.ID); ok {
				answer.(chan found) <- found{q.Folder, q.Error}
			}
		}
		if q.T == "connect" {
			if waiting := s.calls.take(q.ID, m.ID); waiting != nil {
				err := refusedNoPort
				if q.Asleep {
					err = refusedWaking
				} else if q.Error != "" {
					err = &refusal{http.StatusBadGateway, "no_connection", "The machine could not connect: " + q.Error}
				}
				waiting.failed <- err
			}
		}
		if q.T == "plugin_update" {
			// Any program on the machine can use the key of its runner, so the app gets the machine with the update.
			s.updates.send(m.owner, q.Plugin, m.ID, q.Value)
		}
		if s.backend.has(m) && q.T == "needs" {
			s.backend.noteNeeds(m.ID, c, q.Needs)
		}
		if s.backend.has(m) && q.T == "sleep" {
			s.backend.noteAnswer(m.ID, c, q.ID, q.Needs)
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

func (s *server) updateMachine(w http.ResponseWriter, r *http.Request, app App) {
	answerDone(w, s.updateAgain(r.Context(), app, r.PathValue("id")))
}

// updateAgain has the runner try an update again that has failed.
func (s *server) updateAgain(ctx context.Context, app App, id string) error {
	m, err := s.store.machine(ctx, app.owner, id)
	if err != nil {
		return err
	}
	c := s.runners.get(m.ID)
	if c == nil || c.conn.WriteRecord(map[string]any{"t": "update"}) != nil {
		return s.notConnected(m)
	}
	slog.Info("machine has to try its update again", "machine", m.ID, "name", m.Name, "by", app.ID)
	return nil
}

// notConnected is the refusal for a machine whose runner is not there.
func (s *server) notConnected(m Machine) error {
	if s.runners.updating(m.ID) {
		return refusedUpdating
	}
	return refusedNotConnected
}

// call is an app or another machine that waits for a machine's runner.
type call struct {
	machine string
	runner  chan *link
	failed  chan error    // has a value if the runner could not connect
	gone    chan struct{} // closed once nobody waits any more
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
	id, c = newSecret(), &call{machine, make(chan *link), make(chan error, 1), make(chan struct{})}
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
	s.connect(w, r, asker{key: app.ID, check: s.checkApp(r), record: map[string]any{"app": app.Name}}, m)
}

// sshKey is the public part of a key as OpenSSH writes it, without a comment. The runner writes it into a file where a second line or an option would count too.
var sshKey = regexp.MustCompile(`^[a-z0-9@.-]+ [A-Za-z0-9+/]+=*$`)

// connectSSH joins an app to an sshd that the machine's runner starts for this connection.
func (s *server) connectSSH(w http.ResponseWriter, r *http.Request, app App) {
	key := r.URL.Query().Get("key")
	if !sshKey.MatchString(key) {
		fail(w, refusedSSHKey)
		return
	}
	m, err := s.store.machine(r.Context(), app.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if c := s.runners.get(m.ID); c != nil && c.v < servesSSH {
		fail(w, refusedOldForSSH)
		return
	}
	s.connect(w, r, asker{key: app.ID, check: s.checkApp(r), record: map[string]any{"for": "ssh", "key": key}}, m)
}

// connectOther joins the runner of a machine to that of another one of the same person, if the person allows it.
func (s *server) connectOther(w http.ResponseWriter, r *http.Request, from Machine) {
	check := func() error {
		m, err := s.authorizeRunner(r)
		if err == nil && !m.ReachesOthers {
			err = refusedNoPermission
		}
		return err
	}
	if !from.ReachesOthers {
		fail(w, refusedNoPermission)
		return
	}
	m, err := s.store.machine(r.Context(), from.owner, r.PathValue("id"))
	if err == nil && m.ID == from.ID {
		err = refusedOwnMachine
	}
	if err != nil {
		fail(w, err)
		return
	}
	if c := s.runners.get(m.ID); c != nil && c.v < fromMachines {
		fail(w, refusedOldRunner)
		return
	}
	s.connect(w, r, asker{key: toOthers(from.ID), check: check, record: map[string]any{"machine": namedMachine{ID: from.ID, Name: from.Name}}}, m)
}

// runnerMachines lists the machines of the person whose machine asks.
func (s *server) runnerMachines(w http.ResponseWriter, r *http.Request, m Machine) {
	list, err := s.otherMachines(r.Context(), m.owner)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machines": list, "self": m.ID, "allowed": m.ReachesOthers})
}

type otherMachine struct {
	namedMachine
	Connected bool `json:"connected"`
	Asleep    bool `json:"asleep"`
}

// otherMachines lists a person's machines for a runner or a plugin host.
func (s *server) otherMachines(ctx context.Context, owner string) ([]otherMachine, error) {
	machines, err := s.store.machines(ctx, owner)
	if err != nil {
		return nil, err
	}
	list := make([]otherMachine, len(machines))
	for i, o := range machines {
		list[i] = s.otherMachine(o)
	}
	return list, nil
}

func (s *server) otherMachine(m Machine) otherMachine {
	return otherMachine{namedMachine{ID: m.ID, Name: m.Name}, s.runners.get(m.ID) != nil, s.backend.has(m) && *m.Wanted == stateStopped}
}

// asker is an app, a machine or a plugin host that wants a connection to a machine's runner.
type asker struct {
	key    string         // of its connections in conns
	check  func() error   // whether it still has the right to one
	record map[string]any // what the runner gets to know about it
	needs  int            // the version of the runner's protocol that it needs, if not every one will do
}

// reach calls do for a machine that may run. With wake, one that sleeps starts, and refusedWaking says to ask again.
func (s *server) reach(ctx context.Context, m Machine, wake bool, do func() error) error {
	if !s.backend.has(m) {
		return do()
	}
	if err := s.backend.admit(ctx, m, wake); err != nil {
		return err
	}
	err := do()
	if wake && errors.Is(err, refusedNotConnected) && s.backend.starts(ctx, m.ID) {
		return refusedWaking
	}
	return err
}

// connect joins the asker to the machine's runner, until one of them ends.
func (s *server) connect(w http.ResponseWriter, r *http.Request, from asker, m Machine) {
	l, err := s.newLink(from.key, from.check)
	if err != nil {
		fail(w, err)
		return
	}
	defer l.close()
	wake := r.URL.Query().Get("wake") == "true"
	var runner *link
	err = s.reach(r.Context(), m, wake, func() (err error) {
		runner, err = s.callRunner(r.Context(), l, m, from)
		return err
	})
	if err != nil {
		fail(w, err)
		return
	}
	defer runner.end(closeOther)
	if err := l.accept(w, r); err != nil {
		slog.Warn("no WebSocket", "from", from.key, "error", err)
		return
	}
	slog.Info("machine reached", "from", from.key, "machine", m.ID)
	var passing sync.WaitGroup
	pass := func(out, in *wire.Conn) {
		_, err := io.Copy(out, in) // with a buffer of 32 KiB
		slog.Debug("nothing more to pass on", "from", from.key, "machine", m.ID, "error", err)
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
	slog.Info("machine left", "from", from.key, "machine", m.ID)
}

// endBoth ends what has not ended yet of a joined connection, and tells the asker why the runner's side ended.
func (s *server) endBoth(from, runner *link, m Machine) {
	why := closeOther
	if s.runners.updating(m.ID) {
		why = closeUpdating
	}
	switch context.Cause(runner.ctx) {
	case closeRemoved:
		why = closeNoMachine // not removed, which the asker would take for itself
	case closeStop:
		why = closeStop
	}
	from.end(why)
	runner.end(closeOther)
}

// callRunner has the machine's runner open a connection for the asker, which waits with l.
func (s *server) callRunner(ctx context.Context, l *link, m Machine, from asker) (*link, error) {
	if c := s.runners.get(m.ID); c != nil && c.v < from.needs {
		return nil, refusedNoPlugins
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(l.ctx, cancel)()
	runner, err := s.askRunner(ctx, m, from.record)
	if err != nil && l.ctx.Err() != nil {
		if err := from.check(); err != nil {
			return nil, err
		}
		return nil, refusedStop
	}
	return runner, err
}

// askRunner has the machine's runner open a connection, and adds what the record says to the request.
func (s *server) askRunner(ctx context.Context, m Machine, what map[string]any) (*link, error) {
	c := s.runners.get(m.ID)
	if c == nil {
		return nil, s.notConnected(m)
	}
	id, waiting := s.calls.add(m.ID)
	defer s.calls.end(id, waiting)
	record := map[string]any{"t": "connect", "id": id}
	maps.Copy(record, what)
	if err := c.conn.WriteRecord(record); err != nil {
		return nil, s.notConnected(m)
	}
	select {
	case runner := <-waiting.runner:
		return runner, nil
	case err := <-waiting.failed:
		return nil, err
	case <-time.After(answerTimeout):
		return nil, refusedNoAnswer
	case <-c.ctx.Done():
		return nil, s.notConnected(m)
	case <-ctx.Done():
		return nil, refusedRequest // nobody is there to read it
	}
}

// connectRunner is the connection that a runner opens for an app or another machine.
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
		<-l.ctx.Done() // connect passes its stream on
	case <-waiting.gone:
		l.end(closeOther)
	}
}
