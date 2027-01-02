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
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// The server holds one Git repo for each person. Its branch main is what runs, and only the person moves it.
// The runners' machines clone the repo and push other branches (git.go).

const mainBranch = "main"

// repoLocks lets one request at a time change a repo, and make the builds for that.
// Nobody holds a connection to the database meanwhile, since fetching packages can take minutes.
type repoLocks struct {
	owners  sync.Map   // a channel with room for one value, by the owner's ID
	sending sync.Mutex // held while the server packs commits for git, since a large repo needs much memory
}

func (l *repoLocks) lock(ctx context.Context, owner string) (unlock func(), err error) {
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

// repoChange is what changes in a repo, and in the plugins with it.
type repoChange struct {
	pack    []byte               // nil if it stays
	main    repo.Hash            // zero if it stays
	pushed  map[string]repo.Hash // the new commits of these branches
	machine string               // that pushed them
	deleted []string             // branches
	built   map[string]*builtPlugin
	removed []string // plugins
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
			batch.Queue(`INSERT INTO branches (owner, name, commit, machine) VALUES ($1, $2, $3, $4)
				ON CONFLICT (owner, name) DO UPDATE SET commit = excluded.commit, machine = excluded.machine, pushed = now()`,
				owner, name, commit.String(), c.machine)
		}
		batch.Queue(`DELETE FROM branches WHERE owner = $1 AND name = ANY($2)`, owner, c.deleted)
		for id, p := range c.built {
			// A plugin that was linked before keeps its place in the list.
			batch.Queue(`INSERT INTO plugins (owner, id, name, api, hash, code, changed, created)
				VALUES ($1, $2, $3, $4, $5, $6, now(), coalesce((SELECT created FROM linked_folders WHERE owner = $1 AND plugin = $2), now()))
				ON CONFLICT (owner, id) DO UPDATE SET name = excluded.name, api = excluded.api, hash = excluded.hash, code = excluded.code,
					changed = CASE WHEN plugins.hash <> excluded.hash THEN now() ELSE plugins.changed END`,
				owner, id, p.manifest.Name, p.manifest.API, p.build.Hash, p.build.App)
		}
		batch.Queue(`DELETE FROM plugins WHERE owner = $1 AND id = ANY($2)`, owner, c.removed)
		return tx.SendBatch(ctx, &batch).Close()
	})
}

// buildsTimeout ends the builds of one push or one yes, most of whose time goes to fetching packages.
const buildsTimeout = 3 * time.Minute

// buildChanges builds the plugins of a commit that differ from those of main, and lists those that only main has.
func (s *server) buildChanges(ctx context.Context, r *repo.Repo, main, commit repo.Hash) (built map[string]*builtPlugin, removed []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, buildsTimeout)
	defer cancel()
	before, err := r.Plugins(main)
	if err != nil {
		return nil, nil, err
	}
	after, err := r.Plugins(commit)
	if err != nil {
		return nil, nil, err
	}
	built = map[string]*builtPlugin{}
	for _, id := range slices.Sorted(maps.Keys(after)) {
		if after[id] == before[id] {
			continue
		}
		if built[id], err = s.buildTree(ctx, r, after[id]); err != nil {
			var wrong *repo.Error
			var bad *bundle.SourceError
			if errors.As(err, &wrong) || errors.As(err, &bad) {
				err = refusedSource(fmt.Errorf("The plugin “%s” cannot be built:\n%w", id, err))
			}
			return nil, nil, err
		}
	}
	for id := range before {
		if _, stays := after[id]; !stays {
			removed = append(removed, id)
		}
	}
	return built, removed, nil
}

func (s *server) buildTree(ctx context.Context, r *repo.Repo, tree repo.Hash) (*builtPlugin, error) {
	files, err := r.Files(tree)
	if err != nil {
		return nil, err
	}
	source, err := bundle.New(files)
	if err != nil {
		return nil, &bundle.SourceError{Err: err}
	}
	build, err := source.BuildWithPackages(ctx, s.NPMRegistry)
	return &builtPlugin{source.Manifest(), build}, err
}

// moveMain is the person's yes to a branch: main moves to its commit, and the plugins there run in all apps.
func (s *server) moveMain(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Branch, Commit string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil || !plumbing.IsHash(q.Commit) {
		fail(w, refusedRequest)
		return
	}
	// It goes on if the app goes away, as every change does.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), buildsTimeout+time.Minute)
	defer cancel()
	if err := s.takeBranch(ctx, app.owner, q.Branch, plumbing.NewHash(q.Commit)); err != nil {
		fail(w, err)
		return
	}
	slog.Info("main moved", "commit", q.Commit, "by", app.ID)
	answer(w, http.StatusOK, map[string]any{"main": q.Commit})
}

