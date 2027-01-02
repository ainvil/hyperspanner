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
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ainvil/hyperspanner/internal/wire"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// Project is a project on main, as the apps see it.
type Project struct {
	Name string `json:"name"` // of its folder
	projectFile
	// Machine is the ID of the machine that the project is on, or nil.
	Machine *string `json:"machine"`
	// Machines are the IDs of all machines that have or had the project, without those that are removed.
	Machines []string `json:"machines"`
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
		folder, err := repoFolder(address)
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

var (
	repoHost = regexp.MustCompile(`^[A-Za-z0-9\[][A-Za-z0-9._:\[\]-]*$`)
	repoUser = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	// sshRepo is the short form of an address for SSH, as in git@github.com:example/shop.git.
	// An address with two colons has git start a program.
	sshRepo = regexp.MustCompile(`^(?:[A-Za-z0-9_][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9._-]*:([^:].*)$`)

	errRepoAddress = errors.New("is not an address of a repo, such as https://github.com/example/shop.git or git@github.com:example/shop.git")
	errRepoSecret  = errors.New("has a login in it, which every machine of yours could read. Leave it out: git asks for it on the machine")
	errRepoFolder  = errors.New("does not end in a name that the repo's folder could have")
)

// repoFolder returns the name of the folder that a repo with this address gets, as git names it.
func repoFolder(address string) (string, error) {
	if !wire.ValidRepoAddress(address) {
		return "", errRepoAddress
	}
	var path string
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil {
			return "", errRepoAddress // err has the address
		}
		_, password := u.User.Password()
		switch u.Scheme {
		case "https", "http":
			if u.User != nil { // a token can stand in place of the name
				return "", errRepoSecret
			}
		case "ssh":
			if password {
				return "", errRepoSecret
			}
			if u.User != nil && !repoUser.MatchString(u.User.Username()) {
				return "", errRepoAddress
			}
		default:
			return "", errRepoAddress
		}
		if !repoHost.MatchString(u.Host) || strings.ContainsAny(address, "?#") {
			return "", errRepoAddress
		}
		_, path, _ = strings.Cut(address[strings.Index(address, "://")+3:], "/") // as written, since git does not decode it here
	} else if short := sshRepo.FindStringSubmatch(address); short != nil {
		if path = short[1]; strings.Contains(path, "@") { // as in name:password@host:path
			return "", errRepoSecret
		}
	} else {
		return "", errRepoAddress
	}
	name := strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
	name = name[strings.LastIndex(name, "/")+1:]
	if !wire.ValidName(name) || name == "." || name == ".." || strings.EqualFold(name, ".git") {
		return "", errRepoFolder
	}
	return name, nil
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
		s.changes.tell(app.owner)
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
		s.changes.tell(app.owner)
		slog.Info("project taken off its machine", "project", name, "by", app.ID)
	}
	answerDone(w, err)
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
		SELECT p.name, p.file, project_machines.machine, ARRAY(
			SELECT m.id::text FROM project_history h JOIN machines m ON m.id = h.machine
			WHERE h.owner = p.owner AND h.name = p.name AND m.removed IS NULL ORDER BY m.created, m.id)
		FROM projects p LEFT JOIN project_machines USING (owner, name) WHERE p.owner = $1 ORDER BY p.name`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p Project, err error) {
		err = row.Scan(&p.Name, &p.projectFile, &p.Machine, &p.Machines)
		return p, err
	})
}

// placeProject refuses to move a project that is on another machine.
func (s *store) placeProject(ctx context.Context, owner, name, machine string) error {
	err := s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		// First, since this locks the project, as a yes does before it deletes the row in project_machines. So the two do not wait for each other.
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
