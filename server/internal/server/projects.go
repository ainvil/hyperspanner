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
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
	// Setup is how far the project is there, or nil if the runner of that machine has not said it.
	Setup *Setup `json:"setup"`
	// UpdateEvery is nil if the project follows the person's own setting.
	UpdateEvery *updateEvery `json:"updateEvery"`
	// Leaving is nil unless the person wants to take the project off its machine.
	Leaving *Leaving `json:"leaving"`
}

// Setup is how far the scripts of a folder in the person's repo are on a machine.
type Setup struct {
	wire.Setup
	// OutOfDate: main has changed in the folder, or in one that projects can share, since setup has worked there last.
	OutOfDate bool `json:"outOfDate"`
}

// setupFor compares what a runner has said with the hashes of main. Without those, nothing is out of date.
func setupFor(said *wire.Setup, folder, shared string) *Setup {
	if said == nil {
		return nil
	}
	s := &Setup{*said, said.Folder != "" && folder != "" && (said.Folder != folder || said.Shared != shared)}
	s.Folder, s.Shared, s.Asked = "", "", nil // only for the server
	return s
}

// updateEvery is a number of days between the automatic updates of a project, or 0 if nothing runs by itself.
type updateEvery int

func (e updateEvery) MarshalJSON() ([]byte, error) { return orNever(int(e)), nil }

func (e *updateEvery) UnmarshalJSON(b []byte) error {
	days, ok := readOrNever(b, 365)
	if !ok {
		return refusedUpdates
	}
	*e = updateEvery(days)
	return nil
}

// mainProject is a project of the branch main.
type mainProject struct {
	projectFile
	folder string // its hash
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
func projectsOf(r *repo.Repo, commit repo.Hash) (projects map[string]mainProject, folders repo.Folders, err error) {
	files, err := r.Projects(commit)
	var wrong *repo.Error
	if errors.As(err, &wrong) {
		return nil, folders, refusedProject(wrong)
	}
	if err == nil {
		folders, err = r.Folders(commit)
	}
	if err != nil {
		return nil, folders, err
	}
	projects = map[string]mainProject{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file, err := readProject(files[name])
		if err != nil {
			return nil, folders, refusedProject(fmt.Errorf("The project “%s” has a %s that is not valid:\n%w", name, repo.ProjectFile, err))
		}
		projects[name] = mainProject{file, folders.Projects[name]}
	}
	return projects, folders, nil
}

func refusedProject(err error) error {
	return &refusal{http.StatusBadRequest, "bad_project", wire.ErrorText(err)}
}

// maxSetupScript is for the script in the request for a new project.
const maxSetupScript = 256 << 10

// addProject is the person's yes to a new project, which a commit on main brings. It changes nothing that main has.
func (s *server) addProject(w http.ResponseWriter, r *http.Request, app App) {
	var q struct {
		Name  string
		Repos []string
		Setup string
		Size  *Size
	}
	// In JSON, a byte of the script can take six.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*maxSetupScript)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	file, err := newProjectFile(q.Repos, q.Size)
	var setup []byte
	if err == nil {
		setup, err = newScript(q.Setup)
	}
	if err == nil {
		err = s.commitProject(ctx, app.owner, q.Name, file, setup)
	}
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
		slog.Info("project added", "project", q.Name, "by", app.ID)
	}
	answerDone(w, err)
}

// newProjectFile writes a project.json, without what the person has left out.
func newProjectFile(repos []string, size *Size) ([]byte, error) {
	text, err := json.MarshalIndent(struct {
		Repos []string `json:"repos"`
		Size  *Size    `json:"size,omitempty"`
	}{repos, size}, "", "  ")
	if err != nil {
		return nil, err
	}
	if _, err := readProject(text); err != nil {
		return nil, refusedProject(fmt.Errorf("The project is not valid: %w", err))
	}
	return append(text, '\n'), nil
}

// newScript returns the file for a script that the person has typed, or nil if they have typed nothing.
func newScript(text string) ([]byte, error) {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), " \t\n")
	switch {
	case text == "":
		return nil, nil
	case len(text) > maxSetupScript:
		return nil, refusedProject(fmt.Errorf("The script has more than %d KiB.", maxSetupScript>>10))
	case !strings.HasPrefix(text, "#!"):
		return nil, refusedProject(errors.New("The script has to begin with a line that names its language, such as #!/bin/bash."))
	}
	return []byte(text + "\n"), nil
}

