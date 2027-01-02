package server

import (
	"bufio"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/programtest"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// realRunner is the runner's own program, with the real chat host and the fake pi of the host's tests.
type realRunner struct {
	t       *testing.T
	program string
	state   string
	env     []string
	log     *safeBuffer
	proc    *exec.Cmd
	pi      string // in place of the fake one, if it is set
}

func newRunner(t *testing.T) *realRunner {
	t.Helper()
	// Not t.TempDir(), whose path is too long for a socket.
	home, err := os.MkdirTemp("", "hs-")
	check(t, err)
	node, err := exec.LookPath("node")
	check(t, err)
	r := &realRunner{t: t, state: filepath.Join(home, "state"), log: &safeBuffer{}, program: runnerProgram}
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	r.env = []string{"HOME=" + home, "SHELL=/bin/bash", "PATH=" + filepath.Join(home, "bin") + ":" + os.Getenv("PATH"), "XDG_RUNTIME_DIR=" + runtimeDir}
	check(t, os.WriteFile(filepath.Join(home, "scenario.json"), []byte(`{"default":[{"assistant":{"text":"the whole answer","chunk":4,"every":20}}]}`), 0o600))
	check(t, os.WriteFile(filepath.Join(home, ".profile"), fmt.Appendf(nil,
		"export PATH=\"%s:$PATH\" FAKE_PI_SCENARIO=\"$HOME/scenario.json\" PI_CODING_AGENT_DIR=\"$HOME/pi\"\n", filepath.Dir(node)), 0o600))
	t.Cleanup(func() {
		r.stop()
		// The chat hosts run in a slice. The runner has set a limit for it.
		for _, op := range []string{"stop", "revert"} {
			cmd := exec.Command("systemctl", "--user", op, r.slice())
			cmd.Env = r.env
			cmd.Run()
		}
		if t.Failed() {
			t.Logf("the runner's log:\n%s", r.log)
		}
		os.RemoveAll(home)
	})
	programtest.BindUnits(strings.TrimSuffix(r.slice(), ".slice")+"-*.scope", r.slice())
	r.start()
	return r
}

// slice is the one in which the runner starts programs, named after the state folder.
func (r *realRunner) slice() string {
	hash := sha256.Sum256([]byte(r.state))
	return fmt.Sprintf("hyperspanner-%x.slice", hash[:4])
}

func (r *realRunner) start() {
	r.t.Helper()
	host, err := filepath.Abs("../../../host")
	check(r.t, err)
	listens := strings.Count(r.log.String(), "listening on")
	r.proc = programtest.Bind(exec.Command(r.program, "serve", "--state-dir", r.state,
		"--host", filepath.Join(host, "src", "main.ts"), "--pi", cmp.Or(r.pi, filepath.Join(host, "tests", "fake-pi", "fake-pi.mjs"))))
	r.proc.Env, r.proc.Stderr = r.env, r.log
	check(r.t, r.proc.Start())
	eventually(r.t, 10*time.Second, "the runner listens", func() bool {
		return strings.Count(r.log.String(), "listening on") > listens
	})
}

func (r *realRunner) stop() {
	if r.proc != nil {
		r.proc.Process.Signal(syscall.SIGTERM)
		r.proc.Wait()
		r.proc = nil
	}
}

func (r *realRunner) join(address, token string) (output string, err error) {
	cmd := exec.Command(runnerProgram, "join", address, "--state-dir", r.state)
	cmd.Env, cmd.Stdin = r.env, strings.NewReader(token+"\n")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *realRunner) mustJoin(m testMachine) {
	r.t.Helper()
	out, err := r.join(m.s.url, m.token)
	if err != nil {
		r.t.Fatalf("join: %v\n%s", err, out)
	}
}

// lines is the runner's protocol over a connection through the server.
type lines struct {
	t    *testing.T
	conn *wire.Conn
	in   chan string
}

func (a testApp) lines(machine string) *lines {
	a.s.t.Helper()
	return newLines(a.s.t, a.mustReach(machine))
}

func newLines(t *testing.T, conn *wire.Conn) *lines {
	l := &lines{t, conn, make(chan string, 1000)}
	go func() {
		defer close(l.in)
		for in := bufio.NewReader(l.conn); ; {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			l.in <- line
		}
	}()
	return l
}

func (l *lines) send(record string) {
	l.t.Helper()
	_, err := l.conn.Write([]byte(record + "\n"))
	check(l.t, err)
}

// until skips to the first line that has all of these texts.
func (l *lines) until(texts ...string) {
	l.t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case line, ok := <-l.in:
			if !ok {
				l.t.Fatalf("the connection ended before a line with %q", texts)
			}
			found := true
			for _, text := range texts {
				found = found && strings.Contains(line, text)
			}
			if found {
				return
			}
		case <-timeout:
			l.t.Fatalf("no line with %q", texts)
		}
	}
}

