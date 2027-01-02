package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// backendFields are those of a machine that the server has made. All are nil for a machine that joined with a command.
type backendFields struct {
	Backend *string `json:"backend"`
	Size    *Size   `json:"size"`
	Wanted  *string `json:"wanted"` // stateRunning or stateStopped
	State   *string `json:"state"`
	Error   *string `json:"error"` // why the last action failed, until the machine is as wanted
	// SleepAfter is the machine's own time. Nil stands for the person's setting.
	SleepAfter *sleepTime `json:"sleepAfter"`
	// Needs is what needs the machine now. The database does not have it, and nil means that the server does not know it.
	Needs []need `json:"needs"`
}

// The states of a machine that the server has made.
// A machine that has joined never goes back to one of the first two, so the server never repeats its create.
const (
	stateCreating = "creating" // the backend's create has not worked yet
	stateJoining  = "joining"  // the machine has a token, and has not joined
	stateRunning  = "running"
	stateStopped  = "stopped"
	stateGone     = "gone" // the backend does not have it any more
)

func (c backendFields) is(states ...string) bool {
	for _, state := range states {
		if c.State != nil && *c.State == state {
			return true
		}
	}
	return false
}

// Size is that of a machine.
type Size struct {
	CPUs      int32 `json:"cpus"`
	MemoryMiB int32 `json:"memoryMiB"`
	DiskGiB   int32 `json:"diskGiB"`
}

// filled replaces what a request left out.
func (s Size) filled() Size {
	return Size{CPUs: cmp.Or(s.CPUs, 4), MemoryMiB: cmp.Or(s.MemoryMiB, 8192), DiskGiB: cmp.Or(s.DiskGiB, 40)}
}

func (s Size) valid() bool { return s.CPUs > 0 && s.MemoryMiB > 0 && s.DiskGiB > 0 }

const (
	// A create copies a disk and waits for the machine to start. Its token works for as long.
	createLimit = time.Hour
	actionLimit = 10 * time.Minute
	listLimit   = 2 * time.Minute
	// stopLimit is how long a backend has to end if the server stops.
	stopLimit = 5 * time.Second
	// logKept is how much of the end of a backend's log the server keeps.
	logKept = 4 << 10
)

// pace is the time between two calls of list. An action that has failed is repeated as often.
// The tests build a server with a shorter one.
var pace = "1m"

// backend is the program that creates and controls machines (server/docs/backend.md), and what the server does through it.
type backend struct {
	store   *store
	program string
	name    string // of the program, which its machines have in the database
	env     []string
	address string // the one that the machines join
	pace    time.Duration
	server  *server

	sleepers sleepers
	began    time.Time // when the server began

	ctx    context.Context // ends when the server stops
	cancel context.CancelFunc
	mu     sync.Mutex
	loops  map[string]*loop // by the machine's ID
	// deleting has each machine for which delete runs, and whether it has to look at the machine again.
	deleting map[string]bool
	running  sync.WaitGroup
}

// loop brings one machine to the state that is wanted.
type loop struct {
	nudge chan struct{}
	mu    sync.Mutex // held while the loop looks at the machine and acts
	ended time.Time  // the end of the last action

	cutting sync.Mutex
	cut     context.CancelFunc // ends the action that runs, or nil if nothing may do so
}

func (l *loop) mayCut(cut context.CancelFunc) {
	l.cutting.Lock()
	defer l.cutting.Unlock()
	l.cut = cut
}

// cutOff ends the action that runs for a machine, unless that deletes it. The machine's loop goes on with the next keep.
func (b *backend) cutOff(id string) {
	b.mu.Lock()
	l := b.loops[id]
	b.mu.Unlock()
	if l == nil {
		return
	}
	l.cutting.Lock()
	defer l.cutting.Unlock()
	if l.cut != nil {
		l.cut()
	}
}

func newBackend(c Config, s *server) (*backend, error) {
	every, err := time.ParseDuration(pace)
	if err != nil {
		return nil, err
	}
	b := &backend{store: s.store, program: c.Backend, name: filepath.Base(c.Backend), address: c.Public.String(), pace: every, server: s, began: time.Now(), loops: map[string]*loop{}, deleting: map[string]bool{}}
	b.env = backendEnv(b.name, os.Environ())
	b.ctx, b.cancel = context.WithCancel(context.Background())
	return b, nil
}

