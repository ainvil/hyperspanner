package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// Before a project leaves its machine, the runner there runs its script teardown, unless the person goes without it
// or nobody can reach the machine (docs/protocol.md, "Taking a project off its machine").
// The runner finds the step that it has to take in its list of projects, and says with its setups how the step has ended.
// As in a deletion, no log here may have a path or a commit.

// Leaving is how far a project is on its way off its machine.
type Leaving struct {
	wire.Leaving
	// Loss is what the person has to confirm, if Step is wire.LeavingAsks. In the other steps, it is what they have confirmed.
	Loss *Loss `json:"loss"`
	// Confirms is the ID that the person has confirmed.
	Confirms string `json:"confirms,omitempty"`
	// Error is why the last step has failed, if Step is wire.LeavingFailed.
	Error string `json:"error,omitempty"`
}

// out says whether the project is not to be used any more, since its teardown may have run.
func (l *Leaving) out() bool {
	return l != nil && l.Step != wire.LeavingLooks && l.Step != wire.LeavingAsks
}

// active says whether the runner has something to do for it.
func (l *Leaving) active() bool { return l != nil && l.Active() }

// takeProjectOff has a project leave its machine, or goes on with that after the person's answer.
func (s *server) takeProjectOff(w http.ResponseWriter, r *http.Request, app App) {
	var q struct {
		Confirm string
		Skip    bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	name := r.PathValue("name")
	err := s.beginLeaving(ctx, app.owner, name, q.Confirm, q.Skip)
	if err == nil {
		slog.Info("project is to leave its machine", "project", name, "confirmed", q.Confirm != "", "skip", q.Skip, "by", app.ID)
	}
	answerDone(w, err)
}

func (s *server) beginLeaving(ctx context.Context, owner, name, confirm string, skip bool) error {
	p, err := s.store.placed(ctx, owner, name)
	if err != nil || p.machine == "" {
		return err // it is off already
	}
	m, err := s.store.machine(ctx, owner, p.machine)
	if err != nil {
		return err
	}
	if m.Deletion.runs() {
		return refusedDeleting
	}
	before := p.leaving
	if before.active() && skip && !before.Skip && before.Step != wire.LeavingDeletes {
		next := *before
		next.ID, next.Skip = newSecret(), true // with a new ID, the runner ends a teardown that hangs
		return s.stepLeaving(ctx, p, &next)
	}
	if before.active() {
		if confirm == "" || confirm == before.Confirms {
			return nil // a repeat
		}
		return refusedLoss
	}
	next := &Leaving{Leaving: wire.Leaving{ID: newSecret(), Step: wire.LeavingLooks, Skip: skip}}
	if confirm != "" {
		if before == nil || before.ID != confirm {
			return refusedLoss
		}
		next.Step, next.Loss, next.Confirms = wire.LeavingTeardown, before.Loss, before.ID
	}
	// Nobody has to wait for a machine that nothing can wake.
	away := !s.backend.has(m) && s.runners.get(m.ID) == nil && !s.runners.updating(m.ID)
	if m.is(stateGone) || away && next.Loss != nil && next.Loss.Unchecked != "" {
		next = nil
	} else if away {
		next.Step, next.Loss = wire.LeavingAsks, unchecked(refusedNotConnected.Text)
	}
	if err := s.stepLeaving(ctx, p, next); err != nil {
		return err
	}
	if next.active() {
		return s.wakeForProjects(ctx, m)
	}
	return nil
}

// keepProject has a project stay on its machine. After its teardown, the runner sets it up again.
func (s *server) keepProject(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	name := r.PathValue("name")
	p, err := s.store.placed(ctx, app.owner, name)
	if err == nil && p.leaving != nil {
		if p.leaving.Step == wire.LeavingDeletes {
			err = refusedLeaves // a part of its folder can be gone
		} else {
			err = s.store.stayOn(ctx, p)
		}
	}
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
		slog.Info("project stays on its machine", "project", name, "by", app.ID)
	}
	answerDone(w, err)
}

// goOnLeaving takes up how a step has ended that the runner of a machine has taken.
func (s *server) goOnLeaving(ctx context.Context, m Machine, name string, left wire.Left) error {
	p, err := s.store.placed(ctx, m.owner, name)
	if errors.Is(err, refusedNoProject) || err == nil && (p.machine != m.ID || !p.leaving.active() || p.leaving.ID != left.ID || p.leaving.Step != left.Step) {
		return nil // the person has answered meanwhile
	}
	if err != nil {
		return err
	}
	next := *p.leaving
	switch {
	case left.Error != "":
		next.Step, next.Error = wire.LeavingFailed, wire.ErrorText(errors.New(left.Error))
	case left.Step == wire.LeavingDeletes:
		return ignoreMoved(s.stepLeaving(ctx, p, nil))
	default:
		var loss *Loss
		if json.Unmarshal(left.Loss, &loss) != nil || loss == nil {
			return refusedRequest
		}
		loss.clean()
		loss.Unchecked = clean(loss.Unchecked)
		if !loss.within(next.Loss) {
			next.Step, next.Loss = wire.LeavingAsks, loss
		} else if left.Step == wire.LeavingLooks {
			next.Step = wire.LeavingTeardown
		} else {
			next.Step = wire.LeavingDeletes
		}
	}
	return ignoreMoved(s.stepLeaving(ctx, p, &next))
}

