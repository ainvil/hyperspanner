package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A terminal runs in a process of its own (terminalprocess.go), and the runner starts it, lists it and passes records to it.

// typingLasts is how long a key counts as something that needs the machine. The server starts to count its time after that.
const typingLasts = 5 * time.Second

var (
	errBadTerminalID = errors.New("a terminal's ID has 1 to 40 letters, digits, - and _")
	errNoTerminal    = errors.New("this terminal is not there any more")
)

// terminalScope stands for the session's ID in the name of the scope of a terminal.
func terminalScope(id string) string { return id + ".terminal" }

// userShell returns the person's login shell.
func userShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	return "/bin/sh"
}

// readTerminal returns what a terminal's process has written down, and whether that process runs.
func (r *Runner) readTerminal(id string) (t terminalFile, running bool) {
	b, err := os.ReadFile(terminalPath(r.StateDir, id))
	if err != nil || json.Unmarshal(b, &t) != nil {
		return terminalFile{}, false
	}
	return t, r.inScope(t.Pid, terminalScope(id))
}

// terminals returns those that run, oldest first.
// If the process of one was killed or the machine was off, the runner deletes what is left of it.
func (r *Runner) terminals() []terminalFile {
	paths, err := filepath.Glob(terminalPath(r.StateDir, "*"))
	if err != nil {
		panic(err) // the pattern is wrong
	}
	running := []terminalFile{}
	for _, path := range paths {
		id := strings.TrimSuffix(filepath.Base(path), ".json")
		if t, ok := r.readTerminal(id); ok {
			running = append(running, t)
			continue
		}
		go func() {
			defer r.lock(terminalScope(id))()
			if _, ok := r.readTerminal(id); ok {
				return
			}
			if err := r.endTerminal(id); err != nil {
				log.Printf("could not remove what is left of the terminal %q: %v", id, err)
			}
		}()
	}
	slices.SortFunc(running, func(a, b terminalFile) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return running
}

// terminalEntry is a terminal in the record `terminals`.
type terminalEntry struct {
	ID      string    `json:"id"`
	Folder  string    `json:"folder"`
	Session string    `json:"session,omitempty"`
	Created time.Time `json:"created"`
}

func (r *Runner) listTerminals() []byte {
	entries := []terminalEntry{}
	for _, t := range r.terminals() {
		entries = append(entries, terminalEntry{t.ID, t.Folder, t.Session, t.Created})
	}
	return record(map[string]any{"t": "terminals", "terminals": entries})
}

// openTerminal starts a terminal in a folder, or where the commands of a session's agent start. A repeat does nothing.
func (r *Runner) openTerminal(q request) error {
	env, folder := os.Environ(), q.Folder
	if q.Session != "" {
		if q.Folder != "" {
			return errors.New("a terminal starts in a session or in a `folder`, and not in both")
		}
		defer r.lock(q.Session)() // so that the session is not archived meanwhile
		s, ok := r.get(q.Session)
		if !ok {
			return errNoSession
		}
		if s.archived() {
			return errArchived
		}
		// As host/extension/hyperspanner-worktrees.ts does it.
		folder = s.Folder
		if worktrees := s.listedWorktrees(); len(worktrees) > 0 {
			folder = worktrees[len(worktrees)-1].Path
		}
		for name, value := range s.Variables {
			env = append(env, name+"="+value)
		}
	}
	folder, err := absFolder(folder)
	if err != nil {
		return err
	}
	defer r.lock(terminalScope(q.Terminal))()
	if _, running := r.readTerminal(q.Terminal); running {
		return nil
	}
	if err := r.projects.checkStays(func(project string) bool { return inFolder(project, folder) }); err != nil {
		return err
	}
	if err := checkFolder(folder); err != nil {
		return err
	}
	if err := r.endTerminal(q.Terminal); err != nil { // what is left of one that was killed
		return err
	}
	if err := os.MkdirAll(filepath.Dir(terminalPath(r.StateDir, "")), 0o700); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	args := append(r.runInScope(r.scope(terminalScope(q.Terminal)), theOthersGoOn),
		self, "terminal", "--state-dir", r.StateDir, "--id", q.Terminal, "--session", q.Session,
		"--cols", strconv.Itoa(int(q.Cols)), "--rows", strconv.Itoa(int(q.Rows)))
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = folder
	cmd.Env = append(env, "PWD="+folder)
	var problem bytes.Buffer // it has no output of the terminal
	cmd.Stderr = &problem
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	exited, err := awaitStart(cmd, "the terminal", func() bool {
		t, running := r.readTerminal(q.Terminal)
		return running && t.Pid == cmd.Process.Pid
	})
	if err != nil {
		<-exited
		if text := tail(problem.Bytes()); text != "" {
			err = fmt.Errorf("%w: %s", err, text)
		}
		return errors.Join(err, r.endTerminal(q.Terminal))
	}
	go func() {
		<-exited
		if !cmd.ProcessState.Success() {
			log.Printf("the terminal %q has failed: %s: %s", q.Terminal, cmd.ProcessState, tail(problem.Bytes()))
		}
	}()
	return nil
}

// closeTerminal ends a terminal and all that runs in it. A repeat does nothing.
func (r *Runner) closeTerminal(id string) error {
	defer r.lock(terminalScope(id))()
	if t, running := r.readTerminal(id); running {
		r.askToEnd(t.Pid, terminalScope(id)) // the process then ends the shell as the end of a connection does
	}
	return r.endTerminal(id)
}

// endTerminal ends what still runs of a terminal, and deletes its files. The caller holds its lock.
func (r *Runner) endTerminal(id string) error {
	if err := r.stopScope(terminalScope(id)); err != nil {
		return err
	}
	return errors.Join(os.RemoveAll(terminalSocket(r.StateDir, id)), os.RemoveAll(terminalPath(r.StateDir, id)))
}

// closeTerminals ends those for which the function returns true.
func (r *Runner) closeTerminals(which func(terminalFile) bool) error {
	var errs []error
	for _, t := range r.terminals() {
		if which(t) {
			errs = append(errs, r.closeTerminal(t.ID))
		}
	}
	return errors.Join(errs...)
}

// closeTerminalsIn ends those that began in a session's own folder with its worktrees, which is about to be deleted.
func (r *Runner) closeTerminalsIn(s session) error {
	return r.closeTerminals(func(t terminalFile) bool {
		return s.Dir != "" && strings.HasPrefix(t.Folder+"/", s.Dir+"/")
	})
}

// closeTerminalsOf ends those that began in a project's folder, or in a worktree that goes with it.
func (r *Runner) closeTerminalsOf(dir string) error {
	folders := []string{dir}
	for _, s := range r.sessionsOf(dir) {
		for _, w := range s.Worktrees {
			if inFolder(dir, w.Checkout, w.Path) {
				folders = append(folders, w.Path)
			}
		}
	}
	return r.closeTerminals(func(t terminalFile) bool {
		return slices.ContainsFunc(folders, func(folder string) bool { return inFolder(folder, t.Folder) })
	})
}

func (c *client) attachTerminal(id string) error {
	c.attaching.Lock()
	defer c.attaching.Unlock()
	c.detach(target{"terminal", id})
	if _, running := c.r.readTerminal(id); !running {
		return errNoTerminal
	}
	return c.connect(target{"terminal", id}, terminalSocket(c.r.StateDir, id))
}

// noteTyping keeps the machine awake for a while if the record for a terminal is a key.
func (a *awake) noteTyping(rec []byte) {
	var q struct{ T string }
	if json.Unmarshal(rec, &q) != nil || q.T != "input" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.typed = time.Now()
}

// command returns the name of a program that runs in the terminal beside its shell, or the empty text.
// All are the processes in the terminal's scope.
func (t terminalFile) command(all []process) string {
	group, front := foreground(t.Shell)
	if front > 0 && front != group {
		if p, ok := readProcess(front); ok {
			return p.name
		}
		return "a command"
	}
	if t.Started == nil {
		return "" // the person has not started anything yet
	}
	for _, p := range all {
		_, rest := processStat(p.pid)
		if len(rest) < 4 || slices.Contains(t.Started, p.pid) {
			continue
		}
		// A shell gives each job a process group of its own. What the start files of bash and fish start stays in the shell's.
		isJob := rest[2] != strconv.Itoa(group)
		// A daemon that a command has started, such as an agent for keys, has left the shell's session, and can stay forever.
		if isJob && rest[3] == strconv.Itoa(t.Shell) {
			return p.name
		}
	}
	return ""
}

// foreground returns the process group of a shell, and the one to which its terminal belongs now. The latter is not above 0 if there is none.
func foreground(shell int) (group, front int) {
	_, rest := processStat(shell)
	if len(rest) < 6 {
		return 0, 0
	}
	group, _ = strconv.Atoi(rest[2])
	front, _ = strconv.Atoi(rest[5])
	return group, front
}