// backendEnv picks the variables that begin with the program's own name, as HYPERSPANNER_PROXMOX_ for hyperspanner-proxmox.
// The server's own ones, such as the address of the database, are none of a backend's business.
func backendEnv(name string, all []string) (env []string) {
	prefix := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, strings.ToUpper(name)) + "_"
	for _, variable := range all {
		if strings.HasPrefix(variable, prefix) || strings.HasPrefix(variable, "PATH=") || strings.HasPrefix(variable, "HOME=") {
			env = append(env, variable)
		}
	}
	return env
}

// start goes on with the machines of an earlier run of the server.
func (b *backend) start(ctx context.Context) error {
	machines, err := b.store.createdBy(ctx, b.name)
	if err != nil {
		return err
	}
	for _, m := range machines {
		b.keep(m.ID)
		if !m.Deletion.waits() {
			b.keepDeleting(m.ID)
		}
	}
	b.running.Go(b.watchUse)
	b.running.Go(func() {
		for {
			b.look()
			select {
			case <-time.After(b.pace):
			case <-b.ctx.Done():
				return
			}
		}
	})
	return nil
}

// stop cuts off the actions that run. The next start of the server repeats them.
func (b *backend) stop() {
	b.cancel()
	b.mu.Lock() // from here on, keep does not start a loop
	b.mu.Unlock()
	b.running.Wait()
}

// keep starts the loop of a machine, or has it look at the machine again, and end if that is removed.
func (b *backend) keep(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	if l := b.loops[id]; l != nil {
		select {
		case l.nudge <- struct{}{}:
		default: // it has yet to look
		}
		return
	}
	l := &loop{nudge: make(chan struct{}, 1)}
	b.loops[id] = l
	b.running.Go(func() {
		for b.settle(id, l) {
			select {
			case <-l.nudge:
			case <-b.ctx.Done():
				return
			}
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.loops, id)
	})
}

// settle acts until the machine is as wanted or an action fails. It returns false once the machine is removed.
func (b *backend) settle(id string, l *loop) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for b.ctx.Err() == nil {
		if again, there := b.settleOnce(id, l); !again {
			return there
		}
	}
	return true
}

// settleOnce does the next thing for a machine. It returns whether there can be more to do now, and whether the machine is still there.
func (b *backend) settleOnce(id string, l *loop) (again, there bool) {
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	l.mayCut(cancel) // before the look at the machine, so that a deletion either is seen here or cuts off what follows
	m, err := b.store.createdMachine(ctx, id)
	if errors.Is(err, refusedNoMachine) {
		return false, false
	}
	if err == nil && m.Deletion != nil && m.Deletion.Step == stepDeleting {
		l.mayCut(nil)
		err = b.act(b.ctx, m, l, "delete", stateGone)
		return false, err != nil
	}
	if err == nil && m.is(stateJoining) && !m.UnusedToken {
		err = b.store.noteAction(ctx, id, stateJoining, stateCreating,
			"The machine runs, but has not joined the server within an hour. Its log says why. The server tries again.")
		if err == nil {
			return true, true
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("could not look after a machine", "machine", id, "error", err)
		}
		return false, true
	}
	switch {
	case m.is(stateCreating):
		err = b.act(ctx, m, l, "create", stateJoining)
	case m.is(stateStopped) && *m.Wanted == stateRunning:
		b.noteStart(id, false)
		if err = b.act(ctx, m, l, "start", stateRunning); err == nil {
			b.noteStart(id, true)
		}
	case m.is(stateRunning) && *m.Wanted == stateStopped:
		var still bool
		if still, err = b.beginStop(id); err == nil && !still {
			return true, true // somebody has woken it
		}
		if err == nil {
			err = b.act(ctx, m, l, "stop", stateStopped)
			b.endStop(id, err != nil)
		}
	default:
		return false, true
	}
	return err == nil, true
}

