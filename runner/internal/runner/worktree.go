package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// gitTimeout ends the work with Git of create_worktree, and of each step of archiving and restoring.
const gitTimeout = 5 * time.Minute

var errGitTimeout = fmt.Errorf("Git took longer than %s", gitTimeout)

// worktree is a Git worktree that the runner made for a session.
type worktree struct {
	Checkout string `json:"checkout"` // the repo's main checkout
	Branch   string `json:"branch"`   // the one that it was made for
	Path     string `json:"path"`
	Made     bool   `json:"made"`  // false if the runner ended while it made the worktree: nobody has worked in it
	SetUp    bool   `json:"setUp"` // the script setup has succeeded, or there was none
	// The runner made the branch for this worktree, so archiving may delete it.
	OwnBranch bool `json:"ownBranch,omitempty"`
}

// listedWorktree is a worktree as the apps see it.
type listedWorktree struct {
	Checkout string `json:"checkout"`
	Path     string `json:"path"`
	Branch   string `json:"branch"` // the one that it is on now, or empty if it is on none
}

func (s session) listedWorktrees() []listedWorktree {
	list := []listedWorktree{}
	for _, w := range s.Worktrees {
		if branch, err := w.branchNow(); err == nil && w.Made {
			list = append(list, listedWorktree{w.Checkout, w.Path, branch})
		}
	}
	return list
}

// branchNow reads Git's own files, since the list is made anew each second, which is too often to run git.
func (w worktree) branchNow() (string, error) {
	b, err := os.ReadFile(filepath.Join(w.Path, ".git"))
	if err != nil {
		return "", err
	}
	folder := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir: "))
	if !filepath.IsAbs(folder) { // with Git's setting worktree.useRelativePaths
		folder = filepath.Join(w.Path, folder)
	}
	head, err := os.ReadFile(filepath.Join(folder, "HEAD"))
	if err != nil {
		return "", err
	}
	branch, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: refs/heads/")
	if !ok { // a commit
		return "", nil
	}
	if branch == ".invalid" { // the repo has Git's format reftable, which keeps the branch elsewhere
		return w.Branch, nil
	}
	return branch, nil
}

// worktreeCreation is a create_worktree that runs.
type worktreeCreation struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// createWorktree makes a worktree of a repo for a session, and runs the script setup in it.
// A repeat takes up what is missing.
func (r *Runner) createWorktree(q request) (any, error) {
	if !validID.MatchString(q.Session) || q.Repo == "" || q.Branch == "" {
		return nil, errors.New("create_worktree needs a session, a repo and a branch")
	}
	repo, err := absFolder(q.Repo)
	if err != nil {
		return nil, err
	}
	if err := checkFolder(repo); err != nil {
		return nil, err
	}
	// Not the lock of the session's other operations, since a script can take minutes.
	defer r.lock(q.Session + "/worktrees")()
	ctx, done, err := r.startWorktreeCreation(q.Session)
	if err != nil {
		return nil, err
	}
	defer done()
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	w, err := r.ensureWorktree(ctx, env, q.Session, repo, q.Branch, q.Base)
	if err != nil {
		return nil, err
	}
	output := ""
	if !w.SetUp {
		if output, err = r.setUp(ctx, env, q.Session, w); err != nil {
			return nil, fmt.Errorf("the worktree %s is there, but it is not set up: %w", w.Path, err)
		}
	}
	return map[string]any{"path": w.Path, "output": output}, nil
}

