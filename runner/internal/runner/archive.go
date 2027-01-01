package runner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// archive is what the runner keeps about a session that is archived, or that is on the way there or back.
type archive struct {
	Step      string             `json:"step"`
	Time      time.Time          `json:"time"`      // when archiving began
	Files     []string           `json:"files"`     // what the folder archive/<id>/ got, apart from session.json
	Worktrees []archivedWorktree `json:"worktrees"` // one for each of the session's
}

// The steps, in their order. If one fails or the runner ends, the session stays at it.
const (
	stepArchive  = "archive"  // the files are copied for the script archive, and it runs. Nothing is lost yet
	stepTeardown = "teardown" // the script teardown runs for each worktree
	stepRemove   = "remove"   // the worktrees and the session's folder are deleted
	stepFiles    = "files"    // from here on, the session is archived. The files that were copied are deleted where they came from
	stepArchived = "archived"
	stepSetup    = "setup" // restoring has put the files back, and makes the worktrees again
)

// archivedWorktree says how to make a worktree again.
type archivedWorktree struct {
	Checkout string `json:"checkout"`
	Path     string `json:"path"`
	Remote   string `json:"remote"` // its address, or empty if the repo has none
	Branch   string `json:"branch"` // the one that it was on, or empty if it was on none
	Commit   string `json:"commit"` // empty if it was not there any more, or Git could not read it
	Pushed   bool   `json:"pushed"` // a remote has the commit, as the runner has just asked it
	TornDown bool   `json:"tornDown"`
}

// archived says whether the session is among the archived ones, and not in the list.
func (s session) archived() bool {
	return s.Archive != nil && (s.Archive.Step == stepFiles || s.Archive.Step == stepArchived)
}

// lostWork is what archiving would lose of one worktree.
type lostWork struct {
	Path    string   `json:"path"`
	Changes []string `json:"changes"` // the files that are not committed, as `git status --porcelain` names them
	Commits []string `json:"commits"` // those that no remote has, newest first, each with its subject
	Problem string   `json:"problem"` // why the runner could not look, or empty
}

// maxLost is how many changes and commits of a worktree an answer names.
const maxLost = 20

type lostWorkError []lostWork

func (e lostWorkError) Error() string {
	var b strings.Builder
	b.WriteString("the session is not archived, since this work would be lost:")
	for _, l := range e {
		if l.Problem != "" {
			fmt.Fprintf(&b, "\n%s could not be checked: %s", l.Path, l.Problem)
		}
		if len(l.Changes) > 0 {
			fmt.Fprintf(&b, "\n%s has changes that are not committed:\n  %s", l.Path, strings.Join(l.Changes, "\n  "))
		}
		if len(l.Commits) > 0 {
			fmt.Fprintf(&b, "\n%s has commits that no remote has:\n  %s", l.Path, strings.Join(l.Commits, "\n  "))
		}
	}
	return b.String()
}

// openOrArchive runs the operations whose answer has warnings.
func (r *Runner) openOrArchive(q request) (any, error) {
	if !validID.MatchString(q.Session) {
		return nil, errBadID
	}
	var warnings []string
	var err error
	switch q.Op {
	case "open":
		warnings, err = r.open(q.Session)
	case "restore":
		warnings, err = r.restore(q.Session)
	case "archive":
		if q.By == nil {
			warnings, err = r.archive(q.Session, q.Lose)
			break
		}
		if q.Lose {
			return nil, errors.New("only the person can say that work may be lost")
		}
		err = r.stoppedBy(q.By, q.Session, func() error {
			warnings, err = r.archive(q.Session, false)
			return err
		})
	}
	if err != nil {
		return nil, err
	}
	for _, w := range warnings {
		log.Printf("%s %q: %s", q.Op, q.Session, w)
	}
	return map[string]any{"warnings": append([]string{}, warnings...)}, nil
}