// act has the backend do one action, and notes how that ended.
func (b *backend) act(ctx context.Context, m Machine, l *loop, action, to string) error {
	q := backendRequest{Action: action, ID: m.ID}
	limit := actionLimit
	if action == "create" {
		// The server only has the hash of an earlier token, so each try gets a new one.
		q.Size, q.Server, q.Token = m.Size, b.address, newSecret()
		limit = createLimit
		if err := b.store.tokenForCreate(ctx, m.ID, q.Token, createLimit); errors.Is(err, refusedNoMachine) {
			return nil // it has joined with the last one, or is to be deleted
		} else if err != nil {
			slog.Error("could not give a machine a token", "machine", m.ID, "error", err)
			return err
		}
	}
	if action == "start" {
		if err := b.store.noteStart(ctx, m.ID); err != nil {
			slog.Error("could not note the start of a machine", "machine", m.ID, "error", err)
			return err
		}
	}
	slog.Info("the backend acts", "action", action, "machine", m.ID, "name", m.Name)
	_, failed := b.call(ctx, q, limit)
	l.ended = time.Now()
	if failed != nil && ctx.Err() != nil {
		return failed // the server itself has cut it off
	}
	problem := ""
	if failed != nil {
		problem, to = failed.Error(), *m.State
	} else {
		slog.Info("the backend has acted", "action", action, "machine", m.ID, "name", m.Name)
	}
	noting, cancel := context.WithTimeout(context.WithoutCancel(b.ctx), 5*time.Second)
	defer cancel()
	if action == "delete" && failed == nil {
		_, err := b.server.takeOff(noting, m.owner, m.ID, true)
		if err != nil {
			slog.Error("could not remove a machine that is deleted", "machine", m.ID, "error", err)
			return err
		}
		b.server.removed(m)
		return nil
	}
	if err := b.store.noteAction(noting, m.ID, *m.State, to, problem); err != nil {
		slog.Error("could not note what the backend did", "machine", m.ID, "error", err)
		return err
	}
	return failed
}

// look compares what the server knows with the backend's list, and has each loop look at its machine.
func (b *backend) look() {
	machines, err := b.store.createdBy(b.ctx, b.name)
	if err != nil {
		if b.ctx.Err() == nil {
			slog.Error("could not read the machines of the backend", "error", err)
		}
		return
	}
	if len(machines) == 0 {
		return
	}
	began := time.Now()
	listed, failed := b.call(b.ctx, backendRequest{Action: "list"}, listLimit)
	states := map[string]string{}
	for _, m := range listed {
		states[m.ID] = m.State
	}
	for _, m := range machines {
		b.mu.Lock()
		l := b.loops[m.ID]
		b.mu.Unlock()
		if l == nil || !l.mu.TryLock() {
			continue // An action runs. If it fails, it is repeated after the next list, and not at once.
		}
		// The list can be older than an action that has run since it began.
		if failed == nil && l.ended.Before(began) {
			b.note(m, states[m.ID])
		}
		l.mu.Unlock()
		b.keep(m.ID)
	}
}

// note takes over a machine's state from a list, or its absence if the state is empty.
func (b *backend) note(m Machine, state string) {
	if state != "" && state != stateRunning && state != stateStopped {
		slog.Warn("the backend's list has an unknown state", "machine", m.ID, "state", clean(state))
		return
	}
	now, err := b.store.noteListed(b.ctx, m.ID, state)
	if errors.Is(err, refusedNoMachine) || b.ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Error("could not note the state of a machine", "machine", m.ID, "error", err)
		return
	}
	if *now.Wanted == stateRunning && *m.Wanted == stateStopped {
		b.started(m.ID)
	}
	if !now.is(*m.State) {
		slog.Info("the backend's list has another state", "machine", m.ID, "name", m.Name, "before", *m.State, "now", *now.State)
	}
}

// backendVersion is the one of the requests and answers.
const backendVersion = 1

type backendRequest struct {
	Version int    `json:"version"`
	Action  string `json:"action"`
	ID      string `json:"id,omitempty"`
	Size    *Size  `json:"size,omitempty"`
	Server  string `json:"server,omitempty"`
	Token   string `json:"token,omitempty"`
}

