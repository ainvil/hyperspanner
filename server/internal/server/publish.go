package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// The person publishes a linked folder, or takes a plugin back to an earlier state. Each is a commit on main that changes only this plugin.
// They look at the difference first, and their yes names both of its sides.

// pluginState is a commit on main, as the app shows it in the history of a plugin.
type pluginState struct {
	Commit  string    `json:"commit"`
	Time    time.Time `json:"time"`
	Author  string    `json:"author"`
	Text    string    `json:"text"`
	Current bool      `json:"current"` // main has the same files now
}

// pluginChanges is what would change on main.
type pluginChanges struct {
	Main string `json:"main"` // the commit that main has now, or empty
	To   string `json:"to"`   // the hash of the linked folder's source, or the commit of an earlier state
	// State is that earlier state, or nil for the linked folder.
	State    *pluginState    `json:"state"`
	Files    []fileChange    `json:"files"`
	Packages []packageChange `json:"packages"`
	Parts    []string        `json:"parts"`   // that the plugin has after the change: "app", "server", "machine" and "agent"
	Problem  string          `json:"problem"` // why this cannot be done, or empty
}

type fileChange struct {
	Path   string `json:"path"`
	Change string `json:"change"` // "added", "removed" or "changed"
	Diff   string `json:"diff"`   // unified, or empty
	Hidden bool   `json:"hidden"` // the content differs without a diff here, since it is no text or too long
	// Kind is empty for a plain file. Otherwise it is "program", "link" or "module", or says what it was and is, as in "file → program".
	// Only the changes of a branch have it.
	Kind string `json:"kind"`
}

// packageChange is a package from npm in the lock file. A version is empty on the side that lacks it.
type packageChange struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
}

const (
	maxHistory  = 100
	maxDiffFile = 512 << 10 // of one side
	maxDiffs    = 4 << 20   // of all files together
	maxCompared = 64 << 20  // bytes of all files together, since a small repo can name the same long file many times
)

// diffRoom is what is left of the two limits for all files together.
type diffRoom struct{ diffs, compared int }

func newDiffRoom() *diffRoom { return &diffRoom{maxDiffs, maxCompared} }

// linkedSource is the source of a linked folder's last build, which is what runs.
func (s *store) linkedSource(ctx context.Context, owner, id string) (*bundle.Source, error) {
	var archive []byte
	err := s.db.QueryRow(ctx, `SELECT archive FROM linked_folders WHERE owner = $1 AND plugin = $2`, owner, id).Scan(&archive)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && archive == nil {
		return nil, refusedNoSource
	}
	if err != nil {
		return nil, err
	}
	return bundle.Read(archive)
}

// hasPlugin refuses an ID that the person's list does not have.
func (s *store) hasPlugin(ctx context.Context, owner, id string) error {
	_, err := s.ofPlugin(ctx, `SELECT id FROM `+runningPlugins+` WHERE id = $2`, owner, id)
	return err
}

func (s *server) openRepo(ctx context.Context, owner string) (*savedRepo, *repo.Repo, error) {
	saved, err := s.store.repo(ctx, owner, true)
	if err != nil {
		return nil, nil, err
	}
	objects, err := repo.Open(saved.pack)
	return saved, objects, err
}

func commitText(h repo.Hash) string {
	if h.IsZero() {
		return ""
	}
	return h.String()
}

// history lists the states of a plugin on main.
func (s *server) history(w http.ResponseWriter, r *http.Request, app App) {
	id := r.PathValue("id")
	if err := s.store.hasPlugin(r.Context(), app.owner, id); err != nil {
		fail(w, err)
		return
	}
	saved, objects, err := s.openRepo(r.Context(), app.owner)
	var states []repo.State
	var now repo.Hash
	if err == nil {
		states, err = objects.History(saved.main, id, maxHistory)
	}
	if err == nil {
		now, err = objects.PluginTree(saved.main, id)
	}
	if err != nil {
		fail(w, err)
		return
	}
	list := make([]pluginState, len(states))
	for i, state := range states {
		list[i] = viewState(state, now)
	}
	answer(w, http.StatusOK, map[string]any{"states": list})
}