// ends waits for the end of the connection, which has to be soon.
func (l *lines) ends() {
	l.t.Helper()
	within(l.t, time.Second, "the app's connection ends", func() bool {
		for range l.in {
		}
		return true
	})
}

func (a testApp) connected(machine string) bool {
	for _, m := range a.machines() {
		if m.ID == machine {
			return m.Connected
		}
	}
	return false
}

func TestRealRunner(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Ada's Mac")
	m := app.addMachine("box")
	r := newRunner(t)
	r.mustJoin(m)
	isConnected := func() bool { return app.connected(m.id) }
	eventually(t, 5*time.Second, "the runner is connected", isConnected)

	// It is not installed, so it does not update itself to the server's version.
	time.Sleep(time.Second)
	if update := app.machines()[0].Update; update != nil || strings.Contains(r.log.String(), "updates itself") {
		t.Errorf("a runner from the source updates itself: %v", update)
	}

	path := filepath.Join(r.state, "server.json")
	info, err := os.Stat(path)
	check(t, err)
	equal(t, info.Mode().Perm(), 0o600)
	var saved struct{ Address, Key string }
	b, err := os.ReadFile(path)
	check(t, err)
	check(t, json.Unmarshal(b, &saved))
	equal(t, saved.Address, s.url)

	// A session and its answer.
	l := app.lines(m.id)
	l.until(`"t":"welcome"`, `"v":2`)
	l.send(`{"rec":{"t":"req","id":"1","op":"start","session":"one","folder":"~"}}`)
	l.until(`"id":"1"`, `"ok":true`)
	l.send(`{"rec":{"t":"req","id":"2","op":"attach","session":"one"}}`)
	l.until(`"id":"2"`, `"ok":true`)
	l.send(`{"session":"one","rec":{"t":"hello","v":2}}`)
	l.until(`"session":"one"`, `"t":"snapshot"`)
	l.send(`{"session":"one","rec":{"t":"req","id":"p","op":"send","text":"hello"}}`)
	l.until(`"session":"one"`, "the whole answer")

	// An app cannot lead the runner elsewhere.
	l.send(`{"rec":{"t":"req","id":"3","op":"join","server":"http://127.0.0.1:1","token":"x"}}`)
	l.until(`"id":"3"`, `"ok":false`, "only a program on this machine")

	// Nor if the server does not give its name.
	s.sql(`UPDATE apps SET name = ''`)
	nameless := app.lines(m.id)
	nameless.send(`{"rec":{"t":"req","id":"3","op":"join","server":"http://127.0.0.1:1","token":"x"}}`)
	nameless.until(`"id":"3"`, `"ok":false`, "only a program on this machine")
	s.sql(`UPDATE apps SET name = 'Ada''s Mac'`)

	// The app's side ends.
	nameless.conn.End(nil)
	eventually(t, time.Second, "the runner's side ends", func() bool { return strings.Contains(r.log.String(), `the app "" has left`) })

	// The server restarts, and later the runner.
	s.stop()
	l.ends()
	s.start()
	eventually(t, 15*time.Second, "the runner connects again", isConnected)
	r.stop()
	eventually(t, time.Second, "the server notices that the runner is gone", func() bool { return !isConnected() })
	r.start()
	eventually(t, 5*time.Second, "the runner connects after its own restart", isConnected)
	l = app.lines(m.id)
	l.until(`"t":"sessions"`, `"id":"one"`)

	// The machine is removed.
	equal(t, app.call("DELETE", "/api/machines/"+m.id).StatusCode, http.StatusNoContent)
	l.ends()
	eventually(t, time.Second, "the runner knows that the machine was removed", func() bool {
		return strings.Contains(r.log.String(), "the machine was removed")
	})
	// The server can still have requests from before the removal in hand, and refuses each of them once.
	time.Sleep(time.Second)
	refused := strings.Count(s.log.String(), "code=removed")
	time.Sleep(4 * time.Second) // it would have tried again by now
	equal(t, strings.Count(s.log.String(), "code=removed"), refused)

	// The next join makes it a new machine, with the same sessions.
	again := app.addMachine("box again")
	r.mustJoin(again)
	eventually(t, 5*time.Second, "the runner is connected again", func() bool { return app.connected(again.id) })
	l = app.lines(again.id)
	l.send(`{"rec":{"t":"req","id":"4","op":"close","session":"one"}}`)
	l.until(`"id":"4"`, `"ok":true`)
	l.send(`{"rec":{"t":"req","id":"5","op":"remove","session":"one"}}`)
	l.until(`"id":"5"`, `"ok":true`)

	for _, event := range []string{"start", "close", "remove"} {
		eventually(t, 5*time.Second, "the runner's log has the "+event, func() bool {
			return strings.Contains(r.log.String(), event+` "one" by the app "Ada's Mac"`)
		})
	}
	for name, secret := range map[string]string{"first token": m.token, "second token": again.token, "key": saved.Key} {
		if strings.Contains(r.log.String(), secret) || strings.Contains(s.log.String(), secret) {
			t.Errorf("a log has the %s", name)
		}
	}
}