// errMoved is for a step that has ended meanwhile.
var errMoved = &refusal{http.StatusConflict, "leaving", "The project has just gone on to another step. Look at it again."}

func ignoreMoved(err error) error {
	if errors.Is(err, errMoved) {
		return nil
	}
	return err
}

// stepLeaving takes a project to the next step, or off its machine if that is nil.
func (s *server) stepLeaving(ctx context.Context, p placedProject, next *Leaving) error {
	if err := s.store.stepLeaving(ctx, p, next); err != nil {
		return err
	}
	s.changes.tell(p.owner, projectsKey(p.owner))
	step := "off"
	if next != nil {
		step = next.Step
	}
	slog.Info("project leaves its machine", "project", p.name, "machine", p.machine, "step", step)
	return nil
}

// watchLeaving has the person decide about the projects that should leave a machine whose runner does not come back.
func (s *server) watchLeaving(ctx context.Context) {
	lasts, err := time.ParseDuration(startLasts)
	if err != nil {
		panic(err) // a wrong build
	}
	away := map[string]time.Time{} // since when the runner of a machine is not there
	for {
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
		all, err := s.store.leaving(ctx)
		if err == nil {
			maps.DeleteFunc(away, func(machine string, _ time.Time) bool {
				return !slices.ContainsFunc(all, func(p placedProject) bool { return p.machine == machine })
			})
		}
		for _, p := range all {
			if err != nil {
				break
			}
			err = s.lookAfter(ctx, p, away, lasts)
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("could not look after the projects that leave their machines", "error", err)
		}
	}
}

func (s *server) lookAfter(ctx context.Context, p placedProject, away map[string]time.Time, lasts time.Duration) error {
	if s.runners.get(p.machine) != nil || s.runners.updating(p.machine) {
		delete(away, p.machine)
		return nil
	}
	if away[p.machine].IsZero() {
		away[p.machine] = time.Now()
	}
	m, err := s.store.createdMachine(ctx, p.machine)
	if err != nil {
		return err
	}
	left := max(lasts-time.Since(away[p.machine]), 0)
	why := ""
	if s.backend.has(m) {
		why = s.backend.unreachable(m, left)
	} else if left == 0 {
		why = refusedNotConnected.Text
	}
	if m.Deletion.runs() || why == "" && !m.is(stateGone) {
		return nil
	}
	delete(away, p.machine)
	if m.is(stateGone) || p.leaving.Loss != nil && p.leaving.Loss.Unchecked != "" {
		return ignoreMoved(s.stepLeaving(ctx, p, nil))
	}
	next := *p.leaving
	next.Step, next.Loss = wire.LeavingAsks, unchecked(why)
	return ignoreMoved(s.stepLeaving(ctx, p, &next))
}

// placedProject is a project with the machine that it is on, if it is on one.
type placedProject struct {
	owner, name, machine string
	leaving              *Leaving
}

const placedColumns = `p.owner::text, p.name, coalesce(machine::text, ''), leaving`

func scanPlaced(row pgx.CollectableRow) (p placedProject, err error) {
	err = row.Scan(&p.owner, &p.name, &p.machine, &p.leaving)
	return p, err
}

func (s *store) placed(ctx context.Context, owner, name string) (placedProject, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+placedColumns+` FROM projects p LEFT JOIN project_machines USING (owner, name) WHERE owner = $1 AND name = $2`, owner, name)
	p, err := pgx.CollectExactlyOneRow(rows, scanPlaced)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoProject
	}
	return p, err
}

// leaving returns the projects of all people for which a runner has something to do.
func (s *store) leaving(ctx context.Context) ([]placedProject, error) {
	rows, _ := s.db.Query(ctx, `SELECT `+placedColumns+` FROM project_machines p WHERE leaving->>'step' NOT IN ($1, $2)`, wire.LeavingAsks, wire.LeavingFailed)
	return pgx.CollectRows(rows, scanPlaced)
}

// stillThere is the condition that a project is still where the caller has read it.
const stillThere = ` WHERE owner = $1 AND name = $2 AND machine = $3 AND coalesce(leaving->>'id', '') = $4 AND coalesce(leaving->>'step', '') = $5`

func (s *store) changeLeaving(ctx context.Context, p placedProject, change string, more ...any) error {
	id, step := "", ""
	if p.leaving != nil {
		id, step = p.leaving.ID, p.leaving.Step
	}
	done, err := s.db.Exec(ctx, change+stillThere, append([]any{p.owner, p.name, p.machine, id, step}, more...)...)
	if err == nil && done.RowsAffected() == 0 {
		err = errMoved
	}
	return err
}

func (s *store) stepLeaving(ctx context.Context, p placedProject, next *Leaving) error {
	if next == nil {
		return s.changeLeaving(ctx, p, `DELETE FROM project_machines`)
	}
	return s.changeLeaving(ctx, p, `UPDATE project_machines SET leaving = $6`, next)
}

func (s *store) stayOn(ctx context.Context, p placedProject) error {
	return s.changeLeaving(ctx, p, `UPDATE project_machines SET leaving = NULL`)
}