func viewState(s repo.State, now repo.Hash) pluginState {
	return pluginState{s.Commit.String(), s.Time, s.Author, s.Text, s.Tree == now}
}

// earlier returns the tree that a plugin had in a commit, which has to be one of main.
func earlier(objects *repo.Repo, main repo.Hash, id, commit string) (repo.Hash, error) {
	if !plumbing.IsHash(commit) || main.IsZero() {
		return repo.Hash{}, refusedNoState
	}
	at := plumbing.NewHash(commit)
	if on, err := objects.Contains(main, at); err != nil {
		return repo.Hash{}, err
	} else if !on {
		return repo.Hash{}, refusedNoState
	}
	tree, err := objects.PluginTree(at, id)
	if err == nil && tree.IsZero() {
		err = refusedNoState
	}
	return tree, err
}

// showChanges compares main with the linked folder, or with the earlier state that the query `commit` names.
func (s *server) showChanges(w http.ResponseWriter, r *http.Request, app App) {
	changes, err := s.changesOf(r.Context(), app.owner, r.PathValue("id"), r.URL.Query().Get("commit"))
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, changes)
}

func (s *server) changesOf(ctx context.Context, owner, id, commit string) (*pluginChanges, error) {
	if err := s.store.hasPlugin(ctx, owner, id); err != nil {
		return nil, err
	}
	saved, objects, err := s.openRepo(ctx, owner)
	if err != nil {
		return nil, err
	}
	c := &pluginChanges{Main: commitText(saved.main), To: commit, Packages: []packageChange{}, Parts: []string{}}
	now, err := objects.PluginTree(saved.main, id)
	if err != nil {
		return nil, err
	}
	before, after := map[string][]byte{}, map[string][]byte{}
	if !now.IsZero() {
		if before, err = objects.Files(now); err != nil {
			return nil, err
		}
	}
	var source *bundle.Source
	if commit == "" {
		if source, err = s.store.linkedSource(ctx, owner, id); err != nil {
			return nil, err
		}
		c.To, after = source.Hash(), source.OwnFiles()
		if source.LacksLock() {
			c.Problem = bundle.ErrNoLock.Error()
		}
	} else {
		tree, err := earlier(objects, saved.main, id, commit)
		if err != nil {
			return nil, err
		}
		state := viewState(objects.Describe(plumbing.NewHash(commit)), now)
		state.Current = tree == now
		c.State = &state
		if after, err = objects.Files(tree); err == nil {
			source, err = bundle.New(after)
		}
		if err != nil { // such as a state from a branch that nobody could push today
			c.Problem = err.Error()
		}
	}
	if source != nil {
		c.Parts = partsIn(source)
	}
	c.Files, c.Packages = compareFiles(before, after), comparePackages(before, after)
	return c, nil
}

// partsIn names the parts that a plugin has.
func partsIn(source *bundle.Source) []string {
	m, parts := source.Manifest(), []string{}
	for _, part := range []struct{ name, path string }{{"app", m.App}, {"server", m.Server}, {"machine", m.Machine}, {"agent", m.Agent}} {
		if part.path != "" {
			parts = append(parts, part.name)
		}
	}
	return parts
}

// compareFiles lists the files that differ, by their paths.
func compareFiles(before, after map[string][]byte) []fileChange {
	both := maps.Clone(before)
	maps.Copy(both, after)
	found, room := []fileChange{}, newDiffRoom()
	for _, name := range slices.Sorted(maps.Keys(both)) {
		old, was := before[name]
		now, is := after[name]
		if was && is && bytes.Equal(old, now) {
			continue
		}
		found = append(found, compareFile(name, old, now, was, is, room))
	}
	return found
}

// compareFile shows the difference of a file that was there before, is there after, or both, if the room is enough for it.
func compareFile(name string, old, now []byte, was, is bool, room *diffRoom) fileChange {
	f := fileChange{Path: name, Change: "changed"}
	if !was {
		f.Change = "added"
	} else if !is {
		f.Change = "removed"
	}
	room.compared -= len(old) + len(now)
	if room.compared >= 0 && isText(old) && isText(now) {
		// The names would add lines to the difference if they had a line break.
		if diff := udiff.Unified("a", "b", string(old), string(now)); len(diff) <= room.diffs {
			f.Diff = diff
			room.diffs -= len(diff)
		}
	}
	f.Hidden = f.Diff == "" && !bytes.Equal(old, now)
	return f
}

