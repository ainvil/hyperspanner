package server

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"
)

// The server deletes a machine that it has made only after it has archived the machine's sessions (docs/protocol.md, "Deleting a machine").
// Titles, paths and commits are the person's text: no log here may have one.

// Deletion is how far a machine's deletion is.
type Deletion struct {
	ID   string `json:"id"` // a new one for each request
	Step string `json:"step"`
	// Loss is what the person has to confirm, if Step is stepAsking. In the other steps, it is what they have confirmed.
	Loss *Loss `json:"loss"`
	// Confirms is the ID of the deletion that had asked for it, if the person has confirmed a loss.
	Confirms string `json:"confirms,omitempty"`
	// By is the session whose agent has asked for the deletion, or nil if the person has begun it.
	By *Agent `json:"by,omitempty"`
}

// The steps of a deletion. A server that restarts goes on with the step.
const (
	stepChecking  = "checking"  // an agent asks for the deletion, and the server looks for what would be lost, to ask the person
	stepLooking   = "looking"   // the server wakes the machine, and looks for what would be lost
	stepAsking    = "asking"    // something would be, or an agent has asked, so the machine goes on, and only the person's yes goes on with the deletion
	stepArchiving = "archiving" // the agents have ended, and the server archives each session
	stepDeleting  = "deleting"  // nothing is left to look at, and the backend deletes the machine
)

// runs says whether the machine is being deleted now.
func (d *Deletion) runs() bool { return d != nil && d.Step != stepAsking && d.Step != stepChecking }

// waits says whether the server has nothing to do for it now.
func (d *Deletion) waits() bool { return d == nil || d.Step == stepAsking }

// allows says whether the deletion can go on with this loss. Without the person's yes, no request of an agent can.
func (d *Deletion) allows(loss *Loss) bool { return d.Step != stepChecking && loss.within(d.Loss) }

// deletionRuns is the same for the database.
const deletionRuns = `coalesce(machines.deletion->>'step' NOT IN ('asking', 'checking'), false)`

// Loss is what would be lost with a machine.
type Loss struct {
	// Unchecked says why nobody could look, and is empty if somebody has.
	Unchecked string `json:"unchecked"`
	// Forgets: the server cannot delete the machine, and only removes it from its list.
	Forgets  bool          `json:"forgets"`
	Sessions []LostSession `json:"sessions"`
	Repos    []LostRepo    `json:"repos"`
}

// These three come from the runner (runner/docs/protocol.md, "What the end of the machine would lose").

type LostSession struct {
	ID         string     `json:"id"`
	Title      *string    `json:"title"`
	Work       []LostWork `json:"work"`
	Transcript bool       `json:"transcript"`
	Problem    string     `json:"problem"`
}

type LostRepo struct {
	LostWork
	Sessions []string `json:"sessions"`
}

type LostWork struct {
	Path    string   `json:"path"`
	Changes []string `json:"changes"`
	Commits []string `json:"commits"`
	Problem string   `json:"problem"`
	Rest    string   `json:"rest,omitempty"`
}

// unchecked is the loss if nobody can look at the machine.
func unchecked(why string) *Loss {
	return &Loss{Unchecked: why, Sessions: []LostSession{}, Repos: []LostRepo{}}
}

// IsEmpty is for the pages.
func (l *Loss) IsEmpty() bool {
	return l.Unchecked == "" && len(l.Sessions) == 0 && len(l.Repos) == 0
}

// work returns all places with work, by their paths.
func (l *Loss) work() map[string]LostWork {
	all := map[string]LostWork{}
	for _, s := range l.Sessions {
		for _, w := range s.Work {
			all[w.Path] = w
		}
	}
	for _, r := range l.Repos {
		all[r.Path] = r.LostWork
	}
	return all
}

func (l *Loss) session(id string) LostSession {
	if at := slices.IndexFunc(l.Sessions, func(s LostSession) bool { return s.ID == id }); at >= 0 {
		return l.Sessions[at]
	}
	return LostSession{}
}

