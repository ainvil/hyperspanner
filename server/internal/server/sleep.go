package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// A machine that the server has made goes to sleep once nothing has needed it for a while, and starts again once something does.
// Its runner says what needs it (docs/protocol.md, "Sleep").

// minute is the unit of the times after which machines go to sleep. The tests build a server with a shorter one.
var minute = "1m"

// sleepAnswer is how long a runner has to say whether its machine can go to sleep. It asks its chat hosts first.
const sleepAnswer = 30 * time.Second

// startLasts is how long a machine has until its runner connects. After that, whoever wants to reach it gets an error.
// The tests build a server with a shorter time.
var startLasts = "3m"

// maxSleepAfter is a year, in minutes.
const maxSleepAfter = 365 * 24 * 60

// sleepTime is a number of minutes, or 0 for never.
type sleepTime int

func (t sleepTime) MarshalJSON() ([]byte, error) { return orNever(int(t)), nil }

// orNever is the JSON for a number of minutes or days, or for 0, which stands for never.
func orNever(n int) []byte {
	if n == 0 {
		return []byte(`"never"`)
	}
	return []byte(strconv.Itoa(n))
}

// readOrNever reads what orNever writes.
func readOrNever(b []byte, most int) (n int, ok bool) {
	if string(b) == `"never"` {
		return 0, true
	}
	err := json.Unmarshal(b, &n)
	return n, err == nil && n >= 1 && n <= most
}

func (t *sleepTime) UnmarshalJSON(b []byte) error {
	minutes, ok := readOrNever(b, maxSleepAfter)
	if !ok {
		return refusedSleepTime
	}
	*t = sleepTime(minutes)
	return nil
}

// need is something that needs a machine, as its runner says it (runner/docs/protocol.md).
type need struct {
	Kind    string `json:"kind"`
	Session string `json:"session,omitempty"`
	Text    string `json:"text,omitempty"`
}

// sleeper is what the server knows beside the database about one of its machines. It is empty after the server's start.
type sleeper struct {
	c      *runnerLink // the runner's last connection that had its welcome
	needs  []need      // what the runner said last on it, or nil before that
	unused time.Time   // since when nothing needs the machine, or zero

	pages map[string]time.Time // when the person used a page at each web address last
	after time.Duration        // the machine goes to sleep so long after its last use, or never if it is 0

	// The runner has to say whether the machine can sleep. A wake meanwhile keeps the machine awake.
	asking bool
	woken  bool
	id     string      // of the question
	answer chan []need // for the answer

	asleep   bool // the runner on c starts nothing new
	stopping bool // the backend stops the machine now

	started time.Time // when the machine was started last, until its runner connects
}

// sleepers has a sleeper for each machine of the backend.
// The person's orders, a wake and going to sleep change what is wanted of a machine while they hold mu, and so does whoever acts on that.
// The store also has a machine run after a new list of sessions or of the backend. Whoever asks it for that calls wake or started next.
type sleepers struct {
	mu       sync.Mutex
	machines map[string]*sleeper // by the machine's ID
}

// of needs the lock mu.
func (ss *sleepers) of(id string) *sleeper {
	if ss.machines == nil {
		ss.machines = map[string]*sleeper{}
	}
	if ss.machines[id] == nil {
		ss.machines[id] = &sleeper{}
	}
	return ss.machines[id]
}

// forget is for a machine that is removed.
func (ss *sleepers) forget(id string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	delete(ss.machines, id)
}

// has says whether this backend has made the machine.
func (b *backend) has(m Machine) bool {
	return b != nil && m.Backend != nil && *m.Backend == b.name
}

// needsOf returns nil if the machine's runner has not said yet what needs the machine.
// It adds the web addresses, of which the runner does not know.
func (b *backend) needsOf(id string) []need {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	if s := b.sleepers.machines[id]; s != nil && s.connected() && s.needs != nil {
		return append(slices.Clip(s.needs), s.webNeeds()...) // not nil if both are empty
	}
	return nil
}