func isText(b []byte) bool {
	return len(b) <= maxDiffFile && utf8.Valid(b) && !bytes.Contains(b, []byte{0})
}

// comparePackages also lists a package whose version stays, but whose content is another one.
func comparePackages(before, after map[string][]byte) []packageChange {
	old, now := bundle.Packages(before), bundle.Packages(after)
	both := maps.Clone(old)
	if both == nil {
		both = map[string]bundle.Package{}
	}
	maps.Copy(both, now)
	found := []packageChange{}
	for folder, p := range both {
		if old[folder] != now[folder] {
			found = append(found, packageChange{p.Name, old[folder].Version, now[folder].Version})
		}
	}
	slices.SortFunc(found, func(a, b packageChange) int {
		return strings.Compare(a.Name+"\x00"+a.Before+"\x00"+a.After, b.Name+"\x00"+b.Before+"\x00"+b.After)
	})
	return slices.Compact(found) // a package can be in several folders
}

// commitPlugin adds a commit to main that gives the plugin the tree that next returns.
// It refuses if main has another commit than the one in the person's yes.
func (s *server) commitPlugin(ctx context.Context, owner, id, main string, next func(objects *repo.Repo, main, now repo.Hash) (tree repo.Hash, text string, err error), also func(pgx.Tx) error) error {
	return s.withBuilds(ctx, owner, func(done builds) ([]missing, error) {
		saved, objects, err := s.openRepo(ctx, owner)
		if err != nil {
			return nil, err
		}
		if commitText(saved.main) != main {
			return nil, refusedOtherPart
		}
		now, err := objects.PluginTree(saved.main, id)
		if err != nil {
			return nil, err
		}
		tree, text, err := next(objects, saved.main, now)
		if err != nil {
			return nil, refusedFiles(err)
		}
		if tree == now {
			return nil, refusedSame
		}
		commit, err := objects.SetPlugin(saved.main, id, tree, text)
		if err != nil {
			return nil, refusedFiles(err)
		}
		built, removed, needed, err := done.compare(objects, saved.main, commit, "")
		if err != nil || needed != nil {
			return needed, err
		}
		after := savedRepo{main: commit, branches: saved.branches}
		pack, err := objects.Pack(after.tips())
		if err != nil {
			return nil, refusedFiles(err)
		}
		return nil, s.store.changeRepo(ctx, owner, saved, repoChange{pack: pack, main: commit, built: built, removed: removed, also: also})
	})
}

// refusedFiles tells the person what is wrong with files that the repo cannot take.
func refusedFiles(err error) error {
	var wrong *repo.Error
	if errors.As(err, &wrong) {
		return refusedSource(err)
	}
	return err
}

// publishPlugin is the person's yes to what the linked folder brings. The folder stays linked.
func (s *server) publishPlugin(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Main, To string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	id := r.PathValue("id")
	s.changeMain(w, r, app, "plugin published", id, func(ctx context.Context) ([]string, error) {
		// A later save in the folder is none of this yes, and does not change what is read here.
		source, err := s.store.linkedSource(ctx, app.owner, id)
		if err != nil {
			return nil, err
		}
		if source.Hash() != q.To {
			return nil, refusedOtherPart
		}
		if source.LacksLock() {
			return nil, refusedSource(bundle.ErrNoLock)
		}
		return nil, s.commitPlugin(ctx, app.owner, id, q.Main, func(objects *repo.Repo, _, now repo.Hash) (repo.Hash, string, error) {
			tree, err := objects.PutFiles(now, source.OwnFiles())
			return tree, "Publish the plugin " + id, err
		}, func(tx pgx.Tx) error {
			// The person can have ended the link or removed the plugin during the build.
			_, err := ofPlugin(ctx, tx, `SELECT plugin FROM linked_folders WHERE owner = $1 AND plugin = $2 FOR UPDATE`, app.owner, id)
			if err == refusedNoPlugin {
				return refusedNoSource
			}
			return err
		})
	})
}