// TestRealRunnerWithSlowApp has an app that does not read a large answer for longer than the limit for a ping.
func TestRealRunnerWithSlowApp(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	m := app.addMachine("box")
	r := newRunner(t)
	r.mustJoin(m)
	eventually(t, 5*time.Second, "the runner is connected", func() bool { return app.connected(m.id) })
	slow, quick := app.mustReach(m.id), app.lines(m.id)

	before := s.memory()
	most := before
	// An answer repeats the ID of its request, so each of these has 64 KiB.
	const requests = 1000
	id := strings.Repeat("x", 64<<10)
	for range requests {
		_, err := fmt.Fprintf(slow, `{"rec":{"t":"req","id":"%s","op":"detach","session":"none"}}`+"\n", id)
		check(t, err)
	}
	for n := range 80 {
		time.Sleep(200 * time.Millisecond)
		most = max(most, s.memory())
		quick.send(fmt.Sprintf(`{"rec":{"t":"req","id":"q%d","op":"detach","session":"none"}}`, n))
		quick.until(fmt.Sprintf(`"id":"q%d"`, n))
	}
	in := bufio.NewReader(slow)
	for answers := 0; answers < requests; {
		line, err := in.ReadString('\n')
		check(t, err)
		if strings.Contains(line, id) {
			answers++
		}
		most = max(most, s.memory())
	}
	equal(t, strings.Contains(r.log.String(), "has left"), false)
	if most-before > 30<<20 {
		t.Errorf("the server's memory grew by %d MiB", (most-before)>>20)
	}
}

func TestSecondJoin(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	r := newRunner(t)
	m, other := app.addMachine("box"), app.addMachine("other")
	r.mustJoin(m)
	eventually(t, 5*time.Second, "the runner is connected", func() bool { return app.connected(m.id) })
	l := app.lines(m.id)
	l.until(`"t":"welcome"`)

	// A join that fails changes nothing.
	for address, token := range map[string]string{
		s.url:                      "wrong",
		s.url + "/path":            other.token,
		"http://server.example":    other.token,
		"ftp://127.0.0.1":          other.token,
		"https://user@127.0.0.1:1": other.token,
		"http://127.0.0.1:1":       other.token,
	} {
		if out, err := r.join(address, token); err == nil || strings.Contains(out, other.token) {
			t.Errorf("join %s: %v\n%s", address, err, out)
		}
	}
	equal(t, app.connected(m.id), true)

	r.mustJoin(other)
	eventually(t, 5*time.Second, "the runner is the other machine", func() bool { return app.connected(other.id) && !app.connected(m.id) })
	l.ends()
}

func TestClonedMachine(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	m := app.addMachine("box")
	r, clone := newRunner(t), newRunner(t)
	r.mustJoin(m)
	eventually(t, 5*time.Second, "the runner is connected", func() bool { return app.connected(m.id) })

	b, err := os.ReadFile(filepath.Join(r.state, "server.json"))
	check(t, err)
	clone.stop()
	check(t, os.WriteFile(filepath.Join(clone.state, "server.json"), b, 0o600))
	clone.start()
	eventually(t, 5*time.Second, "the clone says why it is not connected", func() bool {
		return strings.Contains(clone.log.String(), "Another runner with the same key")
	})
	time.Sleep(5 * time.Second) // after any other refusal, it would have tried again
	equal(t, strings.Count(s.log.String(), "code=same_key"), 1)
	equal(t, strings.Contains(s.log.String(), "machine lost"), false)
}
