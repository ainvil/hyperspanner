package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	unitName = "hyperspanner.service"
	// The link in ~/.local/bin names the version to run, and the runner finds its chat host next to the program that
	// the link leads to.
	unit = `[Unit]
Description=Hyperspanner runner

[Service]
ExecStart=%h/.local/bin/hyperspanner-runner serve
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`
	minNode = 24
)

// Install makes the version that this program was unpacked with the one that runs as the user's service.
// The program's folder is a folder of ~/.local/share/hyperspanner, and gets the name of the version there.
// The chat hosts go on, each from the folder of the version that started it.
func Install(version, stateDir string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	unpacked := filepath.Dir(self)
	root, err := filepath.EvalSymlinks(filepath.Join(home, ".local", "share", "hyperspanner"))
	if err != nil || filepath.Dir(unpacked) != root {
		return errors.New("only install-runner.sh runs this command, from the folder that it unpacks a release in")
	}
	lock, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}

	if err := checkPrograms(); err != nil {
		return err
	}
	if err := linger(); err != nil {
		return err
	}

	dir := filepath.Join(root, version)
	// A folder with this name holds the same version, and a host can be using it.
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		err = os.Rename(unpacked, dir)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := link(filepath.Join(dir, "hyperspanner-runner"), filepath.Join(home, ".local", "bin", "hyperspanner-runner")); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(home, ".config", "systemd", "user", unitName), []byte(unit)); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--quiet", unitName}, {"restart", unitName}} {
		if out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl --user %s: %w: %s", args[0], err, tail(out))
		}
	}
	if err := waitForVersion(stateDir, version); err != nil {
		out, _ := exec.Command("journalctl", "--user", "--no-pager", "--output=cat", "--lines=20", "--unit="+unitName).CombinedOutput()
		return fmt.Errorf("the new runner does not answer: %w\nThe end of its log:\n%s", err, tail(out))
	}
	log.Printf("version %s runs", version)
	return removeUnused(root, version)
}

// checkPrograms looks for node and pi as the runner does each time it starts a chat host.
func checkPrograms() error {
	env, err := loginEnv()
	if err != nil {
		return err
	}
	run := func(program string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/env", program, "--version") // it searches the PATH of its environment
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%s does not run in your login shell on this machine: %w: %s\n"+
				"The shell's start files for a login, such as ~/.profile, have to put it on the PATH", program, err, tail(out))
		}
		return strings.TrimSpace(string(out)), nil
	}
	node, err := run("node")
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(node, "v"), ".")
	if n, err := strconv.Atoi(major); err != nil || n < minNode {
		return fmt.Errorf("node in your login shell on this machine is %s, and Hyperspanner needs %d or newer", node, minNode)
	}
	_, err = run("pi")
	return err
}

// linger keeps the user's services and scopes alive while the user is not logged in.
func linger() error {
	uid := strconv.Itoa(os.Getuid())
	out, err := exec.Command("loginctl", "show-user", uid, "--property=Linger", "--value").Output()
	if err == nil && strings.TrimSpace(string(out)) == "yes" {
		return nil
	}
	if out, err := exec.Command("loginctl", "--no-ask-password", "enable-linger", uid).CombinedOutput(); err != nil {
		return fmt.Errorf("could not turn on lingering, without which systemd ends the runner and all sessions "+
			"when you log out: %w: %s\nRun this on the machine, then install again: sudo loginctl enable-linger %s", err, tail(out), uid)
	}
	return nil
}

// link makes path a link to target, in one step, whatever was there before.
func link(target, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func waitForVersion(stateDir, version string) error {
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		got, err := runningVersion(stateDir)
		if err == nil && got != version {
			err = fmt.Errorf("a runner of version %s does", got)
		}
		if err == nil || time.Now().After(end) {
			return err
		}
	}
}

// runningVersion asks the runner that listens for its version.
func runningVersion(stateDir string) (string, error) {
	conn, err := net.Dial("unix", socketPath(stateDir))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return "", err
	}
	var welcome struct{ Rec struct{ Version string } }
	err = json.Unmarshal(line, &welcome)
	return welcome.Rec.Version, err
}

// removeUnused deletes the other versions that no chat host runs from.
// A host also starts pi's extensions from its version's folder, as long as it runs.
func removeUnused(root, current string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		// A name with a dot in front is the lock, or what another install-runner.sh is unpacking.
		if e.Name() == current || strings.HasPrefix(e.Name(), ".") || inUse(dir) {
			continue
		}
		errs = append(errs, os.RemoveAll(dir))
	}
	return errors.Join(errs...)
}

// inUse says whether the command line of a process names a file in the folder, as that of each chat host does.
func inUse(dir string) bool {
	paths, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err == nil && bytes.Contains(b, []byte(dir+"/")) { // an error: the process has ended
			return true
		}
	}
	return false
}