func (s *server) commitProject(ctx context.Context, owner, name string, file, setup []byte) error {
	unlock, err := s.repos.lock(ctx, owner)
	if err != nil {
		return err
	}
	defer unlock()
	saved, objects, err := s.openRepo(ctx, owner)
	if err != nil {
		return err
	}
	commit, err := objects.AddProject(saved.main, name, file, setup)
	var wrong *repo.Error
	if errors.Is(err, repo.ErrProjectExists) {
		return refusedProjectExists
	} else if errors.As(err, &wrong) {
		return refusedProject(wrong)
	} else if err != nil {
		return err
	}
	projects, folders, err := projectsOf(objects, commit)
	if err != nil {
		return err
	}
	next := savedRepo{main: commit, branches: saved.branches}
	pack, err := objects.Pack(next.tips())
	if errors.As(err, &wrong) {
		return refusedProject(wrong)
	} else if err != nil {
		return err
	}
	return s.store.changeRepo(ctx, owner, saved, repoChange{pack: pack, main: commit, projects: projects, folders: folders})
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
	m, err := s.takesProjects(ctx, app.owner, q.Machine)
	if err == nil {
		err = s.store.placeProject(ctx, app.owner, name, m.ID, false)
	}
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
		slog.Info("project put on a machine", "project", name, "machine", m.ID, "by", app.ID)
	}
	answerDone(w, err)
}

// changeProject changes how often a project updates itself.
func (s *server) changeProject(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ UpdateEvery json.RawMessage }
	var every *updateEvery
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q)
	if err != nil || q.UpdateEvery == nil {
		err = refusedRequest
	} else {
		err = json.Unmarshal(q.UpdateEvery, &every)
	}
	if err == nil {
		err = s.store.setUpdateEvery(r.Context(), app.owner, r.PathValue("name"), every)
	}
	if err == nil {
		s.changes.tell(app.owner, projectsKey(app.owner))
	}
	answerDone(w, err)
}

// projectOutput gives out what the last script of a project has printed on its machine.
func (s *server) projectOutput(w http.ResponseWriter, r *http.Request, app App) {
	name := r.PathValue("name")
	p, err := s.store.placed(r.Context(), app.owner, name)
	if err == nil && p.machine == "" {
		err = refusedNotPlaced
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.answerOutput(w, r, app.owner, p.machine, name)
}

// personalOutput does the same for the scripts in the folder personal/.
func (s *server) personalOutput(w http.ResponseWriter, r *http.Request, app App) {
	s.answerOutput(w, r, app.owner, r.PathValue("id"), "")
}

// answerOutput asks the runner of the machine, which has the output. It does not wake a machine. Without a project, it is for personal/.
func (s *server) answerOutput(w http.ResponseWriter, r *http.Request, owner, machine, project string) {
	sent, err := s.readOutput(r.Context(), owner, machine, project)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"step": sent.step, "output": sent.text})
}

func (s *server) readOutput(ctx context.Context, owner, machine, project string) (sentLog, error) {
	c, err := s.runnerFrom(ctx, owner, machine, false, sendsOutput, refusedNoOutput)
	if err != nil {
		return sentLog{}, err
	}
	return c.askLog(ctx, map[string]any{"t": "output", "project": project}, refusedNotConnected, refusedNoAnswer)
}

// updateProject has the machine of a project update it now.
func (s *server) updateProject(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	answerDone(w, s.askProjectUpdate(ctx, app.owner, app.ID, r.PathValue("name"), ""))
}

// askProjectUpdate refuses if the project is not on this machine any more. An empty ID stands for the one that it is on.
func (s *server) askProjectUpdate(ctx context.Context, owner, by, name, machine string) error {
	p, err := s.store.placed(ctx, owner, name)
	switch {
	case err != nil:
		return err
	case p.machine == "" || machine != "" && p.machine != machine:
		return refusedNotPlaced
	case p.leaving.out():
		return refusedLeaves
	}
	return s.askUpdate(ctx, owner, by, p.machine, name, func(id string) error {
		_, err := s.store.db.Exec(ctx, `UPDATE project_machines SET update_asked = $4 WHERE owner = $1 AND name = $2 AND machine = $3`, owner, name, p.machine, id)
		return err
	})
}

// updatePersonal does the same for the scripts in the folder personal/.
func (s *server) updatePersonal(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	answerDone(w, s.askPersonalUpdate(ctx, app.owner, app.ID, r.PathValue("id")))
}

func (s *server) askPersonalUpdate(ctx context.Context, owner, by, machine string) error {
	return s.askUpdate(ctx, owner, by, machine, personalFolder, func(id string) error {
		_, err := s.store.db.Exec(ctx, `UPDATE machines SET update_asked = $3 WHERE owner = $1 AND id = $2`, owner, machine, id)
		return err
	})
}

// personalFolder stands for the folder personal/ in the log.
const personalFolder = "personal/"

