package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// The server holds one Git repo for each person. Its branch main is what runs, and only the person moves it.
// The runners' machines clone the repo and push other branches (git.go).

const mainBranch = "main"

// repoLocks lets one request at a time change a repo. It makes the builds for that before, which can take minutes.
type repoLocks struct {
	ownerLocks
	sending sync.Mutex // held while the server packs commits for git, since a large repo needs much memory
}

// ownerLocks are one lock for each person.
type ownerLocks struct {
	owners sync.Map // a channel with room for one value, by the owner's ID
}

func (l *ownerLocks) lock(ctx context.Context, owner string) (unlock func(), err error) {
	held, _ := l.owners.LoadOrStore(owner, make(chan struct{}, 1))
	select {
	case held.(chan struct{}) <- struct{}{}:
		return func() { <-held.(chan struct{}) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// savedRepo is a repo as the database has it.
type savedRepo struct {
	number   int64 // 0 if there is none yet
	main     repo.Hash
	branches map[string]repo.Hash // without main
	pack     []byte
}

// tips returns the commits of all branches.
func (r *savedRepo) tips() []repo.Hash {
	all := slices.Collect(maps.Values(r.branches))
	if !r.main.IsZero() {
		all = append(all, r.main)
	}
	return all
}

// repo reads the repo of a person, with its pack only if the caller needs the commits.
func (s *store) repo(ctx context.Context, owner string, withPack bool) (*savedRepo, error) {
	r := &savedRepo{branches: map[string]repo.Hash{}}
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var main string
		err := tx.QueryRow(ctx, `SELECT number, coalesce(main, ''), CASE WHEN $2 THEN pack END FROM repos WHERE owner = $1`, owner, withPack).
			Scan(&r.number, &main, &r.pack)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		r.main = plumbing.NewHash(main)
		var name, commit string
		rows, _ := tx.Query(ctx, `SELECT name, commit FROM branches WHERE owner = $1`, owner)
		_, err = pgx.ForEachRow(rows, []any{&name, &commit}, func() error {
			r.branches[name] = plumbing.NewHash(commit)
			return nil
		})
		return err
	})
	return r, err
}

// repoChange is what changes in a repo, and in the plugins and projects with it.
type repoChange struct {
	pack    []byte               // nil if it stays
	main    repo.Hash            // zero if it stays
	pushed  map[string]repo.Hash // the new commits of these branches
	machine string               // that pushed them, or empty for the branch of the remote
	deleted []string             // branches
	built   map[string]*builtPlugin
	removed []string // plugins
	// projects are all that the new main has, or nil if they stay.
	projects map[string]mainProject
	folders  repo.Folders       // of the new main, if there are projects
	answer   *personsAnswer     // to a branch, or nil
	also     func(pgx.Tx) error // in the same transaction, or nil
}

type builtPlugin struct {
	manifest bundle.Manifest
	build    *bundle.Build
}

// changeRepo makes the change, unless the repo is no longer the one that the caller has read.
func (s *store) changeRepo(ctx context.Context, owner string, read *savedRepo, c repoChange) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		main := ""
		if !c.main.IsZero() {
			main = c.main.String()
		}
		sql := `UPDATE repos SET main = coalesce(nullif($3, ''), main), pack = coalesce($4, pack), number = number + 1 WHERE owner = $1 AND number = $2`
		if read.number == 0 {
			sql = `INSERT INTO repos (owner, number, main, pack) VALUES ($1, $2::bigint + 1, nullif($3, ''), $4) ON CONFLICT DO NOTHING`
		}
		done, err := tx.Exec(ctx, sql, owner, read.number, main, c.pack)
		if err != nil {
			return err
		}
		if done.RowsAffected() == 0 {
			return refusedMoved
		}
		var batch pgx.Batch
		for name, commit := range c.pushed {
			batch.Queue(`INSERT INTO branches (owner, name, commit, machine) VALUES ($1, $2, $3, nullif($4, '')::uuid)
				ON CONFLICT (owner, name) DO UPDATE SET commit = excluded.commit, machine = excluded.machine, pushed = now(), refused = false`,
				owner, name, commit.String(), c.machine)
		}
		batch.Queue(`DELETE FROM branches WHERE owner = $1 AND name = ANY($2)`, owner, c.deleted)
		for id, p := range c.built {
			// The yes to the commit counts for all its parts. A plugin that was linked before keeps its place in the list.
			batch.Queue(`INSERT INTO plugins (owner, id, name, api, hash, code, server_hash, server_code, server_yes,
					machine_hash, machine_code, machine_yes, agent_hash, agent_code, agent_yes, tools, changed, created)
				VALUES ($1, $2, $3, $4, nullif($5, ''), $6, nullif($7, ''), $8, CASE WHEN $7 <> '' THEN 'build' END,
					nullif($9, ''), $10, CASE WHEN $9 <> '' THEN 'build' END,
					nullif($11, ''), $12, CASE WHEN $11 <> '' THEN 'build' END, $13, now(),
					coalesce((SELECT created FROM linked_folders WHERE owner = $1 AND plugin = $2), now()))
				ON CONFLICT (owner, id) DO UPDATE SET name = excluded.name, api = excluded.api, hash = excluded.hash, code = excluded.code,
					server_hash = excluded.server_hash, server_code = excluded.server_code, server_yes = excluded.server_yes,
					machine_hash = excluded.machine_hash, machine_code = excluded.machine_code, machine_yes = excluded.machine_yes,
					agent_hash = excluded.agent_hash, agent_code = excluded.agent_code, agent_yes = excluded.agent_yes, tools = excluded.tools,
					changed = CASE WHEN (plugins.hash, plugins.server_hash, plugins.machine_hash, plugins.agent_hash)
						IS DISTINCT FROM (excluded.hash, excluded.server_hash, excluded.machine_hash, excluded.agent_hash)
						THEN now() ELSE plugins.changed END`,
				owner, id, p.manifest.Name, p.manifest.API, p.build.Hash, p.build.App, p.build.ServerHash, p.build.Server, p.build.MachineHash, p.build.Machine,
				p.build.AgentHash, p.build.Agent, p.manifest.Tools)
		}
		if c.projects != nil {
			if err := projectsStay(ctx, tx, owner, c.projects); err != nil {
				return err
			}
			queueProjects(&batch, owner, c.projects)
			batch.Queue(`UPDATE repos SET personal = $2, shared = $3 WHERE owner = $1`, owner, c.folders.Personal, c.folders.Shared)
		}
		if c.answer != nil {
			queueAnswer(&batch, owner, *c.answer)
		}
		if main != "" {
			batch.Queue(`UPDATE remotes SET due = now() WHERE owner = $1`, owner)
		}
		// Last, since the end of a plugin locks the person's row (schema/16.sql). Every change takes that lock after all others, as removeMachine does.
		batch.Queue(`DELETE FROM plugins WHERE owner = $1 AND id = ANY($2)`, owner, c.removed)
		err = tx.SendBatch(ctx, &batch).Close()
		if problem, ok := errors.AsType[*pgconn.PgError](err); ok && problem.Code == foreignKeyViolation && problem.TableName == "project_machines" {
			return refusedMoved // the project came to a machine just now
		}
		if err != nil || c.also == nil {
			return err
		}
		return c.also(tx)
	})
}