// within says whether the person has confirmed all of this loss. Without a confirmed one, nothing may be lost.
// The texts of problems can differ each time, such as in a duration, so only their places count.
func (l *Loss) within(confirmed *Loss) bool {
	if confirmed == nil {
		confirmed = &Loss{}
	}
	if l.Unchecked != "" && confirmed.Unchecked == "" || l.Forgets && !confirmed.Forgets {
		return false
	}
	for _, s := range l.Sessions {
		c := confirmed.session(s.ID)
		if s.Transcript && !c.Transcript || s.Problem != "" && c.Problem == "" {
			return false
		}
	}
	known := confirmed.work()
	// Archiving deletes a worktree, whose commits are then found in its repo.
	commits := map[string]bool{}
	for _, w := range known {
		for _, c := range w.Commits {
			commits[c] = true
		}
	}
	for path, w := range l.work() {
		c := known[path]
		if w.Problem != "" && c.Problem == "" || w.Rest != "" && w.Rest != c.Rest {
			return false
		}
		if slices.ContainsFunc(w.Changes, func(change string) bool { return !slices.Contains(c.Changes, change) }) ||
			slices.ContainsFunc(w.Commits, func(commit string) bool { return !commits[commit] }) {
			return false
		}
	}
	return true
}

func (s *server) removeMachine(w http.ResponseWriter, r *http.Request, app App) {
	answerDone(w, s.unlist(r.Context(), app, r.PathValue("id")))
}

// unlist takes a machine from the list. It does not delete one that the server has made:
// an app from before this version tells the person that the sessions go on there.
func (s *server) unlist(ctx context.Context, app App, id string) error {
	// If the caller goes away meanwhile, the removed machine still loses its connections.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	m, err := s.takeOff(ctx, app.owner, id, false)
	if err != nil {
		return err
	}
	s.removed(m)
	slog.Info("machine removed", "machine", m.ID, "name", m.Name, "by", app.ID)
	return nil
}

func (s *server) deleteMachine(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Confirm string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	m, err := s.requestDeletion(r.Context(), app, r.PathValue("id"), q.Confirm)
	if err == nil && m.Deletion == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	answerMachine(w, m, err)
}

// requestDeletion begins to delete a machine that the server has made.
// With confirm, the person accepts what the deletion with this ID would lose.
// The machine that it returns has no deletion if the server has only taken it from the list.
func (s *server) requestDeletion(ctx context.Context, app App, id, confirm string) (Machine, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	m, err := s.store.machine(ctx, app.owner, id)
	switch {
	case err != nil:
	case m.Backend == nil:
		err = refusedNoBackend
	case m.is(stateGone) && confirm == "": // a yes still takes it from the list
		err = refusedGone
	case s.backend.has(m):
		m, err = s.beginDeletion(ctx, m, confirm)
	default:
		m, err = s.forgetMachine(ctx, m, confirm, nil)
	}
	if err != nil {
		return m, err
	}
	if m.Deletion == nil {
		s.removed(m)
		slog.Info("machine removed, which this server cannot delete", "machine", m.ID, "name", m.Name, "by", app.ID)
		return m, nil
	}
	s.changes.tell(m.owner)
	s.describe(&m)
	slog.Info("machine is to be deleted", "machine", m.ID, "name", m.Name, "step", m.Deletion.Step, "confirmed", m.Deletion.Confirms != "", "by", app.ID)
	return m, nil
}

// takeOff removes a machine in the database, and tells the plugins if it was still there.
func (s *server) takeOff(ctx context.Context, owner, id string, deleted bool) (Machine, error) {
	m, removed, err := s.store.removeMachine(ctx, owner, id, deleted)
	if err == nil && removed {
		s.tellMachineEvent(machineDeleted, m)
	}
	return m, err
}