// askUpdate notes the ID of the request, which the runner finds in its list, and wakes the machine.
func (s *server) askUpdate(ctx context.Context, owner, by, machine, what string, note func(id string) error) error {
	m, err := s.store.machine(ctx, owner, machine)
	if err != nil {
		return err
	}
	switch {
	case m.is(stateGone):
		return refusedGone
	case m.Deletion.runs():
		return refusedDeleting
	case !s.backend.has(m) && s.runners.get(m.ID) == nil:
		return s.notConnected(m) // nothing can wake it
	}
	if err := note(newSecret()); err != nil {
		return err
	}
	slog.Info("update asked for", "of", what, "machine", m.ID, "by", by)
	return s.wakeForProjects(ctx, m)
}

// wakeForProjects has the runner of a machine read its list of projects, and wakes the machine for that.
func (s *server) wakeForProjects(ctx context.Context, m Machine) (err error) {
	if s.backend.has(m) {
		_, err = s.backend.wake(ctx, m.owner, m.ID)
	}
	s.changes.tell(m.owner, projectsKey(m.owner))
	return err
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
	ended := map[string]*wire.Left{}
	// PostgreSQL cannot look into JSON with the character U+0000, which the output of a script can have.
	q.Machine.Error = wire.ErrorText(errors.New(q.Machine.Error))
	for name, setup := range q.Projects {
		setup.Error = wire.ErrorText(errors.New(setup.Error))
		if setup.Left != nil {
			ended[name], setup.Left = setup.Left, nil // what would be lost stays in the database only until the person has answered
		}
		q.Projects[name] = setup
	}
	// This ends if the runner goes away, so that it does not replace something newer. The runner then sends it again.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	err := s.store.saveSetups(ctx, m.ID, secretOf(r), q)
	for name, left := range ended {
		if err == nil {
			err = s.goOnLeaving(ctx, m, name, *left)
		}
	}
	if err != nil {
		fail(w, err) // the runner then sends all of it again
		return
	}
	s.changes.tell(m.owner)
	w.WriteHeader(http.StatusNoContent)
}

// readFolders reads the hashes of the folders on main that a server from before them did not keep.
func (s *server) readFolders(ctx context.Context) error {
	rows, _ := s.store.db.Query(ctx, `SELECT owner::text FROM repos WHERE main IS NOT NULL AND shared IS NULL`)
	owners, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, owner := range owners {
		saved, err := s.store.repo(ctx, owner, true)
		if err != nil {
			return err
		}
		objects, err := repo.Open(saved.pack)
		if err != nil {
			return err
		}
		folders, err := objects.Folders(saved.main)
		if err != nil {
			return err
		}
		var batch pgx.Batch
		batch.Queue(`UPDATE repos SET personal = $2, shared = $3 WHERE owner = $1`, owner, folders.Personal, folders.Shared)
		for name, folder := range folders.Projects {
			batch.Queue(`UPDATE projects SET folder = $3 WHERE owner = $1 AND name = $2`, owner, name, folder)
		}
		if err := s.store.db.SendBatch(ctx, &batch).Close(); err != nil {
			return err
		}
	}
	return err
}

// projectsStay refuses a new main without a project that is on a machine: its script teardown would be gone before it could run.
func projectsStay(ctx context.Context, db querier, owner string, projects map[string]mainProject) error {
	rows, _ := db.Query(ctx, `SELECT name FROM project_machines WHERE owner = $1 AND name <> ALL($2) ORDER BY name`, owner, slices.AppendSeq([]string{}, maps.Keys(projects)))
	gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err == nil && len(gone) > 0 {
		err = &refusal{http.StatusConflict, "project_on_machine", fmt.Sprintf("The branch no longer has the project “%s”, which is on a machine. Take the project off its machine first.", gone[0])}
	}
	return err
}

// queueProjects makes these the projects of the person. One that stays keeps its machine and its setting.
func queueProjects(batch *pgx.Batch, owner string, projects map[string]mainProject) {
	names := slices.AppendSeq([]string{}, maps.Keys(projects)) // not nil, which would be NULL
	batch.Queue(`DELETE FROM projects WHERE owner = $1 AND name <> ALL($2)`, owner, names)
	for name, p := range projects {
		batch.Queue(`INSERT INTO projects (owner, name, file, folder) VALUES ($1, $2, $3, $4)
			ON CONFLICT (owner, name) DO UPDATE SET file = excluded.file, folder = excluded.folder`, owner, name, p.projectFile, p.folder)
	}
}

func (s *store) settings(ctx context.Context, person string) (now settings, err error) {
	err = s.db.QueryRow(ctx, `SELECT sleep_after, update_every, personal_update_every FROM people WHERE id = $1`, person).
		Scan(&now.SleepAfter, &now.UpdateEvery, &now.Personal)
	return now, err
}

// setUpdates changes the person's setting if `every` is not nil, and that of personal/ if `ofPersonal` is true.
func (s *store) setUpdates(ctx context.Context, person string, every *updateEvery, ofPersonal bool, personal *updateEvery) error {
	_, err := s.db.Exec(ctx, `
		UPDATE people SET update_every = coalesce($2, update_every), personal_update_every = CASE WHEN $3 THEN $4 ELSE personal_update_every END
		WHERE id = $1`, person, every, ofPersonal, personal)
	return err
}

