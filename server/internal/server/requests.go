package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// Each machine can ask the person to let main move to a branch, by pushing it, and to link a folder (docs/protocol.md, "Requests for plugins").
// Nothing of either runs before the yes, so this does not need the permission to reach the other machines.

// pluginRequest is such a request, as the apps see it. What somebody has pushed to the remote asks in the same way: then the machine is empty,
// and its name is the host of the remote (remote.go). A request has either a branch with its commit, or a folder with the session that asks.
type pluginRequest struct {
	Machine     string    `json:"machine"`
	MachineName string    `json:"machineName"`
	Asked       time.Time `json:"asked"`
	Branch      string    `json:"branch,omitempty"`
	Commit      string    `json:"commit,omitempty"`
	Folder      string    `json:"folder,omitempty"`
	Session     string    `json:"session,omitempty"`
	Title       string    `json:"title,omitempty"`
}

// remoteHost is the host of the address of the person's remote. The query has a column named owner.
const remoteHost = `(SELECT split_part(address, '/', 3) FROM remotes WHERE remotes.owner = waiting.owner)`

// requests lists those that wait for the person's answer, the oldest one first.
func (s *store) requests(ctx context.Context, owner string) ([]pluginRequest, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT coalesce(machine::text, ''), coalesce(machines.name, `+remoteHost+`, ''), asked, branch, commit, folder, session, title FROM (
			SELECT owner, machine, pushed AS asked, name AS branch, commit, '' AS folder, '' AS session, '' AS title
			FROM branches WHERE owner = $1 AND NOT refused
			UNION ALL SELECT owner, machine, asked, '', '', folder, session, title FROM link_requests WHERE owner = $1
		) AS waiting LEFT JOIN machines ON machines.id = machine ORDER BY asked, branch, folder`, owner)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[pluginRequest])
}

// personsAnswer is one of the person's last answers.
type personsAnswer struct {
	Machine  string    `json:"-"`
	Branch   string    `json:"branch,omitempty"`
	Commit   string    `json:"commit,omitempty"`
	Folder   string    `json:"folder,omitempty"`
	Project  string    `json:"project,omitempty"`
	Place    string    `json:"machine,omitempty"` // where the project was to go
	Yes      bool      `json:"yes"`
	Answered time.Time `json:"answered"`
}

// keptAnswers is how many answers the server keeps for each person.
const keptAnswers = 50

// queueAnswer keeps an answer, and forgets the oldest ones.
// It takes a lock on the machine, which comes before the one on the person's row (schema/16.sql).
func queueAnswer(batch *pgx.Batch, owner string, a personsAnswer) {
	batch.Queue(`INSERT INTO answers (owner, machine, branch, commit, folder, project, place, yes)
		VALUES ($1, nullif($2, '')::uuid, nullif($3, ''), nullif($4, ''), nullif($5, ''), nullif($6, ''), nullif($7, '')::uuid, $8)`,
		owner, a.Machine, a.Branch, a.Commit, a.Folder, a.Project, a.Place, a.Yes)
	batch.Queue(`DELETE FROM answers WHERE owner = $1 AND id <= (SELECT id FROM answers WHERE owner = $1 ORDER BY id DESC OFFSET $2 LIMIT 1)`, owner, keptAnswers)
}

func saveAnswer(ctx context.Context, tx pgx.Tx, owner string, a personsAnswer) error {
	var batch pgx.Batch
	queueAnswer(&batch, owner, a)
	return tx.SendBatch(ctx, &batch).Close()
}

// answers returns the last ones, the newest one first. Of the folders, it has only those on this machine.
func (s *store) answers(ctx context.Context, owner, machine string) ([]personsAnswer, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT coalesce(machine::text, ''), coalesce(branch, ''), coalesce(commit, ''), coalesce(folder, ''), coalesce(project, ''), coalesce(place::text, ''), yes, answered
		FROM answers WHERE owner = $1 AND (folder IS NULL OR machine = $2) ORDER BY id DESC`, owner, machine)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[personsAnswer])
}

// branchChanges is what the yes to a branch would change on main.
type branchChanges struct {
	Branch  string `json:"branch"`
	Commit  string `json:"commit"`
	Main    string `json:"main"`   // the commit that main has now, or empty
	Author  string `json:"author"` // of the commit, as whoever made it wrote it, like the text
	Text    string `json:"text"`
	Machine string `json:"machineName"` // that pushed the branch, or the host of the remote
	// Files are all that differ, also those outside of plugins/ and those that no build reads.
	Files    []fileChange    `json:"files"`
	Plugins  []branchPlugin  `json:"plugins"`
	Projects []branchProject `json:"projects"`
	Problem  string          `json:"problem"` // why the person cannot say yes, or empty
}