// removed is for after the removal of a machine from the list.
func (s *server) removed(m Machine) {
	s.conns.end(m.ID, closeRemoved)
	s.conns.end(toOthers(m.ID), closeRemoved)
	if s.backend.has(m) {
		s.backend.keep(m.ID) // its loop ends
		s.backend.sleepers.forget(m.ID)
	}
	s.changes.tell(m.owner, pluginHost{m.owner}.key()) // also of its plugins, whose links have ended
}

// forgetMachine removes a machine whose backend the server does not have. It returns the machine without a deletion once that is done.
func (s *server) forgetMachine(ctx context.Context, m Machine, confirm string, by *Agent) (Machine, error) {
	if confirm != "" {
		if d := m.Deletion; d == nil || d.ID != confirm || d.Step != stepAsking || !d.Loss.Forgets {
			return m, refusedConfirm
		}
		m, err := s.takeOff(ctx, m.owner, m.ID, true)
		m.Deletion = nil
		return m, err
	}
	loss := unchecked(fmt.Sprintf("The server does not have the backend %q any more, which has made this machine. So it cannot delete the machine, and only removes it from the list. The machine can still exist.", *m.Backend))
	loss.Forgets = true
	return s.store.startDeletion(ctx, m, Deletion{ID: newSecret(), Step: stepAsking, Loss: loss, By: by})
}

// beginDeletion is for a machine of the backend. A repeat of the same request changes nothing.
func (s *server) beginDeletion(ctx context.Context, m Machine, confirm string) (Machine, error) {
	m, err := s.backend.wakeWith(m.ID, func() (Machine, error) {
		m, err := s.store.machine(ctx, m.owner, m.ID)
		if err != nil {
			return m, err
		}
		next := Deletion{ID: newSecret(), Step: stepLooking}
		if m.Deletion != nil {
			next.By = m.Deletion.By // so that the agent can learn the person's answer
		}
		if d := m.Deletion; d.runs() {
			if confirm == "" || confirm == d.Confirms {
				return m, nil
			}
			return m, refusedConfirm
		} else if confirm != "" {
			if d == nil || d.ID != confirm || d.Step != stepAsking || d.Loss.Forgets {
				return m, refusedConfirm
			}
			next.Loss, next.Confirms = d.Loss, d.ID
		}
		return s.store.startDeletion(ctx, m, next)
	})
	if err == nil {
		s.backend.keepDeleting(m.ID)
	}
	return m, err
}

func (s *server) cancelDeletion(w http.ResponseWriter, r *http.Request, app App) {
	m, err := s.giveUpDeletion(r.Context(), app, r.PathValue("id"))
	answerMachine(w, m, err)
}

// giveUpDeletion ends a deletion, unless the backend may have begun to delete the machine.
func (s *server) giveUpDeletion(ctx context.Context, app App, id string) (Machine, error) {
	m, err := s.store.cancelDeletion(ctx, app.owner, id)
	if err != nil {
		return m, err
	}
	s.changes.tell(m.owner)
	s.describe(&m)
	// What the runner still does for the deletion can take long, and its end gives the machine back.
	s.conns.end(toDelete(m.ID), closeOther)
	slog.Info("machine is not to be deleted", "machine", m.ID, "name", m.Name, "by", app.ID)
	return m, nil
}

// toDelete is the key in conns of the server's own connection to a machine that it deletes.
func toDelete(machine string) string { return machine + " deletion" }

// keepDeleting goes on with a machine's deletion, or has the goroutine that does so look at it again.
func (b *backend) keepDeleting(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	if _, ok := b.deleting[id]; ok {
		b.deleting[id] = true
		return
	}
	b.deleting[id] = false
	b.running.Go(func() {
		for again := true; again; {
			b.server.delete(id)
			b.mu.Lock()
			if again = b.deleting[id]; again {
				b.deleting[id] = false
			} else {
				delete(b.deleting, id)
			}
			b.mu.Unlock()
		}
	})
}