// goBack is the person's yes to an earlier state. It ends the link, since the folder would otherwise run in place of that state.
func (s *server) goBack(w http.ResponseWriter, r *http.Request, app App) {
	var q struct{ Main, To string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	id := r.PathValue("id")
	s.changeMain(w, r, app, "plugin gone back", id, func(ctx context.Context) ([]string, error) {
		if err := s.store.hasPlugin(ctx, app.owner, id); err != nil {
			return nil, err
		}
		var machines []string
		onMain := false
		err := s.commitPlugin(ctx, app.owner, id, q.Main, func(objects *repo.Repo, main, now repo.Hash) (repo.Hash, string, error) {
			onMain = !now.IsZero()
			tree, err := earlier(objects, main, id, q.To)
			if err != nil {
				return tree, "", err
			}
			then := objects.Describe(plumbing.NewHash(q.To)).Time.Format("2006-01-02 15:04")
			return tree, fmt.Sprintf("Take the plugin %s back to how it was on %s UTC\n\nThat was in the commit %s.", id, then, q.To), nil
		}, func(tx pgx.Tx) error {
			machine, err := ofPlugin(ctx, tx, endLink, app.owner, id)
			if err == refusedNoPlugin && onMain { // it had no link, and the person has not removed it during the build
				return nil
			}
			machines = []string{machine}
			return err
		})
		return machines, err
	})
}

// changeMain runs a change of main, which also returns the machines that have to hear of it.
func (s *server) changeMain(w http.ResponseWriter, r *http.Request, app App, what, id string, change func(context.Context) ([]string, error)) {
	// It goes on if the app goes away, as every change does.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), buildsTimeout+time.Minute)
	defer cancel()
	machines, err := change(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(append(machines, app.owner, pluginHost{app.owner}.key(), projectsKey(app.owner))...)
	slog.Info(what, "plugin", id, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}

// turnPlugin turns a plugin off or on.
func (s *server) turnPlugin(off bool) func(http.ResponseWriter, *http.Request, App) {
	return func(w http.ResponseWriter, r *http.Request, app App) {
		answerDone(w, s.setPluginOff(r, app, off))
	}
}

// setPluginOff has every app and the plugin host obey at once.
func (s *server) setPluginOff(r *http.Request, app App, off bool) error {
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	if err := s.store.setPluginOff(ctx, app.owner, id, off); err != nil {
		return err
	}
	s.changes.tell(app.owner, pluginHost{app.owner}.key())
	slog.Info("plugin turned", "plugin", id, "off", off, "by", app.ID)
	return nil
}

func (s *store) setPluginOff(ctx context.Context, owner, id string, off bool) error {
	if err := s.hasPlugin(ctx, owner, id); err != nil {
		return err
	}
	sql := `DELETE FROM plugins_off WHERE owner = $1 AND plugin = $2`
	if off {
		sql = `INSERT INTO plugins_off (owner, plugin) VALUES ($1, $2) ON CONFLICT DO NOTHING`
	}
	_, err := s.db.Exec(ctx, sql, owner, id)
	return err
}

// pluginView is a plugin as the page shows it.
type pluginView struct {
	Plugin
	On string // the name of the linked folder's machine
}

func (s *server) pluginsPage(w http.ResponseWriter, r *http.Request, app App) {
	plugins, err := s.store.plugins(r.Context(), app.owner)
	var machines []Machine
	if err == nil {
		machines, err = s.store.machines(r.Context(), app.owner)
	}
	if err != nil {
		showRefusal(w, err, "/")
		return
	}
	views := make([]pluginView, len(plugins))
	for i, p := range plugins {
		views[i] = pluginView{Plugin: p}
		for _, m := range machines {
			if p.Machine != nil && m.ID == *p.Machine {
				views[i].On = m.Name
			}
		}
	}
	show(w, http.StatusOK, "Plugins", "/", "plugins", views)
}

func (s *server) turnPluginOffOnPage(w http.ResponseWriter, r *http.Request, app App) {
	done(w, r, s.setPluginOff(r, app, true), "/plugins", "/plugins")
}
