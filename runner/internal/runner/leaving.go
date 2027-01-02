package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// A project leaves this machine in these steps, each of which the server asks for (server/docs/protocol.md, "Taking a project off its machine"):
// the runner looks for what would be lost, ends the project's sessions and terminals and runs teardown, looks again, and deletes the project's folder.

var errLeaving = errors.New("the project of this folder leaves the machine now, so nothing new starts there")

// projectLoss is what the end of a project's folder would lose.
type projectLoss struct {
	losses
	Unchecked string `json:"unchecked"` // why the runner could not look, or empty
}

// leave takes the step that the server asks for.
func (s *setup) leave(ctx context.Context, j job) {
	l := j.project.Leaving
	s.runs(j.path, l.Step)
	dir, err := projectDir(j.project.Name)
	var loss *projectLoss
	if err == nil && l.Step == wire.LeavingTeardown {
		err = s.tearDown(ctx, j, dir)
	}
	if err == nil && l.Step == wire.LeavingDeletes {
		err = s.r.deleteProject(dir, l.Skip)
	} else if err == nil {
		loss = s.r.projectLoss(dir)
	}
	if ctx.Err() != nil {
		return
	}
	if err == nil && l.Step == wire.LeavingDeletes {
		delete(s.kept, j.path)
		logError(s.save())
	}
	s.leftWith(j, loss, err)
}

// leftWith has the server told how the step has ended.
func (s *setup) leftWith(j job, loss *projectLoss, err error) {
	l := j.project.Leaving
	left := &wire.Left{ID: l.ID, Step: l.Step}
	if loss != nil {
		if left.Loss, err = json.Marshal(loss); err != nil {
			panic(err) // the runner makes it itself
		}
	}
	if err != nil {
		log.Printf("%s: could not leave the machine in the step %s", j.path, l.Step) // without the output, which can have a secret
		left.Error = wire.ErrorText(err)
	}
	s.left[j.path] = left
}

// tearDown ends the sessions and the terminals of a project, and runs its script teardown.
func (s *setup) tearDown(ctx context.Context, j job, dir string) error {
	for _, session := range s.r.sessionsOf(dir) {
		if err := s.r.close(session.ID); err != nil && !errors.Is(err, errNoSession) {
			return err
		}
	}
	if err := s.r.closeTerminalsOf(dir); err != nil {
		return err
	}
	if !s.tearsDown(j) {
		return nil
	}
	// If the project stays after all, setup has to run again.
	err := s.change(j.path, func(k *keptSetup) { *k = keptSetup{Asked: k.Asked} })
	if err == nil {
		s.runs(j.path, wire.StepTeardown)
		err = s.script(ctx, j, wire.StepTeardown)
	}
	if err == nil && ctx.Err() == nil {
		err = s.change(j.path, func(k *keptSetup) { k.TornDown = true })
	}
	return err
}

// realPath is the path without symbolic links, if there is something.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// uses says whether the session works in the folder, or has a worktree there or of a repo there.
func (s session) uses(folder string) bool {
	paths := []string{s.Folder, s.Dir}
	for _, w := range s.Worktrees {
		paths = append(paths, w.Checkout, w.Path)
	}
	return inFolder(folder, paths...)
}

func inFolder(folder string, paths ...string) bool {
	real := realPath(folder)
	return slices.ContainsFunc(paths, func(path string) bool {
		return within(folder, path) || within(real, path) || within(real, realPath(path))
	})
}

// sessionsOf returns the sessions that use the folder and are not archived.
func (r *Runner) sessionsOf(folder string) []session {
	return slices.DeleteFunc(r.allSessions(), func(s session) bool { return s.archived() || !s.uses(folder) })
}

// checkStays refuses to start something for a folder, whose project is about to be deleted.
func (p *projects) checkStays(uses func(folder string) bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, project := range p.list.Projects {
		if l := project.Leaving; !l.Active() || l.Step == wire.LeavingLooks {
			continue
		}
		dir, err := projectDir(project.Name)
		if err != nil {
			return err
		}
		if uses(dir) {
			return errLeaving
		}
	}
	return nil
}

