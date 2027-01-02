package runner

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The server deletes a machine in these steps (server/docs/protocol.md, "Deleting a machine"):
// it has the runner start nothing new, asks it what would be lost, and archives each session.

var (
	errDeleting   = errors.New("this machine is being deleted, and starts nothing new")
	errOnlyServer = errors.New("only the server can ask for this")
	errLeft       = errors.New("the program that asked for this has left")
)

// losses is what the end of this machine would lose.
type losses struct {
	Sessions []lostSession `json:"sessions"`
	Repos    []lostRepo    `json:"repos"`
}

type lostSession struct {
	ID         string     `json:"id"`
	Title      *string    `json:"title"`
	Work       []lostWork `json:"work"`       // in its worktrees
	Transcript bool       `json:"transcript"` // it is only on this machine
	Problem    string     `json:"problem"`    // why the session cannot be archived, or empty
}

// lostRepo is the work in a repo that is not in a session's worktree.
type lostRepo struct {
	lostWork
	Sessions []string `json:"sessions"` // those that began in the repo or have had a worktree of it
}

// hold has nothing new begin, except for what this client asks for, until the client is gone.
func (c *client) hold() error {
	a := &c.r.awake
	a.gate.Lock()
	defer a.gate.Unlock()
	select {
	case <-c.gone:
		return errLeft
	default:
	}
	a.held = c // in place of an earlier connection of the server's, which it has lost
	return nil
}

func (r *Runner) release(c *client) {
	r.awake.gate.Lock()
	defer r.awake.gate.Unlock()
	if r.awake.held == c {
		r.awake.held = nil
	}
}