// connected needs the lock of the sleepers.
func (s *sleeper) connected() bool { return s.c != nil && s.c.ctx.Err() == nil }

// usePage notes that the person uses a page at a web address, unless the machine sleeps.
func (b *backend) usePage(id string, a webAddress) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	if s.asleep || !s.connected() {
		return
	}
	if s.pages == nil {
		s.pages = map[string]time.Time{}
	}
	s.pages[a.String()] = time.Now()
	s.use()
}

// use has the time until the machine goes to sleep begin again. The caller holds the lock of the sleepers.
func (s *sleeper) use() {
	s.woken = true
	if !s.unused.IsZero() {
		s.unused = time.Now()
	}
}

// webNeeds has the web addresses at which the person used a page less than the time for sleep ago. The time in unused began again with each use, so the list adds nothing to it.
// The caller holds the lock of the sleepers.
func (s *sleeper) webNeeds() (needs []need) {
	for _, address := range slices.Sorted(maps.Keys(s.pages)) {
		if time.Since(s.pages[address]) < s.after {
			needs = append(needs, need{Kind: "web", Text: address})
		}
	}
	return needs
}

// noteNeeds takes up what a runner says.
func (b *backend) noteNeeds(id string, c *runnerLink, needs []need) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.machines[id]
	if s == nil || s.c != c {
		return
	}
	s.needs = append([]need{}, needs...)
	if len(needs) > 0 {
		s.unused = time.Time{}
	} else if s.unused.IsZero() {
		s.unused = time.Now()
	}
}

// noteAnswer takes up what a runner says about its machine's sleep.
func (b *backend) noteAnswer(id string, c *runnerLink, question string, needs []need) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	if s := b.sleepers.machines[id]; s != nil && s.c == c && s.asking && s.id == question {
		select {
		case s.answer <- needs:
		default: // a second answer
		}
	}
}

// isWanted says whether a machine should run. The caller holds the lock of the sleepers.
func (b *backend) isWanted(ctx context.Context, id string) (bool, error) {
	m, err := b.store.createdMachine(ctx, id)
	return err == nil && *m.Wanted == stateRunning, err
}

// welcome has the runner on c welcomed, with whether the server shuts its machine down.
func (b *backend) welcome(id string, c *runnerLink, write func(asleep bool) error) error {
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
	defer cancel()
	wanted, err := b.isWanted(ctx, id)
	if err != nil {
		return err
	}
	if err := write(!wanted); err != nil {
		return err
	}
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	s.c, s.needs, s.unused, s.asleep, s.started = c, nil, time.Time{}, !wanted, time.Time{}
	if s.asleep {
		// Somebody can have woken it meanwhile.
		if wanted, err := b.isWanted(ctx, id); err != nil {
			return err
		} else if wanted && !s.stopping {
			s.rouse()
		}
	}
	return nil
}

// rouse has a runner that starts nothing new go on. The caller holds the lock of the sleepers.
func (s *sleeper) rouse() {
	s.asleep = false
	go s.c.conn.WriteRecord(map[string]any{"t": "wake"}) // an error ends the connection, and the next welcome says it
}

// wake has a machine run, and keeps one awake that is about to go to sleep.
func (b *backend) wake(ctx context.Context, owner, id string) (Machine, error) {
	return b.wakeWith(id, func() (Machine, error) { return b.store.wakeMachine(ctx, owner, id) })
}

// wakeWith does the same with a change of the database that has the machine run.
func (b *backend) wakeWith(id string, change func() (Machine, error)) (Machine, error) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	s.use()
	m, err := change()
	if err != nil {
		return m, err
	}
	if s.asleep && !s.stopping {
		s.rouse()
	}
	b.keep(id)
	return m, nil
}

// letSleep has a machine stopped.
func (b *backend) letSleep(ctx context.Context, owner, id string) (Machine, error) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	last, err := b.store.createdMachine(ctx, id)
	if err != nil || last.Deletion.runs() {
		return last, cmp.Or(err, error(refusedDeleting))
	}
	m, err := b.wantStopped(ctx, owner, last)
	if err == nil {
		b.keep(id)
	}
	return m, err
}