// projectLoss looks for what would be lost with the folder of a project, and changes nothing.
func (r *Runner) projectLoss(dir string) *projectLoss {
	loss := &projectLoss{losses: losses{[]lostSession{}, []lostRepo{}}}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return loss
	}
	env, err := loginEnv()
	if err != nil {
		loss.Unchecked = wire.ErrorText(err)
		return loss
	}
	top := realPath(dir)
	look := &inspector{r: r, env: env, remotes: map[string]remoteState{}, home: top}
	// A session can also have a worktree of another repo, which stays.
	_, lost, repos := look.lossIn(r.sessionsOf(dir), func(string) bool { return false }, func(repo, path string) bool {
		return within(top, repo) || within(top, path)
	})
	loss.losses = lost
	beside, err := looseFiles(top, repos)
	if work := (lostWork{Path: top, Changes: firstLost(beside), Commits: []string{}, Rest: restOf(beside)}); err != nil {
		work.Problem = err.Error()
		loss.Repos = append(loss.Repos, lostRepo{work, []string{}})
	} else if work.any() {
		loss.Repos = append(loss.Repos, lostRepo{work, []string{}})
	}
	return loss
}

// looseFiles names what is in a project's folder beside the repos, as Git would name new files.
func looseFiles(top string, repos []string) (loose []string, err error) {
	repos = slices.DeleteFunc(slices.Clone(repos), func(repo string) bool { return !within(top, repo) })
	var look func(folder string) error
	look = func(folder string) error {
		entries, err := os.ReadDir(folder)
		for _, e := range entries {
			path := filepath.Join(folder, e.Name())
			name, _ := filepath.Rel(top, path)
			switch {
			// The folder .sessions has the worktrees of sessions.
			case name == ".sessions" || slices.ContainsFunc(repos, func(repo string) bool { return within(repo, path) }):
			case slices.ContainsFunc(repos, func(repo string) bool { return within(path, repo) }):
				err = errors.Join(err, look(path))
			case e.IsDir():
				if !isEmpty(path) {
					loose = append(loose, "?? "+name+"/")
				}
			default:
				loose = append(loose, "?? "+name)
			}
		}
		return err
	}
	err = look(top)
	return loose, err
}

// isEmpty says whether there is no file in a folder, nor in those below.
func isEmpty(folder string) bool {
	return filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			return fs.ErrExist
		}
		return err
	}) == nil
}

// deleteProject deletes a project's folder. Its sessions stay in the list, without their worktrees there.
func (r *Runner) deleteProject(dir string, skip bool) error {
	if err := r.closeTerminalsOf(dir); err != nil { // one that was starting as the sessions ended
		return err
	}
	for _, s := range r.sessionsOf(dir) {
		if err := r.leaveFolder(s.ID, dir, skip); err != nil {
			return fmt.Errorf("the session %q (%s) could not leave the folder: %w", r.title(s.ID), s.ID, err)
		}
	}
	return removeAll(dir)
}

// leaveFolder takes back a session's worktrees that go with the folder, as archiving does.
func (r *Runner) leaveFolder(id, dir string, skip bool) error {
	env, err := loginEnv()
	if err != nil {
		return err
	}
	defer r.lock(id + "/worktrees")() // in the same order as createWorktree
	defer r.lock(id)()
	for {
		s, _ := r.get(id)
		i := slices.IndexFunc(s.Worktrees, func(w worktree) bool { return inFolder(dir, w.Checkout, w.Path) })
		if i < 0 {
			return nil
		}
		if !skip {
			if err := r.runTeardown(s, env, i); err != nil {
				return err
			}
		}
		if err := r.forgetWorktree(env, s, i); err != nil {
			return err
		}
	}
}

func (r *Runner) forgetWorktree(env []string, s session, i int) error {
	w := s.Worktrees[i]
	ctx, cancel := context.WithTimeoutCause(context.Background(), gitTimeout, errGitTimeout)
	defer cancel()
	unlock, err := r.lockRepo(ctx, w.Checkout)
	if err != nil {
		return err
	}
	defer unlock()
	if err := removeWorktree(env, w); err != nil {
		return err
	}
	return r.change(s.ID, func(s *session) {
		s.Worktrees = slices.DeleteFunc(slices.Clone(s.Worktrees), func(now worktree) bool { return now.Path == w.Path })
	})
}