type branchPlugin struct {
	ID       string          `json:"id"`
	Change   string          `json:"change"` // as in fileChange
	Parts    []string        `json:"parts"`  // that it has after the change
	Packages []packageChange `json:"packages"`
}

type branchProject struct {
	Name   string   `json:"name"`
	Change string   `json:"change"`
	Repos  []string `json:"repos"` // after the change, or nil if they stay or the project goes

	Scripts []scriptChange `json:"scripts"` // those that differ
}

type scriptChange struct {
	Name   string `json:"name"`
	Change string `json:"change"`
}

// showBranch compares main with the branch that the query names.
func (s *server) showBranch(w http.ResponseWriter, r *http.Request, app App) {
	changes, err := s.changesOfBranch(r.Context(), app.owner, r.URL.Query().Get("branch"))
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, changes)
}

func (s *server) changesOfBranch(ctx context.Context, owner, branch string) (*branchChanges, error) {
	saved, objects, err := s.openRepo(ctx, owner)
	if err != nil {
		return nil, err
	}
	commit, ok := saved.branches[branch]
	if !ok {
		return nil, refusedNoBranch
	}
	about := objects.Describe(commit)
	c := &branchChanges{Branch: branch, Commit: commit.String(), Main: commitText(saved.main), Author: about.Author, Text: about.Text,
		Files: []fileChange{}, Plugins: []branchPlugin{}, Projects: []branchProject{}}
	if _, c.Machine, err = s.store.pushedBy(ctx, owner, branch); err != nil {
		return nil, err
	}
	differs, err := objects.Changes(saved.main, commit)
	var wrong *repo.Error
	if errors.As(err, &wrong) {
		c.Problem = wire.ErrorText(wrong)
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	room := newDiffRoom()
	for _, d := range differs {
		c.Files = append(c.Files, viewChange(d, room))
	}
	// A machine cannot push a branch with such a problem, but somebody can push one to the remote.
	var projects map[string]mainProject
	if c.Plugins, err = pluginsOfBranch(objects, saved.main, commit); err == nil {
		c.Projects, projects, err = projectsOfBranch(objects, saved.main, commit)
		for i, p := range c.Projects {
			c.Projects[i].Scripts = changedScripts(c.Files, p.Name)
		}
	}
	if err != nil {
		c.Plugins, c.Projects = []branchPlugin{}, []branchProject{}
		c.Problem, err = problemOf(err)
		return c, err
	}
	state, err := branchState(objects, saved.main, commit)
	switch state {
	case branchBehind:
		c.Problem = behind(branch).Text
	case branchOnMain:
		c.Problem = refusedOnMain.Text
	case branchAhead:
		err = projectsStay(ctx, s.store.db, owner, projects)
		if no, ok := errors.AsType[*refusal](err); ok {
			c.Problem, err = no.Text, nil
		}
	}
	return c, err
}

// changedScripts returns the scripts of a project among the files that differ.
func changedScripts(files []fileChange, project string) []scriptChange {
	found := []scriptChange{}
	for _, script := range []string{wire.StepSetup, wire.StepUpdate, wire.StepTeardown} {
		for _, f := range files {
			if f.Path == "projects/"+project+"/"+script {
				found = append(found, scriptChange{script, f.Change})
			}
		}
	}
	return found
}

// viewChange also shows a change of what kind of file it is. Such a change can be all that there is.
func viewChange(d repo.Change, room *diffRoom) fileChange {
	var old, now []byte
	var was, is string
	if d.Before != nil {
		old, was = d.Before.Content, d.Before.Kind
	}
	if d.After != nil {
		now, is = d.After.Content, d.After.Kind
	}
	f := compareFile(d.Path, old, now, was != "", is != "", room)
	switch {
	case was != "" && is != "" && was != is:
		f.Kind = was + " → " + is
	case cmp.Or(is, was) != "file":
		f.Kind = cmp.Or(is, was)
	}
	return f
}

// changedFolders says for each folder whether it was added, removed or changed, in the order of the names.
func changedFolders(before, after map[string]repo.Hash, each func(name, change string) error) error {
	both := maps.Clone(before)
	maps.Copy(both, after)
	for _, name := range slices.Sorted(maps.Keys(both)) {
		change := "changed"
		if before[name] == after[name] {
			continue
		} else if before[name].IsZero() {
			change = "added"
		} else if after[name].IsZero() {
			change = "removed"
		}
		if err := each(name, change); err != nil {
			return err
		}
	}
	return nil
}

func pluginsOfBranch(objects *repo.Repo, main, commit repo.Hash) ([]branchPlugin, error) {
	before, err := objects.Plugins(main)
	if err != nil {
		return nil, err
	}
	after, err := objects.Plugins(commit)
	if err != nil {
		return nil, err
	}
	found := []branchPlugin{}
	return found, changedFolders(before, after, func(id, change string) error {
		var files [2]map[string][]byte
		for i, tree := range []repo.Hash{before[id], after[id]} {
			if tree.IsZero() {
				continue
			}
			var err error
			if files[i], err = objects.Files(tree); err != nil {
				return err
			}
		}
		p := branchPlugin{ID: id, Change: change, Parts: []string{}, Packages: comparePackages(files[0], files[1])}
		if files[1] != nil {
			source, err := bundle.New(files[1])
			if err != nil {
				return missing{id: id}.refused(&bundle.SourceError{Err: err})
			}
			p.Parts = partsIn(source)
		}
		found = append(found, p)
		return nil
	})
}

// projectsOfBranch also returns all projects of the commit.
func projectsOfBranch(objects *repo.Repo, main, commit repo.Hash) ([]branchProject, map[string]mainProject, error) {
	var trees [2]map[string]repo.Hash
	var files [2]map[string]mainProject
	for i, c := range []repo.Hash{main, commit} {
		var err error
		if trees[i], err = objects.ProjectTrees(c); err != nil {
			return nil, nil, err
		}
		if files[i], _, err = projectsOf(objects, c); err != nil {
			return nil, nil, err
		}
	}
	found := []branchProject{}
	err := changedFolders(trees[0], trees[1], func(name, change string) error {
		p := branchProject{Name: name, Change: change}
		if now := files[1][name].Repos; !reflect.DeepEqual(now, files[0][name].Repos) {
			p.Repos = now
		}
		found = append(found, p)
		return nil
	})
	return found, files[1], err
}

// How a branch is to main. The person's yes goes by the same.
const (
	branchAhead  = "ahead"   // the person can say yes
	branchBehind = "behind"  // it lacks commits of main
	branchOnMain = "on_main" // main has all of it
)

func branchState(objects *repo.Repo, main, commit repo.Hash) (string, error) {
	if main.IsZero() {
		return branchAhead, nil
	}
	if done, err := objects.Contains(main, commit); err != nil || done {
		return branchOnMain, err
	}
	if forward, err := objects.Contains(commit, main); err != nil || !forward {
		return branchBehind, err
	}
	return branchAhead, nil
}

// pushedBy returns the machine that pushed a branch last, which can be removed by now. For the branch of the remote, the ID is empty.
func (s *store) pushedBy(ctx context.Context, owner, branch string) (id, name string, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT coalesce(machines.id::text, ''), coalesce(machines.name, `+remoteHost+`, '')
		FROM branches AS waiting LEFT JOIN machines ON machines.id = machine
		WHERE waiting.owner = $1 AND waiting.name = $2`, owner, branch).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoBranch
	}
	return id, name, err
}

// refuseBranch is the person's no to the commit that they have seen. The branch stays, so that an agent can go on with it.
func (s *server) refuseBranch(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Branch, Commit string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil || !plumbing.IsHash(q.Commit) {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	err := s.store.refuseBranch(ctx, app.owner, q.Branch, q.Commit)
	if err == nil {
		s.changes.tell(app.owner)
		slog.Info("branch refused", "commit", q.Commit, "by", app.ID)
	}
	answerDone(w, err)
}

func (s *store) refuseBranch(ctx context.Context, owner, branch, commit string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		a := personsAnswer{Branch: branch, Commit: commit}
		var now string
		var refused bool
		err := tx.QueryRow(ctx, `SELECT coalesce(machine::text, ''), commit, refused FROM branches WHERE owner = $1 AND name = $2 FOR UPDATE`, owner, branch).Scan(&a.Machine, &now, &refused)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return refusedNoBranch
		case err != nil:
			return err
		case now != commit:
			return refusedCommit
		case refused: // in another app
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE branches SET refused = true WHERE owner = $1 AND name = $2`, owner, branch); err != nil {
			return err
		}
		return saveAnswer(ctx, tx, owner, a)
	})
}