// wantStopped tells the plugins if nobody wanted that already. The caller holds the lock of the sleepers since it has read last.
func (b *backend) wantStopped(ctx context.Context, owner string, last Machine) (Machine, error) {
	m, err := b.store.wantMachine(ctx, owner, last.ID, stateStopped)
	if err == nil && *last.Wanted != stateStopped {
		b.server.tellMachineEvent(machineSleeps, m)
	}
	return m, err
}

// admit lets a connection to a machine through, or refuses it because the machine sleeps or is about to start.
// Only a connection with `wake` wakes it.
func (b *backend) admit(ctx context.Context, m Machine, wake bool) error {
	b.sleepers.mu.Lock()
	slept := b.sleepers.of(m.ID).asleep
	b.sleepers.mu.Unlock()
	if wake && !m.is(stateGone) {
		if _, err := b.wake(ctx, m.owner, m.ID); err != nil {
			return err
		}
	}
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	m, err := b.store.createdMachine(ctx, m.ID)
	if err != nil {
		return err
	}
	if m.Deletion.runs() {
		return refusedDeleting
	}
	if *m.Wanted != stateRunning {
		return refusedAsleep
	}
	if m.is(stateStopped) && m.Error != nil {
		return &refusal{refusedNotConnected.status, refusedNotConnected.Code, "The machine could not be started: " + *m.Error}
	}
	if s := b.sleepers.of(m.ID); s.stopping || s.asleep || wake && (s.asking || slept) {
		return refusedWaking
	}
	return nil
}

// starts says whether a machine without a runner is on its way up. After the server's own start, that holds for each one until its runner has connected.
func (b *backend) starts(ctx context.Context, id string) bool {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	m, err := b.store.createdMachine(ctx, id)
	if err != nil {
		return false
	}
	if m.is(stateStopped) {
		return *m.Wanted == stateRunning && m.Error == nil
	}
	lasts, err := time.ParseDuration(startLasts)
	if err != nil {
		panic(err) // a wrong build
	}
	s := b.sleepers.of(id)
	return m.is(stateRunning) && (time.Since(s.started) < lasts || s.c == nil && time.Since(b.began) < lasts)
}

// noteStart is for before the backend starts a machine, and for after that, since it can take long.
func (b *backend) noteStart(id string, done bool) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	if done && s.started.IsZero() {
		return // the runner has connected already
	}
	s.started = time.Now()
}

// started is for a machine that somebody else has started, and that the server lets run. If its runner is there already, it goes on.
func (b *backend) started(id string) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	if s.c == nil || s.c.ctx.Err() != nil {
		s.started = time.Now()
	} else if s.asleep && !s.stopping {
		s.rouse()
	}
}

// beginStop says whether a machine should still be stopped. From then until endStop, it cannot be woken without a start.
func (b *backend) beginStop(id string) (bool, error) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	wanted, err := b.isWanted(b.ctx, id)
	if err != nil || wanted {
		return false, err
	}
	b.sleepers.of(id).stopping = true
	return true, nil
}

// errStopped ends the connection of a runner whose machine has lost its power. The server would notice that only later.
var errStopped = errors.New("the machine was stopped")

// endStop is for after the backend's stop. If that failed and something has woken the machine meanwhile, its runner goes on.
func (b *backend) endStop(id string, failed bool) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	s.stopping = false
	if !failed {
		s.asleep, s.pages = false, nil
		if s.c != nil {
			s.c.end(errStopped)
		}
	} else if s.asleep {
		if wanted, err := b.isWanted(b.ctx, id); err == nil && wanted {
			s.rouse()
		}
	}
}