// buildsTimeout ends the builds of one push or one yes, most of whose time goes to fetching packages.
const buildsTimeout = 3 * time.Minute

// missing is a plugin that has to be built before the repo can change.
type missing struct {
	id, ref string // the plugin, and the reference that was pushed with it
	tree    repo.Hash
	source  *bundle.Source
}

// builds are plugins that were built for one request, by the trees of their folders.
type builds map[repo.Hash]*builtPlugin

// withBuilds calls change while nobody else changes the repo. If change returns plugins that it needs, it has changed nothing.
// Then withBuilds builds them while others can use the repo, and calls change again.
func (s *server) withBuilds(ctx context.Context, owner string, change func(builds) ([]missing, error)) error {
	ctx, cancel := context.WithTimeout(ctx, buildsTimeout)
	defer cancel()
	done := builds{}
	for {
		unlock, err := s.repos.lock(ctx, owner)
		if err != nil {
			return err
		}
		needed, err := change(done)
		unlock()
		if err != nil || len(needed) == 0 {
			return err
		}
		for _, m := range needed {
			if done[m.tree] != nil {
				continue // two branches have the same
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			build, err := m.source.BuildWithPackages(ctx, s.NPMRegistry)
			if err != nil {
				return m.refused(err)
			}
			done[m.tree] = &builtPlugin{m.source.Manifest(), build}
		}
	}
}

// refused says which plugin has the error.
func (m missing) refused(err error) error {
	var wrong *repo.Error
	var bad *bundle.SourceError
	var registry *bundle.RegistryError
	switch {
	case errors.As(err, &wrong) || errors.As(err, &bad):
		err = refusedSource(fmt.Errorf("The plugin “%s” cannot be built:\n%w", m.id, err))
	case errors.As(err, &registry):
		slog.Error("could not fetch a package", "plugin", m.id, "error", err)
		err = &refusal{http.StatusBadGateway, "no_registry", fmt.Sprintf("The plugin “%s” is not built:\n%s", m.id, wire.ErrorText(err))}
	}
	if m.ref != "" {
		err = &refusedRef{m.ref, err}
	}
	return err
}

// compare returns the builds of the plugins that differ between main and a commit, and lists the plugins that only main has.
// If there are builds that it lacks, it returns only those.
func (done builds) compare(r *repo.Repo, main, commit repo.Hash, ref string) (built map[string]*builtPlugin, removed []string, needed []missing, err error) {
	before, err := r.Plugins(main)
	if err != nil {
		return nil, nil, nil, err
	}
	after, err := r.Plugins(commit)
	if err != nil {
		return nil, nil, nil, err
	}
	built = map[string]*builtPlugin{}
	for _, id := range slices.Sorted(maps.Keys(after)) {
		tree := after[id]
		if tree == before[id] {
			continue
		}
		if built[id] = done[tree]; built[id] != nil {
			continue
		}
		m := missing{id: id, ref: ref, tree: tree}
		files, err := r.Files(tree)
		if err != nil {
			return nil, nil, nil, m.refused(err)
		}
		if m.source, err = bundle.New(files); err != nil {
			return nil, nil, nil, m.refused(&bundle.SourceError{Err: err})
		}
		needed = append(needed, m)
	}
	for id := range before {
		if _, stays := after[id]; !stays {
			removed = append(removed, id)
		}
	}
	return built, removed, needed, nil
}

// moveMain is the person's yes to a branch: main moves to its commit, the plugins there run in all apps, and the projects there are the person's.
func (s *server) moveMain(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Branch, Commit, Main string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil || !plumbing.IsHash(q.Commit) {
		fail(w, refusedRequest)
		return
	}
	// It goes on if the app goes away, as every change does.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), buildsTimeout+time.Minute)
	defer cancel()
	if err := s.acceptBranch(ctx, app.owner, q.Branch, plumbing.NewHash(q.Commit), q.Main); err != nil {
		fail(w, err)
		return
	}
	slog.Info("main moved", "commit", q.Commit, "by", app.ID)
	answer(w, http.StatusOK, map[string]any{"main": q.Commit})
}

// acceptBranch refuses if main has another commit than the one in the person's yes, since they have seen the difference to that one.
func (s *server) acceptBranch(ctx context.Context, owner, branch string, commit repo.Hash, main string) error {
	err := s.withBuilds(ctx, owner, func(done builds) ([]missing, error) {
		saved, err := s.store.repo(ctx, owner, true)
		if err != nil {
			return nil, err
		}
		if at, ok := saved.branches[branch]; !ok {
			return nil, refusedNoBranch
		} else if at != commit {
			return nil, refusedCommit
		}
		if commitText(saved.main) != main {
			return nil, refusedOtherMain
		}
		objects, err := repo.Open(saved.pack)
		if err != nil {
			return nil, err
		}
		switch state, err := branchState(objects, saved.main, commit); {
		case err != nil:
			return nil, err
		case state == branchBehind:
			return nil, behind(branch)
		case state == branchOnMain:
			return nil, refusedOnMain
		}
		projects, folders, err := projectsOf(objects, commit)
		if err != nil {
			return nil, err
		}
		built, removed, needed, err := done.compare(objects, saved.main, commit, "")
		if err != nil || needed != nil {
			return needed, err
		}
		machine, _, err := s.store.pushedBy(ctx, owner, branch)
		if err != nil {
			return nil, err
		}
		// The branch has got what it asked for.
		return nil, s.store.changeRepo(ctx, owner, saved, repoChange{main: commit, deleted: []string{branch}, built: built, removed: removed, projects: projects, folders: folders,
			answer: &personsAnswer{Machine: machine, Branch: branch, Commit: commit.String(), Yes: true}})
	})
	if err == nil {
		s.changes.tell(owner, pluginHost{owner}.key(), projectsKey(owner))
	}
	return err
}

// removePlugin ends the plugin's link and removes what runs without one. If main has the plugin, a commit on main removes its folder.
func (s *server) removePlugin(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	machine, err := s.removePluginByID(ctx, app.owner, id)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner, machine, pluginHost{app.owner}.key(), projectsKey(app.owner))
	slog.Info("plugin removed", "plugin", id, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) removePluginByID(ctx context.Context, owner, id string) (machine string, err error) {
	unlock, err := s.repos.lock(ctx, owner)
	if err != nil {
		return "", err
	}
	defer unlock()
	saved, err := s.store.repo(ctx, owner, true)
	if err != nil {
		return "", err
	}
	objects, err := repo.Open(saved.pack)
	if err != nil {
		return "", err
	}
	onMain, err := objects.Plugins(saved.main)
	if err != nil {
		return "", err
	}
	if _, ok := onMain[id]; ok {
		commit, err := objects.SetPlugin(saved.main, id, repo.Hash{}, "Remove the plugin "+id)
		if err != nil {
			return "", err
		}
		next := savedRepo{main: commit, branches: saved.branches}
		pack, err := objects.Pack(next.tips())
		if err != nil {
			return "", err
		}
		err = s.store.changeRepo(ctx, owner, saved, repoChange{pack: pack, main: commit, also: func(tx pgx.Tx) error {
			machine, err = removePlugin(ctx, tx, owner, id)
			return err
		}})
		return machine, err
	}
	return removePlugin(ctx, s.store.db, owner, id)
}

// removePlugin removes the build that stays, the link and the note that the plugin is off, and returns the link's machine, or an empty text.
func removePlugin(ctx context.Context, db querier, owner, id string) (machine string, err error) {
	return ofPlugin(ctx, db, `
		WITH stays AS (DELETE FROM plugins WHERE owner = $1 AND id = $2 RETURNING id),
			link AS (DELETE FROM linked_folders WHERE owner = $1 AND plugin = $2 RETURNING machine),
			gone AS (DELETE FROM plugins_off WHERE owner = $1 AND plugin = $2 AND (EXISTS (SELECT FROM stays) OR EXISTS (SELECT FROM link)))
		SELECT coalesce((SELECT machine::text FROM link), '') WHERE EXISTS (SELECT FROM stays) OR EXISTS (SELECT FROM link)`, owner, id)
}

// pushedBranch is a branch that somebody asks to create, move or delete.
type pushedBranch struct {
	ref      string
	old, new repo.Hash // zero if there is none
}

// takePush changes all of these branches or none. An error can be a *refusedRef, if it is about one of them.
func (s *server) takePush(ctx context.Context, m Machine, pushed []pushedBranch, pack []byte) error {
	return s.withBuilds(ctx, m.owner, func(done builds) ([]missing, error) {
		saved, err := s.store.repo(ctx, m.owner, true)
		if err != nil {
			return nil, err
		}
		next := savedRepo{main: saved.main, branches: maps.Clone(saved.branches)}
		change := repoChange{pushed: map[string]repo.Hash{}, machine: m.ID}
		for _, p := range pushed {
			name, err := branchOf(p.ref)
			if err != nil {
				return nil, &refusedRef{p.ref, err}
			}
			if saved.branches[name] != p.old {
				return nil, &refusedRef{p.ref, refusedBranch("the branch has moved meanwhile, so fetch it first")}
			}
			delete(next.branches, name)
			if p.new.IsZero() {
				change.deleted = append(change.deleted, name)
			} else {
				change.pushed[name], next.branches[name] = p.new, p.new
			}
		}
		for name := range change.pushed {
			if other, taken := besideBranch(next.branches, name); taken {
				return nil, &refusedRef{"refs/heads/" + name, refusedBranch("there is a branch " + other + ", beside which Git allows no such name")}
			}
		}
		objects, err := repo.Open(saved.pack)
		if err != nil {
			return nil, err
		}
		if len(pack) > 0 {
			if err := objects.Add(pack); err != nil {
				return nil, err
			}
		}
		if change.pack, err = objects.Pack(next.tips()); err != nil { // also if a commit is missing
			return nil, err
		}
		var needed []missing
		for name, commit := range change.pushed {
			if _, _, err := projectsOf(objects, commit); err != nil {
				return nil, &refusedRef{"refs/heads/" + name, err}
			}
			_, _, more, err := done.compare(objects, saved.main, commit, "refs/heads/"+name)
			if err != nil {
				return nil, err
			}
			needed = append(needed, more...)
		}
		if needed != nil {
			return needed, nil
		}
		return nil, s.store.changeRepo(ctx, m.owner, saved, change)
	})
}

// refusedRef is an error that is about one of the references that were pushed.
type refusedRef struct {
	ref string
	error
}

func (r *refusedRef) Unwrap() error { return r.error }