// stopAll ends the setup of projects, the hosts of all sessions, the terminals, the SSH connections through the server and what else works for them. The client holds the machine, so nothing starts again.
// The sessions stay open, as when the machine sleeps.
func (r *Runner) stopAll(c *client) error {
	for {
		select {
		case <-c.gone: // others can start something again
			return errLeft
		default:
		}
		r.projects.end(errDeleting)
		// What had begun before the hold can still make a session or start a host.
		rest := r.awake.othersWork(c)
		everyOne := func(terminalFile) bool { return true }
		if err := errors.Join(r.stopHosts(), r.closeTerminals(everyOne), r.stopScope(sshScope("*"))); err != nil || !rest {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (a *awake) othersWork(c *client) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, by := range a.doing {
		if by != c {
			return true
		}
	}
	return false
}

func (r *Runner) stopHosts() error {
	all := slices.DeleteFunc(r.allSessions(), session.archived) // those have ended
	errs := make(chan error, len(all))
	for _, s := range all {
		go func() {
			defer r.lock(s.ID)()
			defer r.markLeaving(s.ID, stateClosed)()
			errs <- errors.Join(r.stopHost(s.ID), r.stopWorktreeCreation(s.ID))
		}()
	}
	var err error
	for range all {
		err = errors.Join(err, <-errs)
	}
	return err
}

// allSessions returns the archived ones too, oldest first.
func (r *Runner) allSessions() []session {
	r.mu.Lock()
	all := slices.Collect(maps.Values(r.sessions))
	r.mu.Unlock()
	slices.SortFunc(all, func(a, b session) int {
		return cmp.Or(a.Created.Compare(b.Created), strings.Compare(a.ID, b.ID))
	})
	return all
}

// findLoss looks for all that would be lost with this machine, and changes nothing.
// With `stop`, it first ends the agents, so that nothing of theirs comes after it.
func (r *Runner) findLoss(c *client, stop bool) (any, error) {
	if stop {
		if err := r.stopAll(c); err != nil {
			return nil, err
		}
	}
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, err
	}
	look := &inspector{r: r, env: env, remotes: map[string]remoteState{}, home: home}
	toArchive, lost, _ := look.lossIn(r.allSessions(), r.ownClone(home), nil)
	return map[string]any{"sessions": toArchive, "lost": lost}, nil
}

// lossIn looks for what would be lost with the folder that goes, and with these sessions. It passes over the runner's own clones.
// If only the folder of a project goes, `keep` says whether the work at a path counts, with the main checkout of its repo.
// It also returns the IDs of the sessions that are not archived, and the main checkouts of the repos.
func (i *inspector) lossIn(all []session, own func(path string) bool, keep func(repo, path string) bool) (toArchive []string, lost losses, checkouts []string) {
	r, look := i.r, i
	machine := keep == nil
	if machine {
		keep = func(string, string) bool { return true }
	}
	lost = losses{[]lostSession{}, []lostRepo{}}
	toArchive = []string{}
	seen := map[string]string{} // the commit of each worktree that a session has
	for _, s := range all {
		l := lostSession{ID: s.ID, Work: []lostWork{}}
		if s.archived() {
			l.Transcript = r.onlyHere(s)
		} else {
			toArchive = append(toArchive, s.ID)
			found, err := look.all(s)
			if work, ok := errors.AsType[lostWorkError](err); ok {
				l.Work = work.Lost
			}
			for _, w := range found {
				path := w.Path
				if real, err := filepath.EvalSymlinks(path); err == nil {
					path = real // as Git names it
				}
				seen[path] = w.Commit
			}
			script, err := findScript(s.firstCheckout(), "archive")
			if err != nil {
				l.Problem = err.Error()
			}
			if file := r.agentFile(s); machine && script == "" && file != "" {
				_, err := os.Stat(file)
				l.Transcript = !errors.Is(err, fs.ErrNotExist)
			}
		}
		if len(l.Work) > 0 || l.Transcript || l.Problem != "" {
			h, _ := r.readHost(s.ID)
			l.Title = h.Title
			lost.Sessions = append(lost.Sessions, l)
		}
	}

	repos, unread := findRepos(i.env, i.home, own, all)
	checkouts = slices.Sorted(maps.Keys(repos))
	for _, checkout := range checkouts {
		for _, l := range look.repo(checkout, seen) {
			if keep(checkout, l.Path) {
				lost.Repos = append(lost.Repos, lostRepo{l, repos[checkout]})
			}
		}
	}
	// For archiving, it is enough to say that a remote did not answer: the repo stays. Here it goes too.
	for _, repo := range slices.Sorted(maps.Keys(look.remotes)) {
		if silent := look.remotes[repo].silent; silent != "" && keep(repo, repo) {
			lost.addProblem(repo, silent, repos[repo])
		}
	}
	for _, folder := range slices.Sorted(maps.Keys(unread)) {
		lost.addProblem(folder, unread[folder], nil)
	}
	return toArchive, lost, checkouts
}

// addProblem notes at a place outside of the sessions' worktrees that the runner could not look there.
func (l *losses) addProblem(path, why string, sessions []string) {
	at := slices.IndexFunc(l.Repos, func(r lostRepo) bool { return r.Path == path })
	if at < 0 {
		work := lostWork{Path: path, Changes: []string{}, Commits: []string{}}
		l.Repos = append(l.Repos, lostRepo{work, append([]string{}, sessions...)})
		at = len(l.Repos) - 1
	}
	l.Repos[at].Problem = cmp.Or(l.Repos[at].Problem, why)
}

// onlyHere says whether the transcript of an archived session is only on this machine.
func (r *Runner) onlyHere(s session) bool {
	if s.Archive.Taken {
		return false
	}
	_, err := os.Stat(filepath.Join(r.archiveFolder(s.ID), "transcript.jsonl"))
	return err == nil // a script of before the runner noted that can have moved it
}

// firstCheckout is where the runner looks for the script archive of a session that is not archived.
func (s session) firstCheckout() string {
	if len(s.Worktrees) > 0 {
		return s.Worktrees[0].Checkout
	}
	return s.Folder
}

// notSearched are folders in which nobody works on a repo, and which can have very many files.
var notSearched = []string{"node_modules", ".cache", ".cargo"}

// findRepos returns the main checkouts of the repos of all sessions, and of those in the home folder.
// Each has the IDs of the sessions that began in it or have had a worktree of it.
// A repo without a main checkout has its own folder, and is found through its worktrees and its clones.
// It passes over those that are the runner's own.
// The unread are the folders in which it could not look, each with the reason.
func findRepos(env []string, home string, own func(path string) bool, sessions []session) (repos map[string][]string, unread map[string]string) {
	repos, unread = map[string][]string{}, map[string]string{}
	add := func(folder, session string) {
		checkout := repoAt(env, folder)
		if checkout == "" {
			return
		}
		if _, ok := repos[checkout]; !ok {
			repos[checkout] = []string{}
		}
		if session != "" && !slices.Contains(repos[checkout], session) {
			repos[checkout] = append(repos[checkout], session)
		}
	}
	for _, s := range sessions {
		add(s.Folder, s.ID)
		for _, w := range s.Worktrees {
			add(w.Checkout, s.ID)
		}
		if s.Archive != nil {
			for _, w := range s.Archive.Worktrees {
				add(w.Checkout, s.ID)
			}
		}
	}
	filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) || path == home {
				unread[path] = err.Error()
			}
			return nil // WalkDir goes on beside it
		}
		if !d.IsDir() {
			// A submodule has such a file too, and goes with its repo.
			if text, err := os.ReadFile(path); d.Name() == ".git" && err == nil && !strings.Contains(string(text), "/.git/modules/") {
				add(filepath.Dir(path), "")
			}
			return nil
		}
		if slices.Contains(notSearched, d.Name()) || own(path) {
			return fs.SkipDir
		}
		if d.Name() == ".git" {
			add(filepath.Dir(path), "")
			return fs.SkipDir
		}
		return nil
	})
	// Of a repo and its remote in the home folder, either can have what the other one lacks.
	for next := slices.Collect(maps.Keys(repos)); len(next) > 0; next = next[1:] {
		ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
		g := gitIn{ctx, env, next[0]}
		names, _ := g.run("remote") // an error comes again with the look at the repo
		for name := range strings.FieldsSeq(names) {
			path := g.remoteIn(home, name)
			if path == "" {
				continue
			}
			if at := repoAt(env, path); at != "" {
				path = at
			}
			if _, ok := repos[path]; !ok {
				repos[path] = []string{}
				next = append(next, path)
			}
		}
		cancel()
	}
	return repos, unread
}