// delete goes on with a machine's deletion until the backend has the rest to do, or until the person has to decide.
func (s *server) delete(id string) {
	b := s.backend
	lasts, err := time.ParseDuration(startLasts)
	if err != nil {
		panic(err) // a wrong build
	}
	var heard time.Time // from the runner, or the beginning of the request
	request := ""       // the ID of the deletion in the last round
	handed := false     // the rest is for the machine's loop
	for ; b.ctx.Err() == nil; b.pause() {
		m, err := s.store.createdMachine(b.ctx, id)
		if errors.Is(err, refusedNoMachine) {
			return
		}
		if err == nil && m.Deletion.waits() {
			return
		}
		if err == nil && m.Deletion.ID != request { // the last one can have ended, and the next begun, since the last round
			request, heard = m.Deletion.ID, time.Now()
		}
		if err == nil && m.Deletion.Step == stepDeleting {
			if !handed {
				handed = true
				b.cutOff(id) // such as a create, which can take an hour
				b.keep(id)
			}
			s.holdRunner(m)
			continue
		}
		if err == nil && m.is(stateGone) && m.Deletion.Step == stepChecking {
			err = s.ask(m, unchecked("The machine does not exist any more."))
		} else if err == nil && m.is(stateGone) {
			if m, err = s.takeOff(b.ctx, m.owner, id, true); err == nil {
				slog.Info("machine removed, since it does not exist any more", "machine", id, "name", m.Name)
				s.removed(m)
				return
			}
		}
		if err == nil && s.runners.get(id) == nil {
			if why := b.unreachable(m, max(lasts-time.Since(heard), 0)); why != "" {
				err = s.decide(m, unchecked(why))
			}
		} else if err == nil {
			var lost *lostRunner
			if err = s.tryDeletion(m, &heard); errors.As(err, &lost) {
				slog.Warn("the deletion of a machine was cut off", "machine", id, "error", err)
				err = nil
				if time.Since(heard) > lasts && !s.runners.updating(id) {
					err = s.decide(m, unchecked("The server could not look at the machine: "+lost.Error()))
				}
			}
		}
		if err != nil && !errors.Is(err, errNotAny) && b.ctx.Err() == nil {
			slog.Error("could not go on with the deletion of a machine", "machine", id, "error", err)
		}
	}
}

// holdRunner has the runner start nothing new, as long as it is connected.
func (s *server) holdRunner(m Machine) {
	if s.runners.get(m.ID) == nil {
		return
	}
	c, err := s.dialRunner(m)
	if err != nil {
		return
	}
	defer c.close()
	if c.ask(runnerRequest{Op: "hold"}, nil) == nil {
		c.lasts()
	}
}

// lasts waits for the end of the connection, which only a read notices at once.
func (c *runnerConn) lasts() { io.Copy(io.Discard, c.in) }

// pause is the time between two looks at something that the server waits for.
func (b *backend) pause() {
	select {
	case <-time.After(min(b.pace/4, time.Second)):
	case <-b.ctx.Done():
	}
}

// unreachable says why the machine's runner is not there and will not come, or nothing if it can still come.
func (b *backend) unreachable(m Machine, left time.Duration) string {
	if m.is(stateStopped) {
		if m.Error != nil {
			return "The machine could not be started: " + *m.Error
		}
		if *m.Wanted == stateStopped { // only the request of an agent lets it be stopped
			return "The machine was shut down before the server could look at it."
		}
		return ""
	}
	if left > 0 || b.server.runners.updating(m.ID) || b.starts(b.ctx, m.ID) {
		return ""
	}
	return "The machine runs, but its runner does not connect to the server."
}

// decide goes on to delete a machine at which nobody can look, if the person has confirmed that, and else asks them.
func (s *server) decide(m Machine, loss *Loss) error {
	if m.Deletion.allows(loss) {
		_, err := s.store.stepDeletion(s.backend.ctx, m, stepDeleting, m.Deletion.Loss, nil)
		return err
	}
	return s.ask(m, loss)
}

func (s *server) ask(m Machine, loss *Loss) error {
	_, err := s.store.stepDeletion(s.backend.ctx, m, stepAsking, loss, nil)
	if err == nil {
		s.changes.tell(m.owner)
		slog.Info("machine is only deleted after the person's yes", "machine", m.ID, "name", m.Name, "checked", loss.Unchecked == "", "sessions", len(loss.Sessions), "repos", len(loss.Repos))
	}
	return err
}

