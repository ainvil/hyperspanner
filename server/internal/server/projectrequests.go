package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// What agents do with the person's projects (docs/protocol.md, "Projects for agents").
// To put a project on a machine, each agent has to ask the person, since that machine can then read the project's secrets.

// projectRequest is such a request, as the apps see it.
type projectRequest struct {
	Project string    `json:"project"`
	Machine string    `json:"machine"` // where the project is to go
	Name    string    `json:"machineName"`
	Asked   time.Time `json:"asked"`
	By      Agent     `json:"by"`
}

// projectRequests lists those that wait for the person's answer, the oldest one first.
func (s *store) projectRequests(ctx context.Context, owner string) ([]projectRequest, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT q.name, q.machine::text, machines.name, asked, asker::text, askers.name, session, title
		FROM project_requests q JOIN machines ON machines.id = q.machine JOIN machines askers ON askers.id = asker
		WHERE q.owner = $1 AND machines.removed IS NULL AND askers.removed IS NULL ORDER BY asked, q.name, q.machine`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (q projectRequest, err error) {
		err = row.Scan(&q.Project, &q.Machine, &q.Name, &q.Asked, &q.By.Machine, &q.By.MachineName, &q.By.Session, &q.By.Title)
		return q, err
	})
}

// askForPlace keeps the request of an agent to put a project on a machine, which is its own if it names none.
func (s *server) askForPlace(w http.ResponseWriter, r *http.Request, from Machine) {
	var q struct {
		By               askedBy
		Project, Machine string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&q) != nil || !validSession.MatchString(q.By.Session) {
		fail(w, refusedRequest)
		return
	}
	if q.Machine == "" {
		q.Machine = from.ID
	}
	ctx, cancel := changing(r)
	defer cancel()
	by := q.By.on(from)
	m, err := s.takesProjects(ctx, from.owner, q.Machine)
	placed := false
	if err == nil {
		placed, err = s.store.askForPlace(ctx, from, q.Project, m.ID, by)
	}
	if err != nil {
		fail(w, err)
		return
	}
	if !placed {
		s.changes.tell(from.owner)
		slog.Info("an agent asks for a project to be put on a machine", "project", q.Project, "machine", m.ID, "by", by.inLog())
	}
	answer(w, http.StatusOK, map[string]any{"placed": placed, "machineName": m.Name})
}

// takesProjects returns the machine if a project can go there.
func (s *server) takesProjects(ctx context.Context, owner, id string) (Machine, error) {
	m, err := s.store.machine(ctx, owner, id)
	if err == nil && m.is(stateGone) {
		err = refusedGone
	} else if err == nil && m.Deletion.runs() {
		err = refusedDeleting
	}
	return m, err
}

// askForPlace says whether the project is on this machine already. Then there is nothing to ask for, and neither is there while the same request waits.
func (s *store) askForPlace(ctx context.Context, from Machine, project, machine string, by *Agent) (placed bool, err error) {
	err = s.onMachine(ctx, from.owner, machine, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, from.owner, project); err != nil {
			return err
		}
		var other bool
		var waiting int
		err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT FROM project_machines WHERE owner = $1 AND name = $2 AND machine = $3),
			EXISTS (SELECT FROM project_machines WHERE owner = $1 AND name = $2 AND machine <> $3),
			(SELECT count(*) FROM project_requests q JOIN machines ON machines.id = q.machine
				WHERE asker = $4 AND removed IS NULL AND (q.name, q.machine) <> ($2, $3::uuid))`, from.owner, project, machine, from.ID).Scan(&placed, &other, &waiting)
		switch {
		case err != nil || placed:
			return err
		case other:
			return refusedPlaced
		case waiting >= maxRequests:
			return refusedManyRequests
		}
		// One whose asker is removed does not count, so this agent takes its place.
		_, err = tx.Exec(ctx, `INSERT INTO project_requests AS q (owner, name, machine, asker, session, title) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (owner, name, machine) DO UPDATE SET asker = excluded.asker, session = excluded.session, title = excluded.title, asked = excluded.asked
			WHERE EXISTS (SELECT FROM machines WHERE id = q.asker AND removed IS NOT NULL)`,
			from.owner, project, machine, from.ID, by.Session, by.Title)
		return err
	})
	return placed, err
}