type listedMachine struct{ ID, State string }

// call runs the program once. Its error is a text for the person, without the token.
func (b *backend) call(ctx context.Context, q backendRequest, limit time.Duration) ([]listedMachine, error) {
	q.Version = backendVersion
	input, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(limited, b.program)
	out, log := &tail{max: 1 << 20}, &tail{max: logKept}
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = b.env, bytes.NewReader(input), out, log
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopLimit
	// The system ends the program with the thread that started it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	endWithServer(cmd)
	ended := cmd.Run()

	text := func(s string) string {
		if q.Token != "" {
			s = strings.ReplaceAll(s, q.Token, "[removed]")
		}
		return clean(s)
	}
	kept := text(log.String())
	var a struct {
		Version  int
		Error    string
		Machines []listedMachine
	}
	invalid := json.Unmarshal(out.b, &a)
	switch {
	case limited.Err() != nil:
		err = fmt.Errorf("the backend did not end within %v", limit)
	case invalid == nil && a.Error != "":
		err = errors.New(text(a.Error))
	case ended != nil:
		lines := strings.Split(strings.TrimSpace(kept), "\n")
		err = fmt.Errorf("the backend ended without a reason (%w). The end of its log: %s", ended, cmp.Or(lines[len(lines)-1], "empty"))
	case invalid != nil || a.Version != backendVersion || q.Action == "list" && a.Machines == nil:
		err = errors.New("the backend's answer is not valid")
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("an action of the backend failed", "action", q.Action, "machine", q.ID, "error", err, "log", kept)
	}
	return a.Machines, err
}

// clean makes a text that the database takes and that an app can show.
func clean(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "�"), "\x00", "")
	if len(text) > logKept {
		text = strings.ToValidUTF8(text[:logKept], "") + "…"
	}
	return text
}

// tail keeps the end of what is written to it.
type tail struct {
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }

// createMachine makes an entry for a machine, which the backend then makes.
// Here and in order, by is the app or the session that asks, for the log. Only an agent's request has an attempt.
func (s *server) createMachine(ctx context.Context, owner, by, attempt, name string, size Size) (Machine, error) {
	if !wire.ValidName(name) {
		return Machine{}, refusedName
	}
	size = size.filled()
	if !size.valid() {
		return Machine{}, refusedSize
	}
	if s.backend == nil {
		return Machine{}, refusedNoBackend
	}
	m, made, err := s.store.createMachine(ctx, owner, name, s.backend.name, size, s.MaxMachines, attempt)
	if err != nil {
		return m, err
	}
	s.backend.keep(m.ID)
	s.changes.tell(owner)
	if made {
		s.tellMachineEvent(machineCreated, m)
	}
	s.describe(&m)
	slog.Info("machine is to be created", "machine", m.ID, "name", m.Name, "size", size, "by", by)
	return m, nil
}

// want returns the handler that has a machine started or stopped.
func (s *server) want(state string) func(http.ResponseWriter, *http.Request, App) {
	return func(w http.ResponseWriter, r *http.Request, app App) {
		m, err := s.order(r.Context(), app.owner, app.ID, r.PathValue("id"), state)
		answerMachine(w, m, err)
	}
}

// order has a machine started or stopped.
func (s *server) order(ctx context.Context, owner, by, id, state string) (Machine, error) {
	m, err := s.store.machine(ctx, owner, id)
	switch {
	case err != nil:
		return m, err
	case !s.backend.has(m):
		return m, refusedNoBackend
	case m.is(stateGone):
		return m, refusedGone
	case m.Deletion.runs():
		return m, refusedDeleting
	}
	if state == stateRunning {
		m, err = s.backend.wake(ctx, owner, m.ID)
	} else {
		m, err = s.backend.letSleep(ctx, owner, m.ID)
	}
	if err != nil {
		return m, err
	}
	s.describe(&m)
	slog.Info("machine has a new wanted state", "machine", m.ID, "name", m.Name, "wanted", state, "by", by)
	return m, nil
}