// askForLink keeps the request of an agent to link a folder, whose full path the machine's runner has found.
func (s *server) askForLink(w http.ResponseWriter, r *http.Request, m Machine) {
	var q struct {
		By     askedBy
		Folder string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&q) != nil || !validSession.MatchString(q.By.Session) {
		fail(w, refusedRequest)
		return
	}
	if !wire.ValidFolder(q.Folder) {
		fail(w, refusedFolder)
		return
	}
	if !wire.ValidRepoFolder(path.Base(q.Folder)) {
		fail(w, refusedPluginID)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	by := q.By.on(m)
	linked, err := s.store.askForLink(ctx, m, q.Folder, by)
	if err != nil {
		fail(w, err)
		return
	}
	if !linked {
		s.changes.tell(m.owner)
		slog.Info("an agent asks for a folder to be linked", "folder", q.Folder, "by", by.inLog())
	}
	answer(w, http.StatusOK, map[string]any{"linked": linked})
}

// maxRequests is how many folders of one machine can wait for the person at the same time, and how many requests of its agents to put a project on a machine.
const maxRequests = 20

// askForLink says whether the folder is linked already. Then there is nothing to ask for, and neither is there while the same request waits.
func (s *store) askForLink(ctx context.Context, m Machine, folder string, by *Agent) (linked bool, err error) {
	err = s.onMachine(ctx, m.owner, m.ID, func(tx pgx.Tx) error {
		var other bool
		var waiting int
		err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT FROM linked_folders WHERE machine = $1 AND folder = $2),
			EXISTS (SELECT FROM linked_folders WHERE owner = $3 AND plugin = $4),
			(SELECT count(*) FROM link_requests WHERE machine = $1 AND folder <> $2)`, m.ID, folder, m.owner, path.Base(folder)).Scan(&linked, &other, &waiting)
		if err != nil || linked {
			return err
		}
		if other {
			return refusedLinked
		}
		if waiting >= maxRequests {
			return refusedManyRequests
		}
		_, err = tx.Exec(ctx, `INSERT INTO link_requests (machine, folder, owner, session, title) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
			m.ID, folder, m.owner, by.Session, by.Title)
		return err
	})
	return linked, err
}