func (s *store) projects(ctx context.Context, owner string) ([]Project, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT p.name, p.file, p.update_every, p.folder, coalesce(repos.shared, ''), m.id, project_machines.leaving, m.setup->'projects'->p.name, ARRAY(
			SELECT h.machine::text FROM project_history h JOIN machines ON machines.id = h.machine
			WHERE h.owner = p.owner AND h.name = p.name AND machines.removed IS NULL ORDER BY machines.created, machines.id)
		FROM projects p LEFT JOIN repos USING (owner) LEFT JOIN project_machines USING (owner, name) LEFT JOIN machines m ON m.id = project_machines.machine
		WHERE p.owner = $1 ORDER BY p.name`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p Project, err error) {
		var folder, shared string
		var said *wire.Setup
		err = row.Scan(&p.Name, &p.projectFile, &p.UpdateEvery, &folder, &shared, &p.Machine, &p.Leaving, &said, &p.Machines)
		p.Setup = setupFor(said, folder, shared)
		for _, address := range p.Repos {
			folder, _ := wire.RepoFolder(address) // readProject has checked it
			p.Folders = append(p.Folders, folder)
		}
		return p, err
	})
}

// machineProjects returns the projects on a machine with the commit that they are of, and when their scripts run.
func (s *store) machineProjects(ctx context.Context, m Machine) (list wire.MachineProjects, err error) {
	// One statement, so that all is of the same yes.
	type onMachine struct {
		File    projectFile
		Folder  string
		Every   int
		Asked   string
		Leaving *wire.Leaving
	}
	var projects map[string]onMachine
	err = s.db.QueryRow(ctx, `
		SELECT coalesce(main, ''), coalesce(shared, ''), coalesce(personal, ''), coalesce(personal_update_every, update_every),
			(SELECT update_asked FROM machines WHERE id = $2),
			coalesce((SELECT json_object_agg(name, json_build_object('file', file, 'folder', folder, 'every', coalesce(p.update_every, people.update_every),
					'asked', update_asked, 'leaving', leaving))
				FROM projects p JOIN project_machines USING (owner, name) WHERE owner = $1 AND machine = $2), '{}')
		FROM people LEFT JOIN repos ON owner = people.id WHERE people.id = $1`,
		m.owner, m.ID).Scan(&list.Main, &list.Shared, &list.Personal.Folder, &list.Personal.Every, &list.Personal.Asked, &projects)
	list.Projects = []wire.MachineProject{}
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		at := projects[name]
		p := wire.MachineProject{Name: name, Repos: at.File.Repos, ScriptFolder: wire.ScriptFolder{Folder: at.Folder, Every: at.Every, Asked: at.Asked}, Leaving: at.Leaving}
		if at.File.Timeout != nil {
			p.Timeout = *at.File.Timeout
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

// placeProject refuses to move a project that is on another machine. The requests of agents for the project end.
// If asked is true, it also refuses without one for this machine.
func (s *store) placeProject(ctx context.Context, owner, name, machine string, asked bool) error {
	return s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		// This comes before the rows in the other tables, as in a yes that deletes the project, and the two do not wait for each other.
		err := lockProject(ctx, tx, owner, name)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO project_history (owner, name, machine) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, owner, name, machine); err != nil {
			return err
		}
		done, err := tx.Exec(ctx, `
			INSERT INTO project_machines (owner, name, machine) VALUES ($1, $2, $3)
			ON CONFLICT (owner, name) DO UPDATE SET machine = excluded.machine WHERE project_machines.machine = excluded.machine`, owner, name, machine)
		if err == nil && done.RowsAffected() == 0 {
			err = refusedPlaced
		}
		if err != nil {
			return err
		}
		asker, err := endPlaceRequest(ctx, tx, owner, name, machine)
		if err != nil {
			return err
		}
		if asker == "" && asked {
			return refusedNoRequest
		}
		if _, err := tx.Exec(ctx, `DELETE FROM project_requests WHERE owner = $1 AND name = $2`, owner, name); err != nil || asker == "" {
			return err
		}
		return saveAnswer(ctx, tx, owner, personsAnswer{Machine: asker, Project: name, Place: machine, Yes: true})
	})
}

const foreignKeyViolation = "23503"

// setUpdateEvery sets how often a project updates itself. With nil, it follows the person's own setting.
func (s *store) setUpdateEvery(ctx context.Context, owner, name string, every *updateEvery) error {
	done, err := s.db.Exec(ctx, `UPDATE projects SET update_every = $3 WHERE owner = $1 AND name = $2`, owner, name, every)
	if err == nil && done.RowsAffected() == 0 {
		err = refusedNoProject
	}
	return err
}