func (s *server) takeBranch(ctx context.Context, owner, branch string, commit repo.Hash) error {
	unlock, err := s.repos.lock(ctx, owner)
	if err != nil {
		return err
	}
	defer unlock()
	saved, err := s.store.repo(ctx, owner, true)
	if err != nil {
		return err
	}
	if at, ok := saved.branches[branch]; !ok {
		return refusedNoBranch
	} else if at != commit {
		return refusedCommit
	}
	objects, err := repo.Open(saved.pack)
	if err != nil {
		return err
	}
	if !saved.main.IsZero() {
		if forward, err := objects.Contains(commit, saved.main); err != nil {
			return err
		} else if !forward {
			return refusedBehind
		}
	}
	built, removed, err := s.buildChanges(ctx, objects, saved.main, commit)
	if err != nil {
		return err
	}
	// The branch has got what it asked for.
	if err := s.store.changeRepo(ctx, owner, saved, repoChange{main: commit, deleted: []string{branch}, built: built, removed: removed}); err != nil {
		return err
	}
	s.changes.tell(owner)
	return nil
}

// removePlugin ends the plugin's link and removes what runs without one. If main has the plugin, a commit on main removes its folder.
func (s *server) removePlugin(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), buildsTimeout+time.Minute) // a push can hold the repo
	defer cancel()
	id := r.PathValue("id")
	machine, err := s.removePluginByID(ctx, app.owner, id)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner, machine)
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
		commit, err := objects.RemovePlugin(saved.main, id)
		if err != nil {
			return "", err
		}
		next := savedRepo{main: commit, branches: saved.branches}
		pack, err := objects.Pack(next.tips())
		if err != nil {
			return "", err
		}
		if err := s.store.changeRepo(ctx, owner, saved, repoChange{pack: pack, main: commit}); err != nil {
			return "", err
		}
	}
	return s.store.removePlugin(ctx, owner, id)
}

// removePlugin removes the build that stays and the link, and returns the link's machine, or an empty text.
func (s *store) removePlugin(ctx context.Context, owner, id string) (machine string, err error) {
	return s.ofPlugin(ctx, `
		WITH stays AS (DELETE FROM plugins WHERE owner = $1 AND id = $2 RETURNING id),
			link AS (DELETE FROM linked_folders WHERE owner = $1 AND plugin = $2 RETURNING machine)
		SELECT coalesce((SELECT machine::text FROM link), '') WHERE EXISTS (SELECT FROM stays) OR EXISTS (SELECT FROM link)`, owner, id)
}

// pushedBranch is a branch that somebody asks to create, move or delete.
type pushedBranch struct {
	ref      string
	old, new repo.Hash // zero if there is none
}

// takePush changes all of these branches or none. An error can be a *refusedRef, if it is about one of them.
func (s *server) takePush(ctx context.Context, m Machine, pushed []pushedBranch, pack []byte) error {
	unlock, err := s.repos.lock(ctx, m.owner)
	if err != nil {
		return err
	}
	defer unlock()
	saved, err := s.store.repo(ctx, m.owner, true)
	if err != nil {
		return err
	}
	next := savedRepo{main: saved.main, branches: maps.Clone(saved.branches)}
	change := repoChange{pushed: map[string]repo.Hash{}, machine: m.ID}
	for _, p := range pushed {
		name, err := branchOf(p.ref)
		if err != nil {
			return &refusedRef{p.ref, err}
		}
		if saved.branches[name] != p.old {
			return &refusedRef{p.ref, refusedBranch("the branch has moved meanwhile, so fetch it first")}
		}
		delete(next.branches, name)
		if p.new.IsZero() {
			change.deleted = append(change.deleted, name)
		} else {
			change.pushed[name], next.branches[name] = p.new, p.new
		}
	}
	for name := range change.pushed {
		for other := range next.branches {
			// Git keeps a branch in a file, whose name cannot be the one of a folder too.
			if strings.HasPrefix(other, name+"/") || strings.HasPrefix(name, other+"/") {
				return &refusedRef{"refs/heads/" + name, refusedBranch("there is a branch " + other + ", beside which Git allows no such name")}
			}
		}
	}
	objects, err := repo.Open(saved.pack)
	if err != nil {
		return err
	}
	if len(pack) > 0 {
		if err := objects.Add(pack); err != nil {
			return err
		}
	}
	if change.pack, err = objects.Pack(next.tips()); err != nil { // also if a commit is missing
		return err
	}
	for name, commit := range change.pushed {
		if _, _, err := s.buildChanges(ctx, objects, saved.main, commit); err != nil {
			return &refusedRef{"refs/heads/" + name, err}
		}
	}
	return s.store.changeRepo(ctx, m.owner, saved, change)
}

// refusedRef is an error that is about one of the references that were pushed.
type refusedRef struct {
	ref string
	error
}

func (r *refusedRef) Unwrap() error { return r.error }