// lockProject keeps others from putting the project on a machine, or from taking it from main, until the transaction ends.
func lockProject(ctx context.Context, tx pgx.Tx, owner, name string) error {
	err := tx.QueryRow(ctx, `SELECT FROM projects WHERE owner = $1 AND name = $2 FOR NO KEY UPDATE`, owner, name).Scan()
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoProject
	}
	return err
}

// answerPlace is the person's answer to such a request. It names the machine that they have seen.
func (s *server) answerPlace(w http.ResponseWriter, r *http.Request, app App) {
	var q struct {
		Project, Machine string
		Yes              bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	m, err := s.store.machine(ctx, app.owner, q.Machine)
	if err == nil && q.Yes {
		m, err = s.takesProjects(ctx, app.owner, q.Machine)
	}
	if err == nil && q.Yes {
		err = s.store.placeProject(ctx, app.owner, q.Project, m.ID, true)
	} else if err == nil {
		err = s.store.refusePlace(ctx, app.owner, q.Project, m.ID)
	}
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
		slog.Info("request for a project answered", "project", q.Project, "machine", m.ID, "yes", q.Yes, "by", app.ID)
	}
	answerDone(w, err)
}

func (s *store) refusePlace(ctx context.Context, owner, project, machine string) error {
	return s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		err := lockProject(ctx, tx, owner, project)
		if errors.Is(err, refusedNoProject) {
			return refusedNoRequest // it went with the project
		} else if err != nil {
			return err
		}
		asker, err := endPlaceRequest(ctx, tx, owner, project, machine)
		if err != nil {
			return err
		}
		if asker == "" {
			return refusedNoRequest
		}
		return saveAnswer(ctx, tx, owner, personsAnswer{Machine: asker, Project: project, Place: machine})
	})
}

// endPlaceRequest returns the machine of the agent that has asked for this, or an empty text if none has.
func endPlaceRequest(ctx context.Context, tx pgx.Tx, owner, project, machine string) (asker string, err error) {
	var counts bool
	err = tx.QueryRow(ctx, `DELETE FROM project_requests USING machines WHERE machines.id = asker AND project_requests.owner = $1 AND project_requests.name = $2 AND machine = $3
		RETURNING asker::text, removed IS NULL`, owner, project, machine).Scan(&asker, &counts)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	if !counts {
		asker = ""
	}
	return asker, err
}

// projectForAgent is what an agent learns of a project.
type projectForAgent struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Repos       []string `json:"repos"`
	Machine     *string  `json:"machine"` // the ID of the one that it is on, or nil
	Setup       *Setup   `json:"setup,omitempty"`
	Leaving     string   `json:"leaving,omitempty"` // the step, if the project is to leave its machine
}

type machineForAgent struct {
	Machine string `json:"machine"` // the ID
	Name    string `json:"name"`
	Setup   *Setup `json:"setup,omitempty"` // of personal/
}

type projectRequestForAgent struct {
	Project string    `json:"project"`
	Machine string    `json:"machine"`
	Asked   time.Time `json:"asked"`
}

// mayRun says whether the agents of a machine may run the scripts on another one and read their output.
func (m Machine) mayRun(on string) bool { return m.ID == on || m.ReachesOthers }

// forAgent leaves out the error, which can have a part of the output. An agent gets that only where it may read the output.
func (s *Setup) forAgent() *Setup {
	if s == nil {
		return nil
	}
	short := *s
	short.Error = ""
	return &short
}

// projectsForAgents has the projects, how personal/ is on each machine, what waits for the person, and their last answers about branches and projects.
func (s *server) projectsForAgents(w http.ResponseWriter, r *http.Request, from Machine) {
	list, err := s.listForAgents(r.Context(), from)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, list)
}