// watchUse puts the machines to sleep that nothing has needed for long enough.
func (b *backend) watchUse() {
	unit, err := time.ParseDuration(minute)
	if err != nil {
		panic(err) // a wrong build
	}
	for {
		select {
		case <-time.After(min(b.pace, unit) / 4):
		case <-b.ctx.Done():
			return
		}
		awake, err := b.store.sleepTimes(b.ctx, b.name)
		if err != nil {
			if b.ctx.Err() == nil {
				slog.Error("could not read after what time machines go to sleep", "error", err)
			}
			continue
		}
		for _, m := range awake {
			if b.unusedFor(m.ID, time.Duration(m.After)*unit) {
				b.running.Go(func() { b.putToSleep(m.ID, m.Owner) })
			}
		}
	}
}

// unusedFor says whether nothing has needed a machine for so long, which is 0 for one that never sleeps. It then marks the machine as one that is asked.
func (b *backend) unusedFor(id string, long time.Duration) bool {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s := b.sleepers.of(id)
	s.after = long
	if long == 0 || s.asking || s.asleep || s.unused.IsZero() || time.Since(s.unused) < long || b.server.runners.get(id) != s.c || b.server.runners.updating(id) {
		return false
	}
	s.ask()
	return true
}

// ask marks the machine as one that is asked. The caller holds the lock of the sleepers, and calls putToSleep next.
func (s *sleeper) ask() {
	s.asking, s.woken, s.id, s.answer = true, false, newSecret(), make(chan []need, 1)
}

// stopUnneeded has a machine stopped if nothing needs it. Otherwise, it refuses and names what does.
func (b *backend) stopUnneeded(ctx context.Context, owner, id string) (Machine, error) {
	for {
		m, asks, err := b.askNow(ctx, owner, id)
		if err != nil || *m.Wanted == stateStopped {
			return m, err
		}
		if asks {
			if err := b.putToSleep(id, owner); err != nil {
				return m, err
			}
			return b.store.machine(ctx, owner, id)
		}
		select { // the server asks the runner already
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return m, refusedNoAnswer
		case <-b.ctx.Done():
			return m, refusedStop
		}
	}
}

// askNow marks a machine as one that is asked, or says why nobody can ask it. It returns false if it is asked already, or stopped.
func (b *backend) askNow(ctx context.Context, owner, id string) (m Machine, asks bool, err error) {
	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	if m, err = b.store.machine(ctx, owner, id); err != nil {
		return m, false, err
	}
	s := b.sleepers.of(id)
	switch {
	case m.is(stateGone):
		return m, false, refusedGone
	case m.Deletion.runs():
		return m, false, refusedDeleting
	case *m.Wanted == stateStopped:
		return m, false, nil
	case m.is(stateCreating, stateJoining):
		return m, false, refusedCreating
	case s.asking:
		return m, false, nil
	case s.c == nil || b.server.runners.get(id) != s.c:
		return m, false, b.server.notConnected(m)
	case b.server.runners.updating(id):
		return m, false, refusedUpdating
	}
	if needs := s.webNeeds(); len(needs) > 0 {
		return m, false, refusedNeeded(needs)
	}
	s.ask()
	return m, true, nil
}

// putToSleep asks the runner of a machine whether something needs it, and has the machine stopped if nothing does.
// Its error says why the machine stays awake.
func (b *backend) putToSleep(id, owner string) error {
	b.sleepers.mu.Lock()
	s := b.sleepers.of(id)
	c, answer := s.c, s.answer
	question := map[string]any{"t": "sleep", "id": s.id}
	b.sleepers.mu.Unlock()

	var needs []need
	answered := false
	if c.conn.WriteRecord(question) == nil {
		select {
		case needs = <-answer:
			answered = true
		case <-time.After(sleepAnswer):
		case <-c.ctx.Done():
		case <-b.ctx.Done():
		}
	}

	b.sleepers.mu.Lock()
	defer b.sleepers.mu.Unlock()
	s.asking = false
	if answered && len(needs) > 0 {
		slog.Info("machine stays awake", "machine", id, "for", needs[0].Kind)
		return refusedNeeded(needs) // the runner goes on by itself, and tells what needs it
	}
	if s.c != c {
		return refusedNotConnected // the new connection's welcome has said how things stand
	}
	s.asleep = true
	if !answered || s.woken || b.ctx.Err() != nil {
		s.rouse()
		if !answered {
			return refusedNoAnswer
		}
		return refusedWaking
	}
	last, err := b.store.createdMachine(b.ctx, id)
	if err == nil {
		_, err = b.wantStopped(b.ctx, owner, last)
	}
	if err != nil {
		slog.Error("could not put a machine to sleep", "machine", id, "error", err)
		s.rouse()
		return err
	}
	slog.Info("machine goes to sleep", "machine", id)
	b.keep(id)
	return nil
}

