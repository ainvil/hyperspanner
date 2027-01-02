package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/programtest"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// These tests use the real ssh, sftp, scp and sshd, with keys and folders of their own. The runner gives the shell its own home folder, which is the test's.

// The variables with which ssh runs this test program as its ProxyCommand.
const (
	sshProxyAddress = "HYPERSPANNER_TEST_SSH_ADDRESS"
	sshProxyToken   = "HYPERSPANNER_TEST_SSH_TOKEN"
	sshProxyFolder  = "HYPERSPANNER_TEST_SSH_FOLDER"
)

// proxySSH does what the command of an app has to do: it passes ssh's stream on to the machine, and takes the host key from the first line.
func proxySSH() error {
	folder := os.Getenv(sshProxyFolder)
	ctx := context.Background()
	var conn *wire.Conn
	for {
		var err error
		if conn, err = wire.Dial(ctx, os.Getenv(sshProxyAddress), os.Getenv(sshProxyToken)); err == nil {
			break
		}
		if refusedWith(err) != "waking" {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	defer conn.Close()
	go conn.KeepPinging(ctx)
	in := bufio.NewReader(conn)
	line, err := in.ReadBytes('\n')
	if err != nil {
		return err
	}
	var about struct{ User, HostKey string }
	if err := json.Unmarshal(line, &about); err != nil {
		return err
	}
	for name, text := range map[string]string{"known_hosts": "box " + about.HostKey + "\n", "user": about.User, "proxy": strconv.Itoa(os.Getpid())} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	go func() {
		io.Copy(conn, os.Stdin)
		conn.Close()
	}()
	_, err = io.Copy(os.Stdout, in)
	return err
}

// sshClient is a computer with a key of its own, and an app that is signed in there.
type sshClient struct {
	t       *testing.T
	folder  string
	address string
	token   string
}

func (a testApp) ssh(machine string) *sshClient {
	a.s.t.Helper()
	c := &sshClient{t: a.s.t, folder: a.s.t.TempDir(), token: a.token}
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", c.path("key")).CombinedOutput()
	if err != nil {
		a.s.t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	c.address = a.s.url + sshPath(machine, c.key(), "&wake=true")
	return c
}

func sshPath(machine, key, more string) string {
	return "/api/machines/" + machine + "/ssh?key=" + url.QueryEscape(key) + more
}

func (c *sshClient) path(name string) string { return filepath.Join(c.folder, name) }

func (c *sshClient) read(name string) string {
	c.t.Helper()
	b, err := os.ReadFile(c.path(name))
	check(c.t, err)
	return strings.TrimSpace(string(b))
}

func (c *sshClient) key() string { return c.read("key.pub") }

// command is one of OpenSSH's programs, which knows the machine as the host box.
func (c *sshClient) command(program string, args ...string) *exec.Cmd {
	c.t.Helper()
	self, err := os.Executable()
	check(c.t, err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	c.t.Cleanup(cancel)
	all := []string{"-F", "/dev/null"}
	for _, option := range []string{
		"ProxyCommand=" + self, "IdentityFile=" + c.path("key"), "IdentitiesOnly=yes", "IdentityAgent=none", "BatchMode=yes",
		"UserKnownHostsFile=" + c.path("known_hosts"), "GlobalKnownHostsFile=/dev/null", "StrictHostKeyChecking=yes", "HostKeyAlias=box",
	} {
		all = append(all, "-o", option)
	}
	cmd := programtest.Bind(exec.CommandContext(ctx, program, append(all, args...)...))
	cmd.Env = append(os.Environ(), sshProxyAddress+"="+c.address, sshProxyToken+"="+c.token, sshProxyFolder+"="+c.folder)
	return cmd
}

// fails returns what the command says as it fails.
func (c *sshClient) fails(program string, args ...string) (string, int) {
	c.t.Helper()
	cmd := c.command(program, args...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		c.t.Fatalf("%s %q works: %s", program, args, out)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (c *sshClient) must(program string, args ...string) string {
	c.t.Helper()
	cmd := c.command(program, args...)
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		c.t.Fatalf("%s %q: %v: %s", program, args, err, problem.String())
	}
	return strings.TrimSpace(out.String())
}

// shell opens a terminal with the person's shell, in which they type these lines, and leaves it open.
func (c *sshClient) shell(lines ...string) {
	c.t.Helper()
	cmd := c.command("ssh", "-tt", "box")
	in, err := cmd.StdinPipe()
	check(c.t, err)
	check(c.t, cmd.Start())
	c.t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	_, err = io.WriteString(in, strings.Join(lines, "\n")+"\n")
	check(c.t, err)
}

// inSlice returns the names of the processes in the slice of the runner, by their IDs.
func (r *realRunner) inSlice() map[int]string {
	found := map[int]string{}
	folders, _ := filepath.Glob("/proc/[0-9]*")
	for _, folder := range folders {
		cgroup, _ := os.ReadFile(filepath.Join(folder, "cgroup"))
		name, err := os.ReadFile(filepath.Join(folder, "comm"))
		if pid, _ := strconv.Atoi(filepath.Base(folder)); err == nil && strings.Contains(string(cgroup), r.slice()) {
			found[pid] = strings.TrimSpace(string(name))
		}
	}
	return found
}

func (r *realRunner) sshds() (n int) {
	for _, name := range r.inSlice() {
		if strings.HasPrefix(name, "sshd") {
			n++
		}
	}
	return n
}

// listens says whether one of the processes in the slice listens on a port.
func (r *realRunner) listens() bool {
	sockets := map[string]bool{}
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, _ := os.ReadFile(table)
		for line := range strings.Lines(string(b)) {
			if fields := strings.Fields(line); len(fields) > 9 && fields[3] == "0A" {
				sockets["socket:["+fields[9]+"]"] = true
			}
		}
	}
	for pid := range r.inSlice() {
		files, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
		for _, file := range files {
			if target, _ := os.Readlink(file); sockets[target] {
				return true
			}
		}
	}
	return false
}

func TestSSH(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	m := app.addMachine("box")
	r := newRunner(t)
	r.mustJoin(m)
	eventually(t, 5*time.Second, "the runner is connected", func() bool { return app.connected(m.id) })
	home := filepath.Dir(r.state)

	// The machine has a ~/.ssh already, which lets another key in and would run a program.
	known, other := app.ssh(m.id), app.ssh(m.id)
	check(t, os.Mkdir(filepath.Join(home, ".ssh"), 0o700))
	own := map[string]string{"authorized_keys": other.key() + "\n", "rc": "touch \"$HOME/rc-ran\"\n"}
	for name, text := range own {
		check(t, os.WriteFile(filepath.Join(home, ".ssh", name), []byte(text), 0o600))
	}

	out := known.must("ssh", "box", `echo "$HOME"; cat /proc/self/cgroup`)
	if !strings.HasPrefix(out, home+"\n") || !strings.Contains(out, r.slice()) {
		t.Errorf("the command says %q", out)
	}
	who, err := user.Current()
	check(t, err)
	equal(t, known.read("user"), who.Username)
	hostKey := known.read("known_hosts")
	if _, code := known.fails("ssh", "box", "exit 3"); code != 3 {
		t.Errorf("the command ends with %d", code)
	}
	equal(t, strings.HasPrefix(known.must("ssh", "-tt", "box", "tty"), "/dev/pts/"), true)

	// A file of 100 MB, there and back.
	big := make([]byte, 100<<20)
	rand.Read(big)
	check(t, os.WriteFile(known.path("big"), big, 0o600))
	known.must("scp", known.path("big"), "box:"+home+"/big")
	known.must("scp", "box:"+home+"/big", known.path("back"))
	for _, path := range []string{filepath.Join(home, "big"), known.path("back")} {
		got, err := os.ReadFile(path)
		check(t, err)
		equal(t, bytes.Equal(got, big), true)
	}
	check(t, os.WriteFile(known.path("batch"), []byte("rename "+home+"/big "+home+"/large\nls "+home+"\n"), 0o600))
	if out := known.must("sftp", "-b", known.path("batch"), "box"); !strings.Contains(out, "/large") {
		t.Errorf("sftp says %q", out)
	}

	// A port of the machine.
	port := serve(t, "127.0.0.1:0", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "a page") })
	free, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	local := free.Addr().String()
	free.Close()
	forward := known.command("ssh", "-N", "-L", fmt.Sprintf("%s:127.0.0.1:%d", local, port), "box")
	check(t, forward.Start())
	t.Cleanup(func() { forward.Process.Kill() })
	eventually(t, 10*time.Second, "the forwarded port answers", func() bool {
		res, err := http.Get("http://" + local)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return string(body) == "a page"
	})
	equal(t, r.sshds() > 0, true)
	equal(t, r.listens(), false)

	// Only the key that came with the connection gets in, also while another connection is open.
	wrong := *known
	wrong.address = s.url + sshPath(m.id, other.key(), "")
	for _, c := range []*sshClient{&wrong, {t, other.folder, known.address, app.token}} {
		if out, _ := c.fails("ssh", "box", "true"); !strings.Contains(out, "Permission denied (publickey)") {
			t.Errorf("another key than the connection's: %s", out)
		}
	}
	other.must("ssh", "box", "true")
	known.must("ssh", "box", "true")
	equal(t, other.read("known_hosts"), hostKey)

	for name, text := range own {
		got, err := os.ReadFile(filepath.Join(home, ".ssh", name))
		check(t, err)
		equal(t, string(got), text)
	}
	files, err := os.ReadDir(filepath.Join(home, ".ssh"))
	check(t, err)
	equal(t, len(files), len(own))
	if _, err := os.Stat(filepath.Join(home, "rc-ran")); err == nil {
		t.Error("~/.ssh/rc has run")
	}

	for _, key := range []string{"", "ssh-ed25519", known.key() + " a comment", known.key() + "\n" + other.key(), `command="x" ` + known.key()} {
		_, err := s.dial(sshPath(m.id, key, ""), app.token)
		equal(t, refusedWith(err), "bad_key")
	}
	_, err = s.dial(sshPath(m.id, known.key(), ""), s.signIn("alan", "Mac").token)
	equal(t, refusedWith(err), "no_machine")

	// A removed app loses its connection.
	equal(t, app.call("DELETE", "/api/apps/"+app.id).StatusCode, http.StatusNoContent)
	within(t, 5*time.Second, "the connection ends", func() error { return forward.Wait() })
	eventually(t, 5*time.Second, "its sshd ends", func() bool { return r.sshds() == 0 })
}

func TestSSHAndSleep(t *testing.T) {
	s, app, f := newBackendServer(t)
	m := app.newSleeper(f, "box")
	home := filepath.Dir(m.state)
	c := app.ssh(m.id)
	m.needed()
	m.sleeps()
	_, err := s.dial(sshPath(m.id, c.key(), ""), app.token)
	equal(t, refusedWith(err), "asleep")
	equal(t, c.must("ssh", "box", "echo awake"), "awake")
	m.needed()

	pid := func(name string) (n int) {
		t.Helper()
		eventually(t, 20*time.Second, "the shell has written "+name, func() bool {
			b, _ := os.ReadFile(filepath.Join(home, name))
			n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return n > 0
		})
		return n
	}
	c.shell(`echo $$ >"$HOME/shell"`, `nohup sleep 300 >/dev/null 2>&1 & echo $! >"$HOME/left"`)
	shell, left := pid("shell"), pid("left")
	m.stays("ssh")
	// It counts together with a login to the machine's own sshd.
	m.login(`Remote=yes\nState=active`)
	eventually(t, 20*time.Second, "the machine is needed for two logins", func() bool {
		needs := app.machine(m.id).Needs
		return len(needs) == 1 && needs[0] == need{Kind: "ssh", Text: "2"}
	})
	m.login("")

	// The connection breaks.
	proxy, err := strconv.Atoi(c.read("proxy"))
	check(t, err)
	process, err := os.FindProcess(proxy)
	check(t, err)
	check(t, process.Kill())
	eventually(t, 10*time.Second, "sshd and the shell end", func() bool {
		_, runs := m.inSlice()[shell]
		return !runs && m.sshds() == 0
	})
	m.needed()
	equal(t, m.inSlice()[left], "sleep")
	m.sleeps()

	// The deletion of a machine does not wait for the person to leave.
	check(t, os.Remove(filepath.Join(home, "shell")))
	c.shell(`echo $$ >"$HOME/shell"`)
	pid("shell")
	m.needed("ssh")
	app.deletes(m.id, "")
	app.deleted(f, m.id)
}

func TestSSHWithoutSSHD(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	m := app.addMachine("box")
	r := newRunner(t)
	r.stop()
	r.program = filepath.Join(t.TempDir(), "hyperspanner-runner")
	out, err := exec.Command("go", "build", "-ldflags", "-X github.com/ainvil/hyperspanner/runner/internal/runner.sshdFolders=/nowhere", "-o", r.program, "../../../runner/cmd/hyperspanner-runner").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	r.env = append(r.env, "PATH=/usr/bin:/bin") // without the folders in which sshd is
	r.start()
	r.mustJoin(m)
	eventually(t, 5*time.Second, "the runner is connected", func() bool { return app.connected(m.id) })
	text, _ := app.ssh(m.id).fails("ssh", "box", "true")
	if !strings.Contains(text, "The machine could not connect: it has no sshd.") || !strings.Contains(text, "apt install openssh-server") {
		t.Errorf("the person reads %q", text)
	}
}

func TestAnswersToAnSSHConnection(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	r := app.addMachine("box").join()
	r.v = servesSSH
	r.connect()
	key := app.ssh(r.id).key()
	answers := make(chan error, 1)
	go func() {
		_, err := s.dial(sshPath(r.id, key, ""), app.token)
		answers <- err
	}()
	asked := <-r.apps
	for asked.T != "connect" { // the server also tells a runner this new about the parts of plugins
		asked = <-r.apps
	}
	check(t, r.conn.WriteRecord(map[string]any{"t": "connect", "id": asked.ID, "asleep": true, "error": "this machine goes to sleep now"}))
	equal(t, refusedWith(<-answers), "waking")

	old := app.addMachine("old").join()
	old.v = servesSSH - 1
	old.connect()
	_, err := s.dial(sshPath(old.id, key, ""), app.token)
	equal(t, refusedWith(err), "old_runner")
}