func (s *server) listForAgents(ctx context.Context, from Machine) (map[string]any, error) {
	branches, err := s.branchesForAgents(ctx, from)
	if err != nil {
		return nil, err
	}
	all, err := s.store.projects(ctx, from.owner)
	if err != nil {
		return nil, err
	}
	projects := make([]projectForAgent, len(all))
	for i, p := range all {
		projects[i] = projectForAgent{Name: p.Name, Description: p.Description, Repos: p.Repos, Machine: p.Machine, Setup: p.Setup.forAgent()}
		if p.Leaving != nil {
			projects[i].Leaving = p.Leaving.Step
		}
	}
	there, err := s.store.machines(ctx, from.owner)
	if err != nil {
		return nil, err
	}
	machines := make([]machineForAgent, len(there))
	for i, m := range there {
		machines[i] = machineForAgent{m.ID, m.Name, m.Setup.forAgent()}
	}
	asked, err := s.store.projectRequests(ctx, from.owner)
	if err != nil {
		return nil, err
	}
	requests := []any{}
	for _, q := range branches {
		requests = append(requests, q)
	}
	for _, q := range asked {
		requests = append(requests, projectRequestForAgent{q.Project, q.Machine, q.Asked})
	}
	answers, err := s.answersFor(ctx, from, func(a personsAnswer) bool { return a.Folder == "" })
	return map[string]any{"projects": projects, "machines": machines, "requests": requests, "answers": answers}, err
}

// scriptsOf returns the machine and the project that an agent's request is about. Without a project, it is about personal/ on the machine.
// It refuses if the agent may not run scripts there.
func (s *server) scriptsOf(r *http.Request, from Machine) (machine, project string, err error) {
	machine, project = r.PathValue("id"), r.PathValue("name")
	if project != "" {
		p, err := s.store.placed(r.Context(), from.owner, project)
		if err != nil {
			return "", "", err
		}
		if p.machine == "" {
			return "", "", refusedNotPlaced
		}
		machine = p.machine
	}
	if !from.mayRun(machine) {
		return "", "", refusedNoPermission
	}
	return machine, project, nil
}

// updateForAgent does not ask the person: it runs only what is on main.
func (s *server) updateForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	var q struct{ By askedBy }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&q) != nil || !validSession.MatchString(q.By.Session) {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	machine, project, err := s.scriptsOf(r, from)
	by := q.By.on(from).inLog()
	if err == nil && project != "" {
		err = s.askProjectUpdate(ctx, from.owner, by, project, machine)
	} else if err == nil {
		err = s.askPersonalUpdate(ctx, from.owner, by, machine)
	}
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, struct{}{})
}

// outputForAgent also says how the setup is, since the output alone does not say whether its script still runs.
func (s *server) outputForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	machine, project, err := s.scriptsOf(r, from)
	var sent sentLog
	if err == nil {
		sent, err = s.readOutput(r.Context(), from.owner, machine, project)
	}
	var setup *Setup
	pending := false
	if err == nil {
		setup, pending, err = s.store.setupOn(r.Context(), from.owner, machine, project)
	}
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"setup": setup, "pending": pending, "step": sent.step, "output": sent.text})
}

// setupOn returns nil if the runner has not said it. A run is pending if somebody has asked for it and it has not begun.
func (s *store) setupOn(ctx context.Context, owner, machine, project string) (setup *Setup, pending bool, err error) {
	var said *wire.Setup
	var asked string
	if project == "" {
		err = s.db.QueryRow(ctx, `SELECT setup->'machine', update_asked FROM machines WHERE owner = $1 AND id = $2`, owner, machine).Scan(&said, &asked)
	} else {
		err = s.db.QueryRow(ctx, `SELECT setup->'projects'->$3, project_machines.update_asked
			FROM project_machines JOIN machines ON machines.id = machine WHERE project_machines.owner = $1 AND machine = $2 AND project_machines.name = $3`,
			owner, machine, project).Scan(&said, &asked)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNotPlaced // it has left in the meantime
	}
	pending = asked != "" && said != nil && said.State != wire.SetupRuns && said.Asked != nil && *said.Asked != asked
	return setupFor(said, "", ""), pending, err
}