// answerLink is the person's answer to such a request. It names the folder that they have seen.
// The machine can be away, since its runner has found this path before.
func (s *server) answerLink(w http.ResponseWriter, r *http.Request, app App) {
	var q struct {
		place
		Yes bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	m, err := s.store.machine(ctx, app.owner, q.Machine)
	if err == nil {
		err = s.store.answerLink(ctx, app.owner, m.ID, q.Folder, q.Yes)
	}
	if err == nil {
		s.changes.tell(app.owner, m.ID)
		slog.Info("request for a link answered", "machine", m.ID, "folder", q.Folder, "yes", q.Yes, "by", app.ID)
	}
	answerDone(w, err)
}

func (s *store) answerLink(ctx context.Context, owner, machine, folder string, yes bool) error {
	return s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		if asked, err := endLinkRequest(ctx, tx, owner, machine, folder, yes); err != nil {
			return err
		} else if !asked {
			return refusedNoRequest
		}
		if !yes {
			return nil
		}
		return linkFolder(ctx, tx, owner, path.Base(folder), machine, folder)
	})
}

// endLinkRequest says whether there was a request for this folder, and keeps the answer to it.
// The person also answers it if they link the folder by themselves.
func endLinkRequest(ctx context.Context, tx pgx.Tx, owner, machine, folder string, yes bool) (asked bool, err error) {
	done, err := tx.Exec(ctx, `DELETE FROM link_requests WHERE machine = $1 AND folder = $2`, machine, folder)
	if err != nil || done.RowsAffected() == 0 {
		return false, err
	}
	return true, saveAnswer(ctx, tx, owner, personsAnswer{Machine: machine, Folder: folder, Yes: yes})
}

// pluginForAgent is what an agent learns of a plugin. The folder and the error are only of one that is linked on its machine.
type pluginForAgent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Main   bool   `json:"main"`   // the branch main has it
	Linked bool   `json:"linked"` // a folder runs in place of what main has
	Folder string `json:"folder,omitempty"`
	Error  string `json:"error,omitempty"`
	Off    bool   `json:"off,omitempty"`
}

