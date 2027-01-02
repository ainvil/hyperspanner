package runner

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	hostStartTimeout = 30 * time.Second
	hostStopTimeout  = 10 * time.Second
)

// hostFile is what the runner reads of the file that a chat host writes about itself
// (host/docs/protocol.md, "Registry").
type hostFile struct {
	Pid    int     `json:"pid"`
	Socket string  `json:"socket"`
	Title  *string `json:"title"`
	Phase  *string `json:"phase"`
	Asks   bool    `json:"asks"`
	// How many runs there were in a row without a message of the person.
	// A host without it is too old for messages of other sessions.
	RunsWithoutPerson *int `json:"runsWithoutPerson"`
	// The host can tell a message of a plugin from one of the person.
	TakesPlugins bool `json:"takesPlugins"`
	// The open questions of a run, which the session's next host asks again.
	Questions []json.RawMessage `json:"questions"`
	// What an end of the host would cut off. A host without Works is too old to say so.
	Works     *bool `json:"works"`
	Subagents int   `json:"subagents"`
	Processes int   `json:"processes"`
	// The agent's own file of the session.
	// It changes if the agent goes on in another one.
	SessionFile *string `json:"sessionFile"`
}

// takesReports says whether the host can get messages of other sessions, as far as it can tell before one comes.
func (h hostFile) takesReports() bool {
	return h.RunsWithoutPerson != nil && (h.Phase == nil || *h.Phase != "conflict")
}

func (r *Runner) hostFilePath(id string) string {
	return filepath.Join(r.StateDir, "chats", id+".json")
}

// readHost returns what the session's host wrote last, and whether that host runs and can be
// reached.
// A host that crashed leaves its file as it was.
func (r *Runner) readHost(id string) (hostFile, bool) {
	var h hostFile
	b, err := os.ReadFile(r.hostFilePath(id))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return hostFile{}, false
	}
	return h, h.Socket != "" && r.inScope(h.Pid, id)
}

// scope is the name of the systemd scope of the session's host, or with scriptScope(id) or startScope(id) the one of a script.
// Two runners with state folders of their own never share one.
func (r *Runner) scope(id string) string { return r.unitPrefix() + "-" + id + ".scope" }

func (r *Runner) unitPrefix() string {
	hash := sha256.Sum256([]byte(r.StateDir))
	return fmt.Sprintf("hyperspanner-%x", hash[:4])
}

// inScope says whether the process runs in the session's scope.
// So it is never a host that the runner did not start, nor another process that got the same pid.
func (r *Runner) inScope(pid int, id string) bool {
	if pid <= 0 {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		if strings.HasSuffix(strings.TrimSpace(line), "/"+r.scope(id)) {
			return true
		}
	}
	return false
}

// startHost starts the session's host and waits until it listens.
// If that fails, nothing of the host is left running.
func (r *Runner) startHost(s session) error {
	id, folder := s.ID, s.Folder
	if err := r.projects.checkStays(s.uses); err != nil {
		return err
	}
	if err := checkFolder(folder); err != nil {
		return err
	}
	env, err := loginEnv()
	if err != nil {
		return err
	}
	// A host that crashed can leave a program of pi's behind, and with it the scope.
	if err := r.stopScope(id); err != nil {
		return err
	}
	r.mu.Lock()
	delete(r.removed, id) // if the session was removed and another one has its ID, or its removal failed
	r.mu.Unlock()
	logs := filepath.Join(r.StateDir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	// A file, since a pipe would end with the runner.
	outPath := filepath.Join(logs, id+".out")
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()

	// In a scope of its own, the host goes on when the runner's service stops.
	args := append(r.runInScope(r.scope(id), theOthersGoOn),
		r.Node, r.HostMain, "serve", "--chat", id, "--cwd", folder, "--state-dir", r.StateDir, "--pi", r.Pi, "--runner", self)
	// A later host goes on in the file that the last one wrote down.
	if h, _ := r.readHost(id); h.SessionFile == nil && s.File != "" {
		args = append(args, "--session", s.File)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = folder
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // a Ctrl-C for the runner in a terminal is not for the host
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()

	timeout := time.After(hostStartTimeout)
	for {
		// For a scope, systemd-run becomes the program that it starts, so the host has its pid.
		if h, running := r.readHost(id); running && h.Pid == cmd.Process.Pid {
			return nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
			continue
		case <-exited:
			err = errors.New("the chat host ended as it started")
		case <-timeout:
			err = fmt.Errorf("the chat host did not start within %s", hostStartTimeout)
			cmd.Process.Kill() // also if it is still systemd-run, outside the scope
		}
		if text := fileTail(outPath); text != "" {
			err = fmt.Errorf("%w: %s", err, text)
		}
		return errors.Join(err, r.stopScope(id))
	}
}

// stopHost ends the session's host and all that it started.
// The host first gets the time to end pi and to write its file.
func (r *Runner) stopHost(id string) error {
	if h, running := r.readHost(id); running {
		syscall.Kill(h.Pid, syscall.SIGTERM)
		for end := time.Now().Add(hostStopTimeout); r.inScope(h.Pid, id) && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return errors.Join(r.stopScope(id), r.stopStart(id))
}

// stopScope ends everything in the session's scope, and waits for it.
func (r *Runner) stopScope(id string) error {
	out, err := exec.Command("systemctl", "--user", "stop", r.scope(id)).CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 5 { // there is no such scope
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not stop %s: %w: %s", r.scope(id), err, tail(out))
	}
	return nil
}

// removeSessionFiles deletes what the session's hosts and its scripts wrote in the state folder
// (host/docs/protocol.md, "Files in the state folder").
// They have ended.
func (r *Runner) removeSessionFiles(id string) error {
	// A host that was killed leaves its socket.
	sockets, err := filepath.Glob(filepath.Join(r.StateDir, "sockets", id+".*.sock"))
	errs := []error{err}
	for _, path := range sockets {
		errs = append(errs, os.Remove(path))
	}
	for _, path := range []string{
		filepath.Join("attachments", id),
		filepath.Join("images", id),
		filepath.Join("messages", id+".jsonl"),
		filepath.Join("logs", id+".log"),
		filepath.Join("logs", id+".out"),
		filepath.Join("logs", id+".setup.out"),
		filepath.Join("logs", id+".start.out"),
		filepath.Join("logs", id+".teardown.out"),
		filepath.Join("logs", id+".archive.out"),
		filepath.Join("logs", id+".restore.out"),
		filepath.Join("setup", id+".env"),
		filepath.Join("archive", id),
		filepath.Join("chats", id+".lock"),
	} {
		errs = append(errs, os.RemoveAll(filepath.Join(r.StateDir, path)))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	// It has the title, which the person needs to try again.
	return os.RemoveAll(filepath.Join(r.StateDir, "chats", id+".json"))
}

func checkFolder(folder string) error {
	info, err := os.Stat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the folder %s does not exist", folder)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", folder)
	}
	return nil
}
