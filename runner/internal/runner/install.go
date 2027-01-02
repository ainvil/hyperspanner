package runner

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
	// The oldest pi that works. The chat host warns of an older one too (`probeVersion` in adapter.ts).
	minPi = "1.5.0"

	// What to do about a program that is missing or too old.
	nodeHelp = "If the packages of this system have an older one, get Node 24 from NodeSource. On Debian and Ubuntu:\n" +
		"  curl -fsSL https://deb.nodesource.com/setup_24.x | sudo bash - && sudo apt-get install -y nodejs\n" +
		"https://nodejs.org/en/download has other ways"
	piHelp = "This installs the newest one, with sudo in front if node comes from the packages of this system:\n" +
		"  npm install --global --ignore-scripts @earendil-works/pi-coding-agent"
	gitHelp = "Install it with the packages of this system. On Debian and Ubuntu: sudo apt-get install -y git"
	// A login shell reads ~/.bashrc only through a file such as ~/.profile, and most end early there, since nobody types in it.
	pathHelp = "Hyperspanner does not read ~/.bashrc or ~/.zshrc as your terminal does, so what nvm or another program has put there does not count. " +
		"Set the PATH in a start file for a login, such as ~/.profile, or ~/.zprofile for zsh"
)

// versionIn finds the version in what a program prints, as the chat host does for pi.
var versionIn = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// reachTimeout is how long a new runner has to reach the server after an update.
const reachTimeout = time.Minute

// release is the version that this program was unpacked with, in a folder of ~/.local/share/hyperspanner.
type release struct {
	version  string
	stateDir string
	root     string // ~/.local/share/hyperspanner
	unpacked string
	program  string // the link that names the program that runs
	unit     string // the service's file
	lock     *os.File
}

// openRelease returns once no other install runs. The caller has to close the lock.
func openRelease(version, stateDir string) (*release, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	root, unpacked, err := installedIn()
	if err != nil {
		return nil, err
	}
	if root == "" {
		return nil, errors.New("only install-runner.sh and the runner run this command, from the folder that they unpack a release in")
	}
	lock, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return &release{
		version: version, stateDir: stateDir, root: root, unpacked: unpacked, lock: lock,
		program: installedLink(home),
		unit:    filepath.Join(home, ".config", "systemd", "user", unitName),
	}, nil
}

// installedLink is the link to the program of the release that is installed.
func installedLink(home string) string {
	return filepath.Join(home, ".local", "bin", "hyperspanner-runner")
}

// installedIn returns ~/.local/share/hyperspanner and the folder there that has this program.
// The texts are empty if the program is somewhere else, as one from the source is.
func installedIn() (root, dir string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	self, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(filepath.Join(home, ".local", "share", "hyperspanner"))
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if dir = filepath.Dir(self); err != nil || filepath.Dir(dir) != root {
		return "", "", err
	}
	return root, dir, nil
}

// Releases returns ~/.local/share/hyperspanner if this program is installed there, and otherwise the empty text.
func Releases() string {
	root, _, err := installedIn()
	if err != nil {
		log.Printf("does not update itself: %v", err)
	}
	return root
}

// Install makes the version that this program was unpacked with the one that runs as the user's service.
// The program's folder gets the name of the version.
// The chat hosts go on, each from the folder of the version that started it.
func Install(version, stateDir string) error {
	r, err := openRelease(version, stateDir)
	if err != nil {
		return err
	}
	defer r.lock.Close()
	if err := r.check(true); err != nil {
		return err
	}
	if err := r.start(); err != nil {
		return err
	}
	log.Printf("version %s runs", version)
	return errors.Join(forgetFailure(stateDir), removeUnused(r.root, version))
}

// Update is Install for a runner that updates itself to the server's build, which wanted names.
// If the new runner does not reach the server, the old one runs again. The reason is then in the state folder.
func Update(version, wanted, stateDir string) error {
	failed := func(err error) error {
		return errors.Join(err, saveFailure(stateDir, failure{Version: wanted, Error: err.Error()}))
	}
	r, err := openRelease(version, stateDir)
	if err != nil {
		return failed(err)
	}
	defer r.lock.Close()
	defer os.RemoveAll(r.unpacked) // the folder has another name by then, unless the version was there already
	if version != wanted {
		return failed(fmt.Errorf("the server says that it is version %s, and gives out version %s", wanted, version))
	}
	if err := r.check(false); err != nil {
		return failed(err)
	}
	old, err := os.Readlink(r.program)
	if err != nil {
		return failed(err)
	}
	oldUnit, err := os.ReadFile(r.unit)
	if err != nil {
		return failed(err)
	}
	if err = r.start(); err == nil {
		err = waitForServer(stateDir)
	}
	if err == nil {
		log.Printf("version %s runs, and has reached the server", version)
		// The update counts, whatever becomes of the old files.
		if err := errors.Join(forgetFailure(stateDir), removeUnused(r.root, version)); err != nil {
			log.Print(err)
		}
		return nil
	}
	err = failed(err) // before the old runner starts, which reads it
	log.Printf("goes back to %s: %v", old, err)
	back := errors.Join(link(old, r.program), writeFile(r.unit, oldUnit), restartService())
	if back != nil {
		return errors.Join(err, fmt.Errorf("could not go back: %w", back))
	}
	return errors.Join(err, removeUnused(r.root, filepath.Base(filepath.Dir(old))))
}