// tryDeletion looks at the machine and archives its sessions, over one connection to its runner.
// The runner starts nothing new until that connection ends.
func (s *server) tryDeletion(m Machine, heard *time.Time) error {
	c, err := s.dialRunner(m)
	if err != nil {
		return &lostRunner{err}
	}
	defer c.close()
	ask := func(q runnerRequest, data any) error {
		err := c.ask(q, data)
		if lost := (*lostRunner)(nil); !errors.As(err, &lost) {
			*heard = time.Now()
		}
		return err
	}
	confirmed := m.Deletion.Loss
	var found struct {
		Sessions []string // those that are not archived
		Lost     *Loss
	}
	find := func(stop bool) error {
		found.Sessions, found.Lost = nil, nil
		err := ask(runnerRequest{Op: "find_loss", Stop: stop}, &found)
		if err == nil && found.Lost == nil {
			err = errors.New("the runner's answer has no `lost`")
		}
		if err == nil {
			found.Lost.clean()
		}
		return err
	}
	// look returns false if the person has to decide.
	look := func(stop bool) (ok bool, err error) {
		if err := find(stop); err != nil {
			return false, err
		}
		if m.Deletion.allows(found.Lost) {
			return true, nil
		}
		return false, s.ask(m, found.Lost)
	}
	// An agent that works goes on until the server knows that nothing is in the way, and the second look finds what it has done since.
	// A runner from before an update does not know this request. It updates itself now.
	// The request of an agent does not get in the way of anything on the machine.
	if m.Deletion.Step != stepChecking {
		if err := c.ask(runnerRequest{Op: "hold"}, nil); err != nil {
			return &lostRunner{err}
		}
	}
	ok, err := look(false)
	if ok {
		if _, err = s.store.stepDeletion(s.backend.ctx, m, stepArchiving, confirmed, nil); err == nil {
			ok, err = look(true)
		}
	}
	var refused *runnerRefusal
	if errors.As(err, &refused) {
		return s.decide(m, unchecked("The runner could not look: "+refused.Error()))
	}
	if err != nil || !ok {
		return err
	}

	failed := map[string]string{}
	for left := found.Sessions; len(left) > 0; {
		clear(failed)
		for _, id := range left {
			now, err := s.store.createdMachine(s.backend.ctx, m.ID)
			if err != nil {
				return err
			}
			if now.Deletion == nil || now.Deletion.ID != m.Deletion.ID {
				return errNotAny
			}
			err = ask(runnerRequest{Op: "archive", Session: id, Lose: len(found.Lost.session(id).Work) > 0}, nil)
			if errors.As(err, &refused) {
				failed[id] = refused.Error()
			} else if err != nil {
				return err
			}
		}
		if len(failed) == len(left) {
			break
		}
		// One that failed can have waited for another one, which worked in its folder.
		left = slices.DeleteFunc(slices.Clone(left), func(id string) bool { return failed[id] == "" })
	}
	if slices.ContainsFunc(found.Sessions, func(id string) bool { return failed[id] != "" && confirmed.problem(id) == "" }) {
		if err := find(true); err != nil {
			return err
		}
		for id, why := range failed {
			found.Lost.addProblem(id, why)
		}
		return s.ask(m, found.Lost)
	}
	// Not from the runner's next list, which comes a little later.
	var archived struct{ Sessions json.RawMessage }
	if err := ask(runnerRequest{Op: "archived_sessions"}, &archived); err != nil {
		return err
	}
	list, err := json.Marshal(map[string]any{"sessions": []any{}, "archived": archived.Sessions})
	if err != nil {
		return err
	}
	before, err := s.store.stepDeletion(s.backend.ctx, m, stepDeleting, confirmed, list)
	if err != nil {
		return err
	}
	s.tellSessionEvents(m, before, list)
	s.backend.cutOff(m.ID)
	s.backend.keep(m.ID)
	c.lasts() // the runner goes on to start nothing new
	return nil
}