type requestForAgent struct {
	Branch string    `json:"branch,omitempty"`
	Commit string    `json:"commit,omitempty"`
	Folder string    `json:"folder,omitempty"`
	Asked  time.Time `json:"asked"`
	State  string    `json:"state,omitempty"` // of a branch, as branchState says
}

// pluginsForAgents has the plugins, the requests that wait, and the person's last answers.
// Of a link on another machine, or a request for one, it has neither the folder nor the error.
func (s *server) pluginsForAgents(w http.ResponseWriter, r *http.Request, m Machine) {
	plugins, requests, err := s.forAgents(r.Context(), m)
	var answers []personsAnswer
	if err == nil {
		answers, err = s.answersFor(r.Context(), m, func(a personsAnswer) bool { return a.Project == "" })
	}
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"plugins": plugins, "requests": requests, "answers": answers})
}

// answersFor returns the last answers that an agent can read and that are for one of its tools, the newest one first.
func (s *server) answersFor(ctx context.Context, m Machine, which func(personsAnswer) bool) ([]personsAnswer, error) {
	all, err := s.store.answers(ctx, m.owner, m.ID)
	return slices.DeleteFunc(all, func(a personsAnswer) bool { return !which(a) }), err
}

// branchesForAgents returns the branches that wait for the person.
func (s *server) branchesForAgents(ctx context.Context, m Machine) ([]requestForAgent, error) {
	waiting, err := s.store.requests(ctx, m.owner)
	waiting = slices.DeleteFunc(waiting, func(q pluginRequest) bool { return q.Branch == "" })
	if err != nil || len(waiting) == 0 {
		return nil, err
	}
	// As for git, since a large repo needs much memory.
	s.repos.sending.Lock()
	defer s.repos.sending.Unlock()
	saved, objects, err := s.openRepo(ctx, m.owner)
	if err != nil {
		return nil, err
	}
	return requestsFor(m, waiting, saved, objects)
}

func (s *server) forAgents(ctx context.Context, m Machine) (plugins []pluginForAgent, requests []requestForAgent, err error) {
	waiting, err := s.store.requests(ctx, m.owner)
	if err != nil {
		return nil, nil, err
	}
	all, err := s.store.plugins(ctx, m.owner)
	if err != nil {
		return nil, nil, err
	}
	// As for git, since a large repo needs much memory.
	s.repos.sending.Lock()
	defer s.repos.sending.Unlock()
	saved, objects, err := s.openRepo(ctx, m.owner)
	if err != nil {
		return nil, nil, err
	}
	onMain, err := objects.Plugins(saved.main)
	if err != nil {
		return nil, nil, err
	}
	plugins = []pluginForAgent{}
	for _, p := range all {
		_, main := onMain[p.ID]
		view := pluginForAgent{ID: p.ID, Name: p.Name, Main: main, Linked: p.Folder != nil, Off: p.Off}
		if p.Machine != nil && *p.Machine == m.ID {
			view.Folder = *p.Folder
			if p.Error != nil {
				view.Error = *p.Error
			}
		}
		plugins = append(plugins, view)
	}
	requests, err = requestsFor(m, waiting, saved, objects)
	return plugins, requests, err
}

func requestsFor(m Machine, waiting []pluginRequest, saved *savedRepo, objects *repo.Repo) (requests []requestForAgent, err error) {
	requests = []requestForAgent{}
	for _, q := range waiting {
		view := requestForAgent{q.Branch, q.Commit, q.Folder, q.Asked, ""}
		if q.Folder != "" {
			if q.Machine != m.ID {
				continue
			}
		} else if commit := plumbing.NewHash(q.Commit); saved.branches[q.Branch] != commit {
			continue // it has changed since the list was read
		} else if view.State, err = branchState(objects, saved.main, commit); err != nil {
			return nil, err
		}
		requests = append(requests, view)
	}
	return requests, nil
}

// askedOfPerson is what git prints after a push.
func askedOfPerson(branches []string) string {
	what := "the branch “" + strings.Join(branches, "”, “") + "”"
	if len(branches) > 1 {
		what = "the branches “" + strings.Join(branches, "”, “") + "”"
	}
	return "Nothing of this runs yet. The person has to agree: their app now shows them " + what + ".\n" +
		"The tools list_plugins and list_projects say later what they have answered."
}
