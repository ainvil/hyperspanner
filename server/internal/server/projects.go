package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ainvil/hyperspanner/internal/wire"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// Project is a project on main, as the apps see it.
type Project struct {
	Name string `json:"name"` // of its folder
	projectFile
	// Folders are the names that the folders of the Repos have in the project's folder, in the same order.
	Folders []string `json:"folders"`
	// Machine is the ID of the machine that the project is on, or nil.
	Machine *string `json:"machine"`
	// Machines are the IDs of all machines that have or had the project, without those that are removed.
	Machines []string `json:"machines"`
	// Setup is what the runner of that machine has said about the project, or nil.
	Setup *wire.Setup `json:"setup"`
}

// projectFile is what a project.json says.
type projectFile struct {
	Description string   `json:"description"`
	Repos       []string `json:"repos"`
	Size        *Size    `json:"size"`    // of a new machine for the project, or nil
	Timeout     *int     `json:"timeout"` // in minutes, for each script, or nil
}

// maxTimeout is the longest time for a script: a day.
const maxTimeout = 24 * 60

func readProject(text []byte) (p projectFile, err error) {
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields() // a field with a typing mistake would else do nothing
	if err := d.Decode(&p); err != nil {
		return p, notRead(err)
	}
	if _, err := d.Token(); err != io.EOF {
		return p, errors.New("something follows the object")
	}
	if len(p.Repos) == 0 {
		return p, errors.New(`it has no "repos", the list with the address of each repo`)
	}
	addresses := map[string]int{}
	for i, address := range p.Repos {
		folder, err := wire.RepoFolder(address)
		if err != nil {
			return p, fmt.Errorf(`number %d of the "repos" %w`, i+1, err) // without the address, which can have a password
		}
		if other := addresses[folder]; other > 0 {
			return p, fmt.Errorf(`number %d and number %d of the "repos" would both get the folder %q`, other, i+1, folder)
		}
		addresses[folder] = i + 1
	}
	if p.Size != nil {
		if *p.Size = p.Size.filled(); !p.Size.valid() {
			return p, errors.New(`the "size" needs at least one processor, one MiB of memory and one GiB of disk`)
		}
	}
	if p.Timeout != nil && (*p.Timeout < 1 || *p.Timeout > maxTimeout) {
		return p, fmt.Errorf(`the "timeout" has to be a number of minutes from 1 to %d, which is a day`, maxTimeout)
	}
	return p, nil
}

// notRead says why the text is not the JSON of a project.
func notRead(err error) error {
	var other *json.UnmarshalTypeError
	switch {
	case err == io.EOF:
		return errors.New("the file is empty")
	case err == io.ErrUnexpectedEOF:
		return errors.New("the file ends too early")
	case errors.As(err, &other) && other.Field == "":
		return errors.New("the file has to hold a JSON object")
	case errors.As(err, &other):
		return fmt.Errorf("the %q cannot be a %s", other.Field, other.Value)
	}
	return err
}

// projectsOf reads the projects of a commit. The error is a refusal if one of them is not valid.
func projectsOf(r *repo.Repo, commit repo.Hash) (map[string]projectFile, error) {
	files, err := r.Projects(commit)
	var wrong *repo.Error
	if errors.As(err, &wrong) {
		return nil, refusedProject(wrong)
	}
	if err != nil {
		return nil, err
	}
	projects := map[string]projectFile{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if projects[name], err = readProject(files[name]); err != nil {
			return nil, refusedProject(fmt.Errorf("The project “%s” has a %s that is not valid:\n%w", name, repo.ProjectFile, err))
		}
	}
	return projects, nil
}

func refusedProject(err error) error {
	return &refusal{http.StatusBadRequest, "bad_project", wire.ErrorText(err)}
}

// placeProject puts a project on a machine.
func (s *server) placeProject(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Machine string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	name := r.PathValue("name")
	m, err := s.store.machine(ctx, app.owner, q.Machine)
	if err == nil && m.is(stateGone) {
		err = refusedGone
	} else if err == nil && m.Deletion.runs() {
		err = refusedDeleting
	}
	if err == nil {
		err = s.store.placeProject(ctx, app.owner, name, m.ID)
	}
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
		slog.Info("project put on a machine", "project", name, "machine", m.ID, "by", app.ID)
	}
	answerDone(w, err)
}

// takeProjectOff ends that the project is on a machine, if it is on one.
func (s *server) takeProjectOff(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	name := r.PathValue("name")
	err := s.store.takeProjectOff(ctx, app.owner, name)
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
		slog.Info("project taken off its machine", "project", name, "by", app.ID)
	}
	answerDone(w, err)
}

// projectsKey is the key in changes of what the runners of a person's machines have to set up.
func projectsKey(owner string) string { return owner + " projects" }

// tellProjects has the runner read the list of its projects, now and after each change of main and of what is on which machine.
func (s *server) tellProjects(l *link, owner string) {
	s.afterChanges(l, projectsKey(owner), func() error {
		return l.conn.WriteRecord(map[string]any{"t": "projects"})
	})
}

func (s *server) runnerProjects(w http.ResponseWriter, r *http.Request, m Machine) {
	list, err := s.store.machineProjects(r.Context(), m)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, list)
}

// maxSetupsBytes is for what a runner says about all projects that a person can have.
const maxSetupsBytes = 8 << 20