func (l *Loss) problem(session string) string {
	if l == nil {
		return ""
	}
	return l.session(session).Problem
}

// clean takes out what PostgreSQL refuses in a deletion. Only these texts can have it, since the others come from Git.
func (l *Loss) clean() {
	for i := range l.Sessions {
		s := &l.Sessions[i]
		if s.Title != nil {
			*s.Title = clean(*s.Title)
		}
		s.Problem = clean(s.Problem)
	}
	for i := range l.Repos {
		l.Repos[i].Problem = clean(l.Repos[i].Problem)
	}
}

// addProblem is for a session that could not be archived. The transcript of one can be only on the machine.
func (l *Loss) addProblem(session, why string) {
	at := slices.IndexFunc(l.Sessions, func(s LostSession) bool { return s.ID == session })
	if at < 0 {
		l.Sessions = append(l.Sessions, LostSession{ID: session, Work: []LostWork{}})
		at = len(l.Sessions) - 1
	}
	l.Sessions[at].Problem, l.Sessions[at].Transcript = cmp.Or(l.Sessions[at].Problem, why), true
}

// runnerConn is a connection of the server's own to a runner, with the runner's protocol.
type runnerConn struct {
	asker  *link
	runner *link
	in     *bufio.Reader
	ids    int
}

type runnerRequest struct {
	T       string `json:"t"`
	ID      string `json:"id"`
	Op      string `json:"op"`
	Session string `json:"session,omitempty"`
	Lose    bool   `json:"lose,omitempty"`
	Stop    bool   `json:"stop,omitempty"`
}

// runnerRefusal is the runner's own error, as a text for the person.
type runnerRefusal struct{ text string }

func (r *runnerRefusal) Error() string { return r.text }

// lostRunner is for a connection that could not be opened or has ended.
type lostRunner struct{ error }

func (l *lostRunner) Unwrap() error { return l.error }

func (s *server) dialRunner(m Machine) (*runnerConn, error) {
	always := func() error { return nil }
	l, err := s.newLink(toDelete(m.ID), always)
	if err != nil {
		return nil, err
	}
	runner, err := s.callRunner(s.backend.ctx, l, m, asker{check: always, record: map[string]any{"server": true}})
	if err != nil {
		l.close()
		return nil, err
	}
	context.AfterFunc(l.ctx, func() { runner.end(closeOther) }) // also once the person gives up the deletion
	return &runnerConn{asker: l, runner: runner, in: bufio.NewReader(runner.conn)}, nil
}

func (c *runnerConn) close() { c.asker.close() }

// ask waits for the answer as long as the connection lasts: the runner itself has a limit for each of its steps.
func (c *runnerConn) ask(q runnerRequest, data any) error {
	c.ids++
	q.T, q.ID = "req", fmt.Sprint(c.ids)
	line, err := json.Marshal(map[string]any{"rec": q})
	if err != nil {
		return err
	}
	if _, err := c.runner.conn.Write(append(line, '\n')); err != nil {
		return &lostRunner{err}
	}
	for {
		line, err := c.in.ReadBytes('\n')
		if err != nil {
			return &lostRunner{err}
		}
		var env struct {
			Rec struct {
				T, ID, Error string
				OK           bool
				Data         json.RawMessage
			}
		}
		if json.Unmarshal(line, &env) != nil || env.Rec.T != "res" || env.Rec.ID != q.ID {
			continue
		}
		if !env.Rec.OK {
			return &runnerRefusal{clean(env.Rec.Error)}
		}
		if data == nil {
			return nil
		}
		return json.Unmarshal(env.Rec.Data, data)
	}
}

// archivedSessions lists the archived sessions of the machines that the server had made and that are deleted.
func (s *server) archivedSessions(w http.ResponseWriter, r *http.Request, app App) {
	machines, err := s.store.archivedSessions(r.Context(), app.owner)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machines": machines})
}