// waitingSession is what the server reads of a session in a runner's list, to find out who waits for news of whom.
type waitingSession struct {
	ID       string `json:"id"`
	Reports  int    `json:"reports"`
	WaitsFor []struct{ Machine, Session string }
}

func readSessions(list []byte) map[string]waitingSession {
	var q struct{ Sessions []waitingSession }
	json.Unmarshal(list, &q) // the rest of a list that has another form is not for the server
	sessions := map[string]waitingSession{}
	for _, s := range q.Sessions {
		sessions[s.ID] = s
	}
	return sessions
}

// withNews returns the sessions of which a session that waits for them has to hear, by a machine's last list and its new one.
func withNews(before, after []byte) (ids []string) {
	old, now := readSessions(before), readSessions(after)
	for id, s := range now {
		if old[id].Reports != s.Reports {
			ids = append(ids, id)
		}
	}
	for id := range old {
		if _, ok := now[id]; !ok { // removed or archived
			ids = append(ids, id)
		}
	}
	return ids
}

// waitsFor says whether a machine's list has a session that waits for one of these on another machine.
func waitsFor(list []byte, machine string, sessions []string) bool {
	for _, s := range readSessions(list) {
		for _, w := range s.WaitsFor {
			if w.Machine == machine && slices.Contains(sessions, w.Session) {
				return true
			}
		}
	}
	return false
}

// settings are the person's own, for all that has none of its own.
type settings struct {
	SleepAfter  sleepTime    `json:"sleepAfter"`
	UpdateEvery updateEvery  `json:"updateEvery"`
	Personal    *updateEvery `json:"personalUpdateEvery"` // of the folder personal/, or nil if it follows UpdateEvery
}

func (s *server) settings(w http.ResponseWriter, r *http.Request, app App) {
	now, err := s.store.settings(r.Context(), app.owner)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, now)
}

func (s *server) changeSettings(w http.ResponseWriter, r *http.Request, app App) {
	var q struct {
		SleepAfter          *sleepTime
		UpdateEvery         *updateEvery
		PersonalUpdateEvery json.RawMessage
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q)
	var personal *updateEvery
	if err == nil && q.PersonalUpdateEvery != nil {
		err = json.Unmarshal(q.PersonalUpdateEvery, &personal)
	}
	var wrong *refusal
	if err != nil && !errors.As(err, &wrong) || err == nil && q.SleepAfter == nil && q.UpdateEvery == nil && q.PersonalUpdateEvery == nil {
		err = refusedRequest
	}
	if err == nil && q.SleepAfter != nil {
		err = s.setSleepAfter(r.Context(), app, *q.SleepAfter)
	}
	if err == nil && (q.UpdateEvery != nil || q.PersonalUpdateEvery != nil) {
		err = s.store.setUpdates(r.Context(), app.owner, q.UpdateEvery, q.PersonalUpdateEvery != nil, personal)
		s.changes.tell(projectsKey(app.owner))
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.settings(w, r, app)
}

// setSleepAfter is for all machines of the person that have no time of their own.
func (s *server) setSleepAfter(ctx context.Context, app App, after sleepTime) error {
	err := s.store.setSleepAfter(ctx, app.owner, after)
	if err == nil {
		slog.Info("machines go to sleep after another time", "minutes", int(after), "by", app.ID)
	}
	return err
}