// check looks for what the runner needs on this machine.
// An update is not strict: it only needs what every older runner needed too, so that each of them can update itself.
func (r *release) check(strict bool) error {
	if err := checkPrograms(strict); err != nil {
		return err
	}
	return linger()
}

// start has the service run this version, and waits until it answers.
func (r *release) start() error {
	dir := filepath.Join(r.root, r.version)
	// A folder with this name holds the same version, and a host can be using it.
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(r.unpacked, dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := link(filepath.Join(dir, "hyperspanner-runner"), r.program); err != nil {
		return err
	}
	if err := writeFile(r.unit, []byte(unit)); err != nil {
		return err
	}
	if err := restartService(); err != nil {
		return err
	}
	if err := waitForVersion(r.stateDir, r.version); err != nil {
		out, _ := exec.Command("journalctl", "--user", "--no-pager", "--output=cat", "--lines=20", "--unit="+unitName).CombinedOutput()
		return fmt.Errorf("the new runner does not answer: %w\nThe end of its log:\n%s", err, tail(out))
	}
	return nil
}

func restartService() error {
	// Systemd refuses to start a service that has crashed too often. This fails if there is none yet.
	exec.Command("systemctl", "--user", "reset-failed", unitName).Run()
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--quiet", unitName}, {"restart", unitName}} {
		if out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl --user %s: %w: %s", args[0], err, tail(out))
		}
	}
	return nil
}

// checkPrograms looks for node, pi and git in the environment of the login shell, in which the runner starts each chat host and git.
// Only a strict check needs git and a pi that is new enough.
func checkPrograms(strict bool) error {
	env, err := loginEnv()
	if err != nil {
		return err
	}
	run := func(program, help string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/env", program, "--version") // it searches the PATH of its environment
		cmd.Env = env
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr // a warning can name a version too
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("%s does not run in your login shell on this machine: %w: %s\n%s\n%s", program, err, tail(append(stdout.Bytes(), stderr.Bytes()...)), help, pathHelp)
		}
		return strings.TrimSpace(stdout.String()), nil
	}
	node, err := run("node", nodeHelp)
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(node, "v"), ".")
	if n, err := strconv.Atoi(major); err != nil || n < minNode {
		return fmt.Errorf("node in your login shell on this machine is %s, and Hyperspanner needs %d or newer\n%s\n%s", node, minNode, nodeHelp, pathHelp)
	}
	pi, err := run("pi", piHelp)
	if err != nil || !strict {
		return err
	}
	if !piWorks(pi) {
		return fmt.Errorf("pi in your login shell on this machine is %s, and Hyperspanner needs %s or newer\n%s\n%s", pi, minPi, piHelp, pathHelp)
	}
	_, err = run("git", gitHelp)
	return err
}

// piWorks says whether the output of `pi --version` names a version that is new enough.
func piWorks(output string) bool {
	version := func(text string) (numbers []int) {
		for _, part := range versionIn.FindStringSubmatch(text) {
			if n, err := strconv.Atoi(part); err == nil { // the first part is the whole version
				numbers = append(numbers, n)
			}
		}
		return numbers
	}
	return slices.Compare(version(output), version(minPi)) >= 0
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
		got, err := askRunner(stateDir)
		if err == nil && got.Version != version {
			err = fmt.Errorf("a runner of version %s does", got.Version)
		}
		if err == nil || time.Now().After(end) {
			return err
		}
	}
}

// waitForServer waits until the runner that listens has reached the server.
func waitForServer(stateDir string) error {
	for end := time.Now().Add(reachTimeout); ; time.Sleep(200 * time.Millisecond) {
		got, err := askRunner(stateDir)
		if err == nil && got.Server.Reached {
			return nil
		}
		if time.Now().After(end) {
			if err == nil {
				err = errors.New(cmp.Or(got.Server.Error, "the server does not answer"))
			}
			return fmt.Errorf("the new runner did not reach the server within a minute: %w", err)
		}
	}
}

// localWelcome is what the runner's welcome tells a program on this machine.
type localWelcome struct {
	Version string
	Server  serverState
}

func askRunner(stateDir string) (localWelcome, error) {
	conn, err := net.Dial("unix", socketPath(stateDir))
	if err != nil {
		return localWelcome{}, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return localWelcome{}, err
	}
	var welcome struct{ Rec localWelcome }
	err = json.Unmarshal(line, &welcome)
	return welcome.Rec, err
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
		if e.Name() == current || inUse(dir) {
			continue
		}
		// A name with a dot in front is the lock, or a release that someone unpacks, unless that was cut off long ago.
		if strings.HasPrefix(e.Name(), ".") {
			if info, err := e.Info(); err != nil || !e.IsDir() || time.Since(info.ModTime()) < 24*time.Hour {
				continue
			}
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