// archive keeps the session's files, and removes its worktrees and its folder.
// If lose is false, it stops before any work is lost.
// A repeat goes on at the step at which the last try ended.
func (r *Runner) archive(id string, lose bool) (warnings []string, err error) {
	defer r.lock(id)()
	s, ok := r.get(id)
	if !ok {
		return nil, errNoSession
	}
	if s.archived() {
		return nil, r.finishArchive(id) // a repeat
	}
	if err := r.checkOthers(s); err != nil {
		return nil, err
	}
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	look := &inspector{r: r, env: env, remotes: map[string]remoteState{}}
	if !lose {
		// Before the host ends, so that a refusal does not stop the agent.
		if _, lost := look.all(s); len(lost) > 0 {
			return nil, lost
		}
	}

	done := r.markLeaving(id, stateClosed)
	err = errors.Join(r.stopHost(id), r.stopWorktreeCreation(id))
	if err == nil {
		err = r.change(id, func(s *session) { s.Open = false })
	}
	done()
	if err != nil {
		return nil, err
	}
	if err := checkAgentLock(r.agentFile(s)); err != nil {
		return nil, err
	}

	// The agent could go on until now.
	check := func() ([]archivedWorktree, error) {
		s, _ = r.get(id)
		found, lost := look.all(s)
		if !lose && len(lost) > 0 {
			return nil, lost
		}
		return found, nil
	}
	found, err := check()
	if err != nil {
		return nil, err
	}
	if s.Archive == nil || s.Archive.Step != stepTeardown && s.Archive.Step != stepRemove {
		if err := r.toArchive(id, env, found); err != nil {
			return nil, err
		}
		if err := r.changeArchive(id, func(a *archive) { a.Step = stepTeardown }); err != nil {
			return nil, err
		}
		s, _ = r.get(id)
	}
	if s.Archive.Step == stepTeardown {
		for i := range s.Archive.Worktrees {
			if err := r.tearDown(id, env, i); err != nil {
				return nil, err
			}
		}
		// The scripts can have changed files too.
		if found, err = check(); err != nil {
			return nil, err
		}
	}
	if err := r.changeArchive(id, func(a *archive) { a.Step, a.Worktrees = stepRemove, found }); err != nil {
		return nil, err
	}
	warnings = look.warnings
	for i := range found {
		warning, err := r.removeArchived(id, env, i)
		if err != nil {
			return nil, err
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	if s.Dir != "" {
		if err := removeAll(s.Dir); err != nil {
			return nil, err
		}
	}
	if err := r.keepForReports(id, true); err != nil {
		return nil, err
	}
	err = r.change(id, func(s *session) {
		a := *s.Archive
		a.Step = stepFiles
		s.Archive, s.Variables = &a, nil // setup writes them again
	})
	if err != nil {
		return nil, err
	}
	if err := r.finishArchive(id); err != nil {
		warnings = append(warnings, err.Error())
	}
	return warnings, nil
}

// checkOthers refuses to archive a session that another one needs.
func (r *Runner) checkOthers(s session) error {
	r.mu.Lock()
	others := make([]session, 0, len(r.sessions))
	for _, other := range r.sessions {
		if other.ID != s.ID && !other.archived() {
			others = append(others, other)
		}
	}
	r.mu.Unlock()
	file := r.agentFile(s)
	for _, other := range others {
		if other.Open && s.Dir != "" && within(s.Dir, other.Folder) {
			return fmt.Errorf("the session %q (%s) works in %s, which would be deleted. Close it first", r.title(other.ID), other.ID, other.Folder)
		}
		if file != "" && r.agentFile(other) == file {
			return fmt.Errorf("the session %q (%s) has the same transcript. Remove one of the two from the list first", r.title(other.ID), other.ID)
		}
	}
	return nil
}

func within(folder, path string) bool {
	return path == folder || strings.HasPrefix(path, folder+"/")
}

// agentFile returns the path of the agent's own file of the session, or nothing if it is not known.
func (r *Runner) agentFile(s session) string {
	if h, _ := r.readHost(s.ID); h.SessionFile != nil {
		return *h.SessionFile
	}
	return s.File
}

// checkAgentLock returns an error if a live process has the agent's file open, such as pi in a terminal.
// The session's own host has ended. The host writes the lock (host/src/registry.ts).
func checkAgentLock(file string) error {
	if file == "" {
		return nil
	}
	b, err := os.ReadFile(file + ".herdr-chat.lock")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var lock struct {
		Pid   int    `json:"pid"`
		Stamp string `json:"stamp"` // when the process started
	}
	if json.Unmarshal(b, &lock) != nil || lock.Pid <= 0 {
		return nil
	}
	cmd := exec.Command("ps", "-o", "lstart=", "-p", fmt.Sprint(lock.Pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if exitedWith(err, 1) { // no such process
		return nil
	}
	if err == nil && lock.Stamp != "" && strings.TrimSpace(string(out)) != lock.Stamp {
		return nil // another process has got its pid
	}
	return fmt.Errorf("the process %d has the session's transcript open. End it first", lock.Pid)
}

// changeArchive changes the archive of a session. The function must not change the elements of a list.
func (r *Runner) changeArchive(id string, f func(*archive)) error {
	return r.change(id, func(s *session) {
		a := *s.Archive
		f(&a)
		s.Archive = &a
	})
}

// replaced returns a copy of a list in which one element is changed.
func replaced[T any](list []T, i int, f func(*T)) []T {
	list = slices.Clone(list)
	f(&list[i])
	return list
}

func (r *Runner) archiveFolder(id string) string { return filepath.Join(r.StateDir, "archive", id) }

// archivedFile is a file or a folder that an archived session has under another name.
type archivedFile struct {
	name string // in the archive's folder
	path string // where the session has it, or empty if it has none
}

func (r *Runner) archivedFiles(s session) []archivedFile {
	return []archivedFile{
		{"transcript.jsonl", r.agentFile(s)},
		{"messages.jsonl", filepath.Join(r.StateDir, "messages", s.ID+".jsonl")},
		{"attachments", filepath.Join(r.StateDir, "attachments", s.ID)},
	}
}

// toArchive copies the session's files into the archive's folder, and runs the script archive.
// The originals stay, so that the session can go on if a later step fails.
func (r *Runner) toArchive(id string, env []string, found []archivedWorktree) error {
	a := &archive{Step: stepArchive, Time: time.Now().UTC(), Files: []string{}, Worktrees: found}
	if err := r.change(id, func(s *session) { s.Archive = a }); err != nil {
		return err
	}
	s, _ := r.get(id)
	to := r.archiveFolder(id)
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	var files []string
	for _, f := range r.archivedFiles(s) {
		if f.path == "" {
			continue
		}
		copied, err := copyTree(f.path, filepath.Join(to, f.name))
		if err != nil {
			return err
		}
		for _, name := range copied {
			files = append(files, filepath.Join(f.name, name))
		}
	}
	if err := r.changeArchive(id, func(a *archive) { a.Files = files }); err != nil {
		return err
	}
	b, err := r.describe(s)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(to, "session.json"), b); err != nil {
		return err
	}
	return r.runSessionScript(s, env, "archive")
}

// describe returns the file session.json for the script archive (runner/docs/scripts.md).
func (r *Runner) describe(s session) ([]byte, error) {
	machine, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	type described struct {
		Checkout string `json:"checkout"`
		Remote   string `json:"remote"`
		Branch   string `json:"branch"`
		Commit   string `json:"commit"`
	}
	worktrees := []described{}
	for _, w := range s.Archive.Worktrees {
		if w.Commit != "" {
			worktrees = append(worktrees, described{w.Checkout, w.Remote, w.Branch, w.Commit})
		}
	}
	h, _ := r.readHost(s.ID)
	b, err := json.MarshalIndent(struct {
		ID        string      `json:"id"`
		Title     *string     `json:"title"`
		Folder    string      `json:"folder"`
		Machine   string      `json:"machine"`
		Created   time.Time   `json:"created"`
		Archived  time.Time   `json:"archived"`
		Worktrees []described `json:"worktrees"`
	}{s.ID, h.Title, s.Folder, machine, s.Created, s.Archive.Time, worktrees}, "", "  ")
	return append(b, '\n'), err
}

// runSessionScript runs the script archive or restore, if there is one.
func (r *Runner) runSessionScript(s session, env []string, name string) error {
	// Each of the session's worktrees can be of another repo, and the first one's decides for both scripts.
	from := s.Folder
	if len(s.Archive.Worktrees) > 0 {
		from = s.Archive.Worktrees[0].Checkout
	}
	path, err := findScript(from, name)
	if err != nil || path == "" {
		return err
	}
	folder := r.archiveFolder(s.ID)
	env = append(slices.Clone(env), "HYPERSPANNER_SESSION_ID="+s.ID, "HYPERSPANNER_ARCHIVE_DIR="+folder)
	if s.Dir != "" {
		env = append(env, "HYPERSPANNER_SESSION_DIR="+s.Dir)
	}
	return r.runScript(context.Background(), s.ID, path, folder, env)
}

// tearDown runs the script teardown for a worktree, unless it has succeeded before.
func (r *Runner) tearDown(id string, env []string, i int) error {
	s, _ := r.get(id)
	if s.Archive.Worktrees[i].TornDown {
		return nil
	}
	path, err := findScript(s.Worktrees[i].Checkout, "teardown")
	if err != nil {
		return err
	}
	if path != "" {
		// If the session goes on after all, setup has to run again.
		if err := r.change(id, func(s *session) {
			s.Worktrees = replaced(s.Worktrees, i, func(w *worktree) { w.SetUp = false })
		}); err != nil {
			return err
		}
		w := s.Worktrees[i]
		folder := w.Path
		if _, err := os.Stat(folder); err != nil { // somebody deleted it, and what setup made elsewhere is still there
			folder = s.Dir
			if err := os.MkdirAll(folder, 0o755); err != nil {
				return err
			}
		}
		if err := r.runScript(context.Background(), id, path, folder, scriptEnv(env, s, w)); err != nil {
			return err
		}
	}
	return r.changeArchive(id, func(a *archive) {
		a.Worktrees = replaced(a.Worktrees, i, func(w *archivedWorktree) { w.TornDown = true })
	})
}

// removeArchived deletes a worktree, and its branch if the runner made that and a remote has all of it.
func (r *Runner) removeArchived(id string, env []string, i int) (warning string, err error) {
	// If the session goes on after all, a worktree that is only half there is made again.
	if err := r.change(id, func(s *session) {
		s.Worktrees = replaced(s.Worktrees, i, func(w *worktree) { w.Made, w.SetUp = false, false })
	}); err != nil {
		return "", err
	}
	s, _ := r.get(id)
	w, a := s.Worktrees[i], s.Archive.Worktrees[i]
	ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
	defer cancel()
	unlock, err := r.lockRepo(ctx, w.Checkout)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := removeWorktree(env, w); err != nil {
		return "", err
	}
	if !w.OwnBranch || !a.Pushed || a.Branch != w.Branch {
		return "", nil
	}
	g := gitIn{ctx, env, w.Checkout}
	tip, err := g.run("rev-parse", "--verify", "--quiet", "refs/heads/"+a.Branch)
	if err == nil && strings.TrimSpace(tip) == a.Commit {
		_, err = g.run("branch", "--quiet", "-D", "--", a.Branch)
	}
	if err != nil && !exitedWith(err, 1) {
		return fmt.Sprintf("The branch %s stays in %s: %v", a.Branch, w.Checkout, err), nil
	}
	return "", nil
}

// finishArchives goes on with archives whose files the last runner had begun to delete.
func (r *Runner) finishArchives() {
	for id, s := range r.sessions {
		if s.archived() {
			logError(r.finishArchive(id))
		}
	}
}

// finishArchive deletes the files of an archived session where they came from.
func (r *Runner) finishArchive(id string) error {
	s, _ := r.get(id)
	if s.Archive.Step != stepFiles {
		return nil
	}
	errs := []error{os.RemoveAll(filepath.Join(r.StateDir, "images", id))} // the host makes them from the transcript
	for _, f := range r.archivedFiles(s) {
		if f.path != "" {
			errs = append(errs, os.RemoveAll(f.path))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the session is archived, but some of its files are still at their old place, and the runner tries again when it starts: %w", err)
	}
	r.messages.Delete(id)
	return r.changeArchive(id, func(a *archive) { a.Step = stepArchived })
}

// restore brings an archived session back into the list, as a closed one.
func (r *Runner) restore(id string) (warnings []string, err error) {
	defer r.lock(id)()
	s, ok := r.get(id)
	if !ok {
		return nil, errNoSession
	}
	if s.Archive == nil {
		return nil, nil // a repeat
	}
	if s.archived() {
		if err := r.fromArchive(id); err != nil {
			return nil, err
		}
	}
	return r.bringBackWorktrees(id)
}

// fromArchive runs the script restore, and puts the session's files back.
func (r *Runner) fromArchive(id string) error {
	if err := r.finishArchive(id); err != nil {
		return err
	}
	s, _ := r.get(id)
	env, err := loginEnv()
	if err != nil {
		return err
	}
	from := r.archiveFolder(id)
	if err := os.MkdirAll(from, 0o700); err != nil {
		return err
	}
	if err := r.runSessionScript(s, env, "restore"); err != nil {
		return err
	}
	var missing []string
	for _, name := range s.Archive.Files {
		if _, err := os.Stat(filepath.Join(from, name)); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the session can not be restored, since these files are not in %s, and no script restore has brought them back: %s", from, strings.Join(missing, ", "))
	}
	for _, f := range r.archivedFiles(s) {
		if f.path == "" {
			continue
		}
		if _, err := copyTree(filepath.Join(from, f.name), f.path); err != nil {
			return err
		}
	}
	r.mu.Lock()
	delete(r.removed, id)
	r.mu.Unlock()
	return r.changeArchive(id, func(a *archive) { a.Step = stepSetup })
}

// bringBackWorktrees makes the worktrees again that archiving has removed, and runs setup where teardown has run.
// A worktree that can not come back does not keep the session from going on: it is a warning.
func (r *Runner) bringBackWorktrees(id string) (warnings []string, err error) {
	// An earlier runner can have left a script behind.
	if err := r.stopScope(scriptScope(id)); err != nil {
		return nil, err
	}
	if err := r.changeArchive(id, func(a *archive) { a.Step = stepSetup }); err != nil {
		return nil, err
	}
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	s, _ := r.get(id)
	for _, a := range s.Archive.Worktrees {
		at := func(w worktree) bool { return w.Path == a.Path }
		i := slices.IndexFunc(s.Worktrees, at)
		if i < 0 {
			continue // an earlier try could not make it
		}
		w := s.Worktrees[i]
		if _, err := os.Lstat(w.Path); err != nil || !w.Made {
			warning, err := r.makeAgain(env, s.Dir, &w, a)
			if err != nil {
				warning = fmt.Sprintf("The worktree %s is not back. It was on the branch %q at the commit %s: %v", a.Path, a.Branch, cmp.Or(a.Commit, "(unknown)"), err)
			}
			if warning != "" {
				warnings = append(warnings, warning)
			}
			failed := err != nil
			if err := r.change(id, func(s *session) {
				if failed {
					s.Worktrees = slices.DeleteFunc(slices.Clone(s.Worktrees), at)
				} else {
					s.Worktrees = replaced(s.Worktrees, slices.IndexFunc(s.Worktrees, at), func(now *worktree) { *now = w })
				}
			}); err != nil {
				return nil, err
			}
			if failed {
				continue
			}
		}
		if !w.SetUp {
			if err := r.setUp(context.Background(), env, id, w); err != nil {
				warnings = append(warnings, fmt.Sprintf("The worktree %s is there, but it is not set up: %v", w.Path, err))
			}
		}
	}
	if err := r.change(id, func(s *session) { s.Archive = nil }); err != nil {
		return nil, err
	}
	logError(os.RemoveAll(r.archiveFolder(id)))
	return warnings, nil
}

// makeAgain makes a worktree at its branch, or else at the commit that it had.
func (r *Runner) makeAgain(env []string, dir string, w *worktree, a archivedWorktree) (warning string, err error) {
	if a.Commit == "" {
		return "", errors.New("it was not there when the session was archived")
	}
	ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
	defer cancel()
	g := gitIn{ctx, env, w.Checkout}
	unlock, err := r.lockRepo(ctx, w.Checkout)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := removeWorktree(env, *w); err != nil {
		return "", err
	}
	if err := g.getCommit(a.Commit); err != nil {
		return "", err
	}
	start := startPoint{[]string{"--detach"}, a.Commit}
	if a.Branch != "" {
		if start, err = g.startPoint(a.Branch, a.Commit); err != nil { // such as without a network
			start = startPoint{[]string{"--no-track", "-b", a.Branch}, a.Commit}
		}
	}
	err = g.addWorktree(dir, w.Path, start)
	if err != nil && a.Branch != "" {
		// Another worktree can have the branch by now.
		warning = fmt.Sprintf("The worktree %s is back at the commit %s, and not on its branch %s: %v", w.Path, a.Commit, a.Branch, err)
		logError(removeWorktree(env, *w))
		start = startPoint{[]string{"--detach"}, a.Commit}
		err = g.addWorktree(dir, w.Path, start)
	}
	if err != nil {
		logError(removeWorktree(env, *w))
		return "", err
	}
	w.Made = true
	w.OwnBranch = w.OwnBranch || start.newBranch() && a.Branch == w.Branch
	return warning, nil
}

// getCommit fetches a commit, unless the repo has it.
func (g gitIn) getCommit(commit string) error {
	has := func() bool {
		_, err := g.run("cat-file", "-e", commit+"^{commit}")
		return err == nil
	}
	if has() {
		return nil
	}
	remotes, err := g.run("remote")
	if err != nil {
		return err
	}
	var errs []error
	for remote := range strings.FieldsSeq(remotes) {
		// The commit can be on no branch any more, and some servers then give it only by its name.
		for _, what := range [][]string{nil, {commit}} {
			_, err := g.run(slices.Concat([]string{"fetch", "--quiet", remote}, what)...)
			if has() {
				return nil
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(append([]error{errors.New("neither the repo nor a remote has this commit any more")}, errs...)...)
}

// archivedSessions returns the archived sessions, newest first.
func (r *Runner) archivedSessions() []archivedEntry {
	r.mu.Lock()
	entries := []archivedEntry{}
	for _, s := range r.sessions {
		if s.archived() {
			e := archivedEntry{ID: s.ID, Folder: s.Folder, Created: s.Created, Archived: s.Archive.Time, StartedBy: s.StartedBy, Worktrees: []worktreeRef{}}
			for _, w := range s.Archive.Worktrees {
				e.Worktrees = append(e.Worktrees, worktreeRef{w.Checkout, w.Branch, w.Commit})
			}
			entries = append(entries, e)
		}
	}
	r.mu.Unlock()
	for i := range entries {
		h, _ := r.readHost(entries[i].ID)
		entries[i].Title = h.Title
	}
	slices.SortFunc(entries, func(a, b archivedEntry) int {
		return cmp.Or(b.Archived.Compare(a.Archived), strings.Compare(a.ID, b.ID))
	})
	return entries
}

// archivedEntry is an archived session as the apps see it.
type archivedEntry struct {
	ID        string        `json:"id"`
	Folder    string        `json:"folder"`
	Title     *string       `json:"title"`
	Created   time.Time     `json:"created"`
	Archived  time.Time     `json:"archived"`
	StartedBy *ref          `json:"startedBy"`
	Worktrees []worktreeRef `json:"worktrees"`
}

type worktreeRef struct {
	Checkout string `json:"checkout"`
	Branch   string `json:"branch"`
	Commit   string `json:"commit"`
}

// inspector looks for work that archiving a session would lose.
// It asks each remote only once.
type inspector struct {
	r        *Runner
	env      []string
	remotes  map[string]remoteState // by the repo's main checkout, or by the folder of a submodule
	warnings []string
}

// remoteState is what the remotes of a repo have.
type remoteState struct {
	asked   bool   // false if one of them did not answer
	commits string // the commits of all their refs, as input for git rev-list that excludes them
}

// all returns how to make each worktree of the session again, and what would be lost.
func (i *inspector) all(s session) (found []archivedWorktree, lost lostWorkError) {
	ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
	defer cancel()
	for _, w := range s.Worktrees {
		a := archivedWorktree{Checkout: w.Checkout, Path: w.Path, Branch: w.Branch}
		there := w.Made
		if _, err := os.Lstat(w.Path); errors.Is(err, os.ErrNotExist) {
			there = false
		}
		if s.Archive != nil {
			if at := slices.IndexFunc(s.Archive.Worktrees, func(a archivedWorktree) bool { return a.Path == w.Path }); at >= 0 {
				old := s.Archive.Worktrees[at]
				if !there {
					a = old // an earlier try has removed it
				}
				a.TornDown = old.TornDown && (!there || s.Archive.Step != stepSetup)
			}
		}
		if there {
			if l := i.worktree(ctx, w, &a); l.Problem != "" || len(l.Changes)+len(l.Commits) > 0 {
				lost = append(lost, l)
			}
		}
		found = append(found, a)
	}
	return found, lost
}

func (i *inspector) worktree(ctx context.Context, w worktree, a *archivedWorktree) lostWork {
	l := lostWork{Path: w.Path, Changes: []string{}, Commits: []string{}}
	g := gitIn{ctx, i.env, w.Path}
	err := func() error {
		// Without its file .git, Git would take a repo in a folder above for it.
		top, err := g.run("rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		path, err := filepath.EvalSymlinks(w.Path)
		if err != nil {
			return err
		}
		if top = strings.TrimSuffix(top, "\n"); top != path {
			return fmt.Errorf("it is not a worktree any more, but a folder in %s", top)
		}
		commit, err := g.run("rev-parse", "--verify", "HEAD")
		if err != nil {
			return err
		}
		a.Commit = strings.TrimSpace(commit)
		branch, err := g.run("symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil && !exitedWith(err, 1) { // 1: it is on no branch
			return err
		}
		a.Branch = strings.TrimSpace(branch)
		if a.Remote, err = g.remoteURL(); err != nil {
			return err
		}
		status, err := g.run("status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
		if err != nil {
			return err
		}
		l.Changes = firstLost(strings.FieldsFunc(status, func(c rune) bool { return c == 0 }))
		commits, asked, err := i.unpushed(g, w.Checkout, "HEAD")
		if err != nil {
			return err
		}
		a.Pushed = asked && len(commits) == 0

		// The repos of the submodules go with the worktree, so their other branches count too.
		submodules := ""
		if _, err := os.Stat(filepath.Join(w.Path, ".gitmodules")); err == nil {
			if submodules, err = g.run("submodule", "foreach", "--quiet", "--recursive", `printf '%s\0' "$PWD"`); err != nil {
				return err
			}
		}
		for folder := range strings.SplitSeq(strings.TrimSuffix(submodules, "\x00"), "\x00") {
			if folder == "" {
				continue
			}
			sub, _, err := i.unpushed(gitIn{ctx, i.env, folder}, folder, "HEAD", "--branches")
			if err != nil {
				return err
			}
			for _, c := range sub {
				commits = append(commits, fmt.Sprintf("%s: %s", filepath.Base(folder), c))
			}
		}
		l.Commits = firstLost(commits)
		return nil
	}()
	if err != nil {
		l.Problem = err.Error()
	}
	return l
}

// firstLost leaves out what is too much for an answer, and says so.
func firstLost(list []string) []string {
	if len(list) > maxLost {
		return append(slices.Clone(list[:maxLost]), fmt.Sprintf("and %d more", len(list)-maxLost))
	}
	return append([]string{}, list...)
}

// unpushed returns the commits of these revisions that no remote has, and whether all remotes have answered.
func (i *inspector) unpushed(g gitIn, repo string, revisions ...string) (commits []string, asked bool, err error) {
	state, ok := i.remotes[repo]
	if !ok {
		if state, err = i.askRemotes(g, repo); err != nil {
			return nil, false, err
		}
		i.remotes[repo] = state
	}
	args := slices.Concat([]string{"rev-list", "--no-commit-header", "--format=%h %s", "--ignore-missing"}, revisions)
	if state.asked {
		// A commit that the repo does not have is no ancestor of one that it has, since the fetch got all branches.
		args = append(args, "--stdin")
	} else {
		args = append(args, "--not", "--remotes")
	}
	out, err := g.runWith(state.commits, args...)
	if err != nil {
		return nil, false, err
	}
	return strings.FieldsFunc(out, func(c rune) bool { return c == '\n' }), state.asked, nil
}

// askRemotes fetches, and asks each remote which commits it has now.
// The repo's own refs of a remote can name a branch that somebody has deleted there.
func (i *inspector) askRemotes(g gitIn, repo string) (remoteState, error) {
	unlock, err := i.r.lockRepo(g.ctx, repo)
	if err != nil {
		return remoteState{}, err
	}
	defer unlock()
	remotes, err := g.run("remote")
	if err != nil {
		return remoteState{}, err
	}
	var b strings.Builder
	for remote := range strings.FieldsSeq(remotes) {
		refs := ""
		_, err := g.run("fetch", "--quiet", remote)
		if err == nil {
			refs, err = g.run("ls-remote", "--quiet", remote)
		}
		if err != nil {
			i.warnings = append(i.warnings, fmt.Sprintf("The runner could not ask the remote %s of %s, and took what it was last known to have: %v", remote, repo, err))
			return remoteState{}, nil
		}
		for line := range strings.Lines(refs) {
			commit, _, _ := strings.Cut(line, "\t")
			b.WriteString("^" + commit + "\n")
		}
	}
	return remoteState{asked: true, commits: b.String()}, nil
}

// remoteURL returns the address of the repo's remote, without a password or a token.
// It is empty if the repo has none, or several without an origin.
func (g gitIn) remoteURL() (string, error) {
	out, err := g.run("remote")
	if err != nil {
		return "", err
	}
	remotes := strings.Fields(out)
	if len(remotes) == 0 || len(remotes) > 1 && !slices.Contains(remotes, "origin") {
		return "", nil
	}
	name := remotes[0]
	if slices.Contains(remotes, "origin") {
		name = "origin"
	}
	address, err := g.run("remote", "get-url", name)
	if err != nil {
		return "", err
	}
	address = strings.TrimSpace(address)
	if u, err := url.Parse(address); err == nil && u.User != nil {
		if u.Scheme == "ssh" {
			u.User = url.User(u.User.Username())
		} else {
			u.User = nil // a token can be in place of the name
		}
		return u.String(), nil
	}
	return address, nil
}

// copyTree copies a file, or a folder with all files in it, and returns their paths inside it.
// It is done once the disk has them, since the originals may be deleted next.
// If there is nothing at the path, it copies nothing.
func copyTree(from, to string) (copied []string, err error) {
	err = filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) && path == from {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		name, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		copied = append(copied, name)
		return copySynced(path, filepath.Join(to, name))
	})
	return copied, err
}

// copySynced copies a file in one step. It refuses to replace one with another content.
func copySynced(from, to string) error {
	if old, err := os.ReadFile(to); err == nil {
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if !bytes.Equal(old, b) {
			return fmt.Errorf("another file is at %s", to)
		}
		return nil // an earlier try has copied it
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(to), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name()) // fails once the file has its name
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), to)
}