// saveSetups keeps how far a runner is with setting up its machine and the projects there.
func (s *server) saveSetups(w http.ResponseWriter, r *http.Request, m Machine) {
	// The server has a shorter limit for other requests.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(wire.UploadTimeout)); err != nil {
		fail(w, err)
		return
	}
	var q wire.Setups
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSetupsBytes)).Decode(&q); err != nil || q.Machine.State == "" || q.Projects == nil {
		fail(w, refusedRequest)
		return
	}
	// PostgreSQL cannot look into JSON with the character U+0000, which the output of a script can have.
	q.Machine.Error = wire.ErrorText(errors.New(q.Machine.Error))
	for name, setup := range q.Projects {
		setup.Error = wire.ErrorText(errors.New(setup.Error))
		q.Projects[name] = setup
	}
	// This ends if the runner goes away, so that it does not replace something newer. The runner then sends it again.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.store.saveSetups(ctx, m.ID, secretOf(r), q); err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(m.owner)
	w.WriteHeader(http.StatusNoContent)
}

// queueProjects makes these the projects of the person. One that stays keeps its machine.
func queueProjects(batch *pgx.Batch, owner string, projects map[string]projectFile) {
	names := slices.AppendSeq([]string{}, maps.Keys(projects)) // not nil, which would be NULL
	batch.Queue(`DELETE FROM projects WHERE owner = $1 AND name <> ALL($2)`, owner, names)
	for name, file := range projects {
		batch.Queue(`INSERT INTO projects (owner, name, file) VALUES ($1, $2, $3)
			ON CONFLICT (owner, name) DO UPDATE SET file = excluded.file`, owner, name, file)
	}
}

func (s *store) projects(ctx context.Context, owner string) ([]Project, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT p.name, p.file, m.id, m.setup->'projects'->p.name, ARRAY(
			SELECT h.machine::text FROM project_history h JOIN machines ON machines.id = h.machine
			WHERE h.owner = p.owner AND h.name = p.name AND machines.removed IS NULL ORDER BY machines.created, machines.id)
		FROM projects p LEFT JOIN project_machines USING (owner, name) LEFT JOIN machines m ON m.id = project_machines.machine
		WHERE p.owner = $1 ORDER BY p.name`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p Project, err error) {
		err = row.Scan(&p.Name, &p.projectFile, &p.Machine, &p.Setup, &p.Machines)
		for _, address := range p.Repos {
			folder, _ := wire.RepoFolder(address) // readProject has checked it
			p.Folders = append(p.Folders, folder)
		}
		return p, err
	})
}

// machineProjects returns the projects on a machine with the commit that they are of.
func (s *store) machineProjects(ctx context.Context, m Machine) (list wire.MachineProjects, err error) {
	// One statement, so that both are of the same yes.
	var projects map[string]projectFile
	err = s.db.QueryRow(ctx, `
		SELECT coalesce((SELECT main FROM repos WHERE owner = $1), ''),
			coalesce((SELECT json_object_agg(name, file) FROM projects JOIN project_machines USING (owner, name) WHERE owner = $1 AND machine = $2), '{}')`,
		m.owner, m.ID).Scan(&list.Main, &projects)
	list.Projects = []wire.MachineProject{}
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		file := projects[name]
		p := wire.MachineProject{Name: name, Repos: file.Repos}
		if file.Timeout != nil {
			p.Timeout = *file.Timeout
		}
		list.Projects = append(list.Projects, p)
	}
	return list, err
}

// saveSetups looks at the key again, as saveSessions does.
func (s *store) saveSetups(ctx context.Context, machine, key string, setups wire.Setups) error {
	done, err := s.db.Exec(ctx, `UPDATE machines SET setup = $3 WHERE id = $1 AND key_hash = $2 AND removed IS NULL`, machine, hash(key), setups)
	if err == nil && done.RowsAffected() == 0 {
		err = refusedUnknownKey
	}
	return err
}

// placeProject refuses to move a project that is on another machine.
func (s *store) placeProject(ctx context.Context, owner, name, machine string) error {
	err := s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		// A new row locks the project. So it comes before the row in project_machines, as in a yes that deletes both, and the two do not wait for each other.
		if _, err := tx.Exec(ctx, `INSERT INTO project_history (owner, name, machine) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, owner, name, machine); err != nil {
			return err
		}
		done, err := tx.Exec(ctx, `
			INSERT INTO project_machines (owner, name, machine) VALUES ($1, $2, $3)
			ON CONFLICT (owner, name) DO UPDATE SET machine = excluded.machine WHERE project_machines.machine = excluded.machine`, owner, name, machine)
		if err == nil && done.RowsAffected() == 0 {
			err = refusedPlaced
		}
		return err
	})
	var problem *pgconn.PgError
	if errors.As(err, &problem) && problem.Code == foreignKeyViolation {
		err = refusedNoProject
	}
	return err
}

const foreignKeyViolation = "23503"

func (s *store) takeProjectOff(ctx context.Context, owner, name string) error {
	err := s.db.QueryRow(ctx, `
		WITH ended AS (DELETE FROM project_machines WHERE owner = $1 AND name = $2)
		SELECT FROM projects WHERE owner = $1 AND name = $2`, owner, name).Scan()
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoProject
	}
	return err
}
