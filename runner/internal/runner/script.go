package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// The scripts are the person's own programs, in a folder .hyperspanner/ (runner/docs/scripts.md).

// findScript returns the script's path in the nearest folder .hyperspanner/ that has it, at or above the folder.
// It is empty if there is none.
func findScript(folder, name string) (string, error) {
	for {
		path := filepath.Join(folder, ".hyperspanner", name)
		info, err := os.Stat(path)
		if err == nil {
			// Anybody can write in a folder such as /tmp, which can be above a repo.
			if owner := info.Sys().(*syscall.Stat_t).Uid; owner == 0 || int(owner) == os.Getuid() {
				if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
					return "", fmt.Errorf("%s is not a program: make it executable with chmod +x", path)
				}
				return path, nil
			}
			log.Printf("passed over %s, which belongs to another user", path)
		} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return "", err
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return "", nil
		}
		folder = parent
	}
}

// scriptScope stands for the session's ID in the name of the scope of its script.
// No ID has a dot.
func scriptScope(id string) string { return id + ".script" }

// scriptOutput returns the path of the file with the output of the script's last run for the session.
func (r *Runner) scriptOutput(id, script string) string {
	return filepath.Join(r.StateDir, "logs", id+"."+filepath.Base(script)+".out")
}

// runScript runs a script of the session's in a folder, and waits until it ends.
// Only one can run at a time for each session.
// What the script started ends with it.
// The error has the end of its output, which is in logs/<id>.<name>.out.
func (r *Runner) runScript(ctx context.Context, id, path, folder string, env []string) error {
	return r.runInLimit(ctx, scriptScope(id), r.scriptTimeout, r.scriptOutput(id, path), folder, env, "the script "+path, path)
}

// runInLimit does this for each script of the person's: in a scope, and with a time limit.
// The error calls the command by the name `what`.
func (r *Runner) runInLimit(ctx context.Context, scope string, timeout time.Duration, outPath, folder string, env []string, what string, command ...string) error {
	// A runner that ended can have left the last one behind.
	if err := r.stopScope(scope); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()

	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("it took longer than %s", timeout))
	defer cancel()
	// If the runner ends, systemd still ends the script, a little later than the runner would.
	limit := int((timeout + 30*time.Second).Seconds())
	// A script such as `tar … | upload` can succeed without one of its programs, and the runner then deletes the files.
	args := append(r.runInScope(r.scope(scope), allEndAtOnce, fmt.Sprintf("RuntimeMaxSec=%d", limit)), endFirst...)
	args = append(args, command...)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = folder
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no terminal that the script could wait for
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err = <-ended:
		if cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL {
			err = fmt.Errorf("%w, probably since there was no memory left for the sessions", err)
		}
	case <-ctx.Done():
		err = errors.Join(context.Cause(ctx), r.stopScope(scope))
		cmd.Process.Kill() // if it is still systemd-run, outside the scope
		<-ended
	}
	stopErr := r.stopScope(scope)
	if err != nil {
		err = fmt.Errorf("%s failed: %w\n%s", what, err, fileTail(outPath))
	}
	return errors.Join(err, stopErr)
}

// fileTail returns the end of a file with a program's output, for an error text.
func fileTail(path string) string { return tail(fileEnd(path, 4000)) }

// fileEnd returns at most the last n bytes of a file, or nothing if there is none.
func fileEnd(path string, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil {
		f.Seek(max(0, info.Size()-n), io.SeekStart)
	}
	b, _ := io.ReadAll(io.LimitReader(f, n)) // a script can go on printing meanwhile
	return b
}

// readVariables runs a script with an empty file, and returns the variables that the script has written there.
// The file is gone afterwards.
func readVariables(path, file string, run func() error) (map[string]string, error) {
	if err := writeFile(file, nil); err != nil {
		return nil, err
	}
	defer os.Remove(file)
	if err := run(); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("the script %s failed: %w", path, err)
	}
	variables, err := parseVariables(b)
	if err != nil {
		return nil, fmt.Errorf("the script %s failed: %w", path, err)
	}
	return variables, nil
}

var validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseVariables reads what a script wrote for the session: one NAME=value per line.
func parseVariables(b []byte) (map[string]string, error) {
	variables := map[string]string{}
	number := 0
	for line := range strings.Lines(string(b)) {
		number++
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		// The value can be a secret, and a secret with several lines can have a = in a later one.
		// So the error shows nothing of the line.
		if !ok {
			return nil, fmt.Errorf("line %d of HYPERSPANNER_ENV_FILE is not NAME=value", number)
		}
		if !validVariable.MatchString(name) {
			return nil, fmt.Errorf("line %d of HYPERSPANNER_ENV_FILE has no valid name of a variable before its =", number)
		}
		// The host sets the others for pi (host/src/providers/pi/adapter.ts).
		if strings.HasPrefix(name, "HYPERSPANNER_") || slices.Contains([]string{"HERDR_CHAT_HOST", "PI_CHAT_ID", "PI_CHAT_STATE_DIR"}, name) {
			return nil, fmt.Errorf("the variable %s in HYPERSPANNER_ENV_FILE is one that Hyperspanner sets itself", name)
		}
		if !utf8.ValidString(value) || strings.Contains(value, "\x00") {
			return nil, fmt.Errorf("the value of %s in HYPERSPANNER_ENV_FILE is not text in UTF-8", name)
		}
		variables[name] = value
	}
	return variables, nil
}