// startWorktreeCreation lets close and remove end what follows, until done is called.
func (r *Runner) startWorktreeCreation(id string) (ctx context.Context, done func(), err error) {
	defer r.lock(id)()
	s, ok := r.get(id)
	if !ok {
		return nil, nil, errNoSession
	}
	if !s.Open {
		return nil, nil, errClosed
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	m := &worktreeCreation{cancel, make(chan struct{})}
	r.mu.Lock()
	r.creating[id] = m
	r.mu.Unlock()
	return ctx, func() {
		r.mu.Lock()
		delete(r.creating, id)
		r.mu.Unlock()
		cancel(nil)
		close(m.done)
	}, nil
}

// stopWorktreeCreation ends the session's create_worktree, and a script that an earlier runner left behind.
// The caller holds the session's lock, so no other one starts.
func (r *Runner) stopWorktreeCreation(id string) error {
	r.mu.Lock()
	m := r.creating[id]
	r.mu.Unlock()
	if m != nil {
		m.cancel(errors.New("the session was closed or removed"))
		<-m.done
	}
	return r.stopScope(scriptScope(id))
}

// lockRepo lets one session at a time fetch into a repo and add a worktree: Git would refuse the second one.
func (r *Runner) lockRepo(ctx context.Context, checkout string) (unlock func(), err error) {
	m, _ := r.repos.LoadOrStore(checkout, make(chan struct{}, 1))
	held := m.(chan struct{})
	select {
	case held <- struct{}{}:
		return func() { <-held }, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// gitIn runs git in a folder, with the environment of the login shell.
type gitIn struct {
	ctx    context.Context
	env    []string
	folder string
}

func (g gitIn) run(args ...string) (string, error) { return g.runWith("", args...) }

func (g gitIn) runWith(stdin string, args ...string) (string, error) {
	// The program env finds git in the PATH of that environment, and not in the runner's.
	cmd := exec.CommandContext(g.ctx, "env", append([]string{"git", "-C", g.folder}, args...)...)
	cmd.Env = append(slices.Clone(g.env), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}                                 // no terminal that it could ask for a password
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) } // also the programs that git runs
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	if g.ctx.Err() != nil {
		return "", context.Cause(g.ctx)
	}
	if err != nil {
		return "", fmt.Errorf("git %s failed: %w\n%s", args[0], err, tail(stderr.Bytes()))
	}
	return stdout.String(), nil
}

// exitedWith says whether git ended with this code, which for some commands is an answer and not a failure.
func exitedWith(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

func (g gitIn) hasRef(ref string) (bool, error) {
	_, err := g.run("show-ref", "--verify", "--quiet", ref)
	if exitedWith(err, 1) {
		return false, nil
	}
	return err == nil, err
}

// mainCheckout returns the repo's main checkout, also for a folder inside it or in another worktree.
func mainCheckout(g gitIn) (string, error) {
	list, err := g.run("worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	// The first one is the main one. For a submodule, it is the folder with Git's own files.
	first, _, _ := strings.Cut(list, "\x00")
	g.folder = strings.TrimPrefix(first, "worktree ")
	top, err := g.run("rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("the repo has no main checkout: %w", err)
	}
	return strings.TrimSuffix(top, "\n"), nil
}

// ensureWorktree returns the session's worktree for the branch, and makes it if it is not there.
func (r *Runner) ensureWorktree(ctx context.Context, env []string, id, repo, branch, base string) (worktree, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, gitTimeout, errGitTimeout)
	defer cancel()
	g := gitIn{ctx, env, repo}
	checkout, err := mainCheckout(g)
	if err != nil {
		return worktree{}, err
	}
	g.folder = checkout
	s, _ := r.get(id)
	this := func(w worktree) bool { return w.Checkout == checkout && w.Branch == branch }
	w := worktree{Checkout: checkout, Branch: branch}
	i := slices.IndexFunc(s.Worktrees, this)
	if i >= 0 {
		w = s.Worktrees[i]
		if _, err := os.Lstat(w.Path); err == nil && w.Made {
			return w, nil
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return worktree{}, err
		}
		w.Made, w.SetUp = false, false // the runner ended before it was made, or somebody deleted it
	}

	unlock, err := r.lockRepo(ctx, checkout)
	if err != nil {
		return worktree{}, err
	}
	defer unlock()
	if i >= 0 {
		logError(removeWorktree(env, w))
	}
	start, err := g.startPoint(branch, base)
	if err != nil {
		return worktree{}, err
	}
	w.OwnBranch = w.OwnBranch || start.newBranch()
	if s.Dir == "" {
		s.Dir = filepath.Join(filepath.Dir(checkout), ".sessions", id)
	}
	if i < 0 {
		if w.Path, err = s.freePath(filepath.Base(checkout)); err != nil {
			return worktree{}, err
		}
	}
	// Written down first: if the runner ends now, the next try knows that it can delete the folder.
	save := func() error {
		return r.change(id, func(now *session) {
			now.Dir = s.Dir
			now.Worktrees = slices.Clone(now.Worktrees)
			if i := slices.IndexFunc(now.Worktrees, this); i >= 0 {
				now.Worktrees[i] = w
			} else {
				now.Worktrees = append(now.Worktrees, w)
			}
		})
	}
	if err := save(); err != nil {
		return worktree{}, err
	}
	err = func() error {
		if err := g.addWorktree(s.Dir, w.Path, start); err != nil {
			return err
		}
		w.Made = true
		return save()
	}()
	if err != nil {
		logError(removeWorktree(env, w))
		return worktree{}, errors.Join(err, r.dropWorktree(id, this))
	}
	return w, nil
}

// addWorktree makes a worktree in the folder dir of a session, with the ignored files that .worktreeinclude names.
func (g gitIn) addWorktree(dir, path string, start startPoint) error {
	if err := os.MkdirAll(filepath.Join(dir, "scratch"), 0o755); err != nil {
		return err
	}
	if _, err := g.run(slices.Concat([]string{"worktree", "add"}, start.options, []string{path, start.commit})...); err != nil {
		return err
	}
	if err := g.copyIncluded(path); err != nil {
		return fmt.Errorf("could not copy the files that .worktreeinclude names: %w", err)
	}
	return nil
}

// freePath returns the folder for a worktree of the repo with this name, which ends in -2, -3 and so on if others are taken.
// A session can have two branches of a repo, and two repos can have the same name.
// The folder of a worktree that somebody deleted stays taken, since a repeat makes it again.
func (s session) freePath(repo string) (string, error) {
	path := filepath.Join(s.Dir, "worktrees", repo)
	free := path
	for n := 2; ; n++ {
		if !slices.ContainsFunc(s.Worktrees, func(w worktree) bool { return w.Path == free }) {
			if _, err := os.Lstat(free); errors.Is(err, os.ErrNotExist) {
				return free, nil
			} else if err != nil {
				return "", err
			}
		}
		free = fmt.Sprintf("%s-%d", path, n)
	}
}

// removeWorktree deletes a worktree, with all changes in it.
func removeWorktree(env []string, w worktree) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout) // also if the session was closed
	defer cancel()
	// Forced twice, it also removes one that Git was still making. It fails if Git had not begun.
	gitIn{ctx, env, w.Checkout}.run("worktree", "remove", "--force", "--force", w.Path)
	return removeAll(w.Path)
}