// repoAt returns the main checkout of the repo that a folder is in, or the repo's own folder if it has none.
// It returns nothing if the folder is in no repo.
func repoAt(env []string, folder string) string {
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return ""
	}
	for {
		git := filepath.Join(folder, ".git")
		if info, err := os.Stat(git); err == nil {
			if !info.IsDir() {
				ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
				defer cancel()
				g := gitIn{ctx, env, folder}
				if main, err := mainCheckout(g); err == nil {
					return main
				}
				if own, err := g.run("rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
					return strings.TrimSuffix(own, "\n")
				}
				return folder // the look at it then says what is wrong with it
			}
			if _, err := os.Lstat(filepath.Join(git, "HEAD")); err == nil {
				return folder
			}
		}
		if isBare(folder) {
			return folder
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return ""
		}
		folder = parent
	}
}

// isBare says whether the folder has Git's own files, as that of a repo without a main checkout.
func isBare(folder string) bool {
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			return false
		}
	}
	return true
}

// repo returns the work in a repo that no session's worktree has: in its main checkout, its other worktrees, its branches, tags and stashes.
// The commits of the worktrees in `seen` and their ancestors are named already.
func (i *inspector) repo(checkout string, seen map[string]string) (lost []lostWork) {
	ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
	defer cancel()
	look := func(path string, revisions ...string) (commit string) {
		var a archivedWorktree
		if l := i.worktree(ctx, worktree{Checkout: checkout, Path: path}, &a, revisions...); l.any() {
			lost = append(lost, l)
		}
		return a.Commit
	}
	rest := []string{"HEAD", "--exclude=refs/remotes/*", "--all"}
	paths, err := gitIn{ctx, i.env, checkout}.worktrees()
	if err != nil {
		return []lostWork{{Path: checkout, Changes: []string{}, Commits: []string{}, Problem: err.Error()}}
	}
	for _, path := range paths {
		if path == checkout {
			continue
		}
		commit, ok := seen[path]
		if _, err := os.Lstat(path); !ok && err == nil {
			commit = look(path)
		}
		if commit != "" {
			rest = append(rest, "^"+commit)
		}
	}
	if !isBare(checkout) {
		look(checkout, rest...)
		return lost
	}
	l := lostWork{Path: checkout, Changes: []string{}, Commits: []string{}}
	commits, _, err := i.unpushed(gitIn{ctx, i.env, checkout}, checkout, rest[1:]...)
	if err != nil {
		l.Problem = err.Error()
	}
	l.Commits, l.Rest = firstLost(commits), restOf(commits)
	if l.any() {
		lost = append(lost, l)
	}
	return lost
}

// worktrees returns the paths of all of the repo's worktrees, and that of its main checkout or its own folder.
func (g gitIn) worktrees() (paths []string, err error) {
	list, err := g.run("worktree", "list", "--porcelain", "-z")
	for line := range strings.SplitSeq(list, "\x00") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			paths = append(paths, path)
		}
	}
	return paths, err
}

func (l lostWork) any() bool { return l.Problem != "" || len(l.Changes)+len(l.Commits) > 0 }

// restOf stands for what an answer leaves out of these lists, so that somebody can see whether that changes.
func restOf(lists ...[]string) string {
	h, more := sha256.New(), false
	for _, list := range lists {
		if len(list) > maxLost {
			more = true
			fmt.Fprintf(h, "%q", list[maxLost:])
		}
		h.Write([]byte{0})
	}
	if !more {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