// removeAll deletes a folder, also if it has folders that nobody may write in, such as those of Go's module cache.
func removeAll(path string) error {
	if os.RemoveAll(path) == nil {
		return nil
	}
	filepath.WalkDir(path, func(path string, d fs.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

func logError(err error) {
	if err != nil {
		log.Print(err)
	}
}

// dropWorktree forgets a worktree that could not be made.
// If the session has no other one, the next one decides again where the session's folder is.
func (r *Runner) dropWorktree(id string, this func(worktree) bool) error {
	return r.change(id, func(s *session) {
		s.Worktrees = slices.DeleteFunc(slices.Clone(s.Worktrees), this)
		if len(s.Worktrees) > 0 {
			return
		}
		// These delete only empty folders.
		os.Remove(filepath.Join(s.Dir, "worktrees"))
		os.Remove(filepath.Join(s.Dir, "scratch"))
		if err := os.Remove(s.Dir); err == nil || errors.Is(err, os.ErrNotExist) {
			s.Dir = ""
		}
	})
}

// startPoint is what `git worktree add` gets beside the path.
type startPoint struct {
	options []string
	commit  string
}

func (p startPoint) newBranch() bool { return slices.Contains(p.options, "-b") }

// startPoint finds out where the branch is, or where a new one starts.
func (g gitIn) startPoint(branch, base string) (startPoint, error) {
	if _, err := g.run("check-ref-format", "refs/heads/"+branch); err != nil || strings.HasPrefix(branch, "-") {
		if g.ctx.Err() != nil {
			return startPoint{}, err
		}
		return startPoint{}, fmt.Errorf("%q is not a valid name of a branch", branch)
	}
	// If another worktree has the branch, Git refuses to add one, and says where it is.
	if ok, err := g.hasRef("refs/heads/" + branch); ok || err != nil {
		return startPoint{commit: branch}, err
	}
	remote, err := g.remote()
	if err != nil {
		return startPoint{}, err
	}
	if remote != "" {
		if _, err := g.run("fetch", "--quiet", remote); err != nil {
			return startPoint{}, err
		}
		ref := "refs/remotes/" + remote + "/" + branch
		if ok, err := g.hasRef(ref); ok || err != nil {
			return startPoint{[]string{"--track", "-b", branch}, ref}, err
		}
	}
	if base == "" {
		if base, err = g.defaultBranch(remote); err != nil {
			return startPoint{}, err
		}
	}
	commit, err := g.run("rev-parse", "--verify", "--quiet", "--end-of-options", base+"^{commit}")
	if exitedWith(err, 1) {
		return startPoint{}, fmt.Errorf("the repo has no commit or branch %q to start from", base)
	}
	return startPoint{[]string{"--no-track", "-b", branch}, strings.TrimSpace(commit)}, err
}

// remote returns origin or the only remote, and nothing if there is none.
func (g gitIn) remote() (string, error) {
	out, err := g.run("remote")
	if err != nil {
		return "", err
	}
	remotes := strings.Fields(out)
	switch {
	case slices.Contains(remotes, "origin"):
		return "origin", nil
	case len(remotes) == 1:
		return remotes[0], nil
	case len(remotes) == 0:
		return "", nil
	}
	return "", errors.New("the repo has several remotes, and none of them is called origin")
}

// defaultBranch returns the ref of the remote's default branch.
// A repo without a remote has none, and a new branch then starts where its main checkout is.
func (g gitIn) defaultBranch(remote string) (string, error) {
	if remote == "" {
		return "HEAD", nil
	}
	// The repo's own refs/remotes/<remote>/HEAD can be missing or old.
	out, err := g.run("ls-remote", "--symref", remote, "HEAD")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		ref, ok := strings.CutPrefix(strings.TrimSpace(line), "ref: refs/heads/")
		if ref, _, _ = strings.Cut(ref, "\t"); ok {
			return "refs/remotes/" + remote + "/" + ref, nil
		}
	}
	return "", fmt.Errorf("the remote %s has no default branch: name a base", remote)
}

// copyIncluded copies the files that .worktreeinclude in the main checkout names and Git ignores.
// The file has the syntax of .gitignore.
func (g gitIn) copyIncluded(to string) error {
	include := filepath.Join(g.folder, ".worktreeinclude")
	if _, err := os.Stat(include); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	named, err := g.run("ls-files", "-z", "--others", "--ignored", "--exclude-from="+include)
	if err != nil || named == "" {
		return err
	}
	ignored, err := g.runWith(named, "check-ignore", "-z", "--stdin")
	if exitedWith(err, 1) { // none
		return nil
	}
	if err != nil {
		return err
	}
	// A root keeps a symlink in the branch from leading out of the worktree.
	target, err := os.OpenRoot(to)
	if err != nil {
		return err
	}
	defer target.Close()
	for path := range strings.SplitSeq(strings.TrimSuffix(ignored, "\x00"), "\x00") {
		if g.ctx.Err() != nil {
			return context.Cause(g.ctx)
		}
		// The branch can have a file of its own there, and another program can delete one meanwhile.
		err := copyFile(target, filepath.Join(g.folder, path), path)
		if err != nil && !errors.Is(err, fs.ErrExist) && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func copyFile(to *os.Root, from, path string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if err := to.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		link, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return to.Symlink(link, path)
	}
	if !info.Mode().IsRegular() {
		return nil // a socket, or a repo inside this one
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := to.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// setUp runs the script setup for a worktree, if there is one, and keeps the variables that it writes.
// It returns the end of the script's output.
func (r *Runner) setUp(ctx context.Context, env []string, id string, w worktree) (output string, err error) {
	// From the main checkout, so that an agent's unfinished change to the script does not run.
	path, err := findScript(w.Checkout, "setup")
	if err != nil {
		return "", err
	}
	var variables map[string]string
	if path != "" {
		s, _ := r.get(id)
		file := filepath.Join(r.StateDir, "setup", id+".env")
		if err := writeFile(file, nil); err != nil {
			return "", err
		}
		defer os.Remove(file)
		env = append(scriptEnv(env, s, w), "HYPERSPANNER_ENV_FILE="+file)
		if err := r.runScript(ctx, id, path, w.Path, env); err != nil {
			return "", err
		}
		output = fileTail(r.scriptOutput(id, path))
		b, err := os.ReadFile(file)
		if err == nil {
			variables, err = parseVariables(b)
		}
		if err != nil {
			return "", fmt.Errorf("the script %s failed: %w", path, err)
		}
	}
	return output, r.change(id, func(s *session) {
		s.Worktrees = slices.Clone(s.Worktrees)
		for i := range s.Worktrees {
			if s.Worktrees[i].Path == w.Path {
				s.Worktrees[i].SetUp = true
			}
		}
		all := map[string]string{}
		maps.Copy(all, s.Variables)
		maps.Copy(all, variables)
		s.Variables = all
	})
}

// scriptEnv adds the variables that each script for a worktree gets.
func scriptEnv(env []string, s session, w worktree) []string {
	return append(slices.Clone(env),
		"HYPERSPANNER_SESSION_ID="+s.ID,
		"HYPERSPANNER_SESSION_DIR="+s.Dir,
		"HYPERSPANNER_CHECKOUT="+w.Checkout,
		"HYPERSPANNER_WORKTREE="+w.Path,
		"HYPERSPANNER_BRANCH="+w.Branch)
}
