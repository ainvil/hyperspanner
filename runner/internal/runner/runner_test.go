package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/programtest"
)

// The tests run the real program as a systemd user service, as the user does, with the real chat
// host and the fake pi of the host's tests.
// Each has a state folder and a home folder of its own.

var program string

func TestMain(m *testing.M) {
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))
	}
	dir, err := os.MkdirTemp("", "hyperspanner-")
	if err != nil {
		log.Fatal(err)
	}
	program = filepath.Join(dir, "hyperspanner-runner")
	build := exec.Command("go", "build", "-o", program, "../../cmd/hyperspanner-runner")
	if out, err := build.CombinedOutput(); err != nil {
		log.Fatalf("go build: %v\n%s", err, out)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// words is the fake pi's answer, which takes it about four seconds.
var words = func() string {
	var b strings.Builder
	for i := range 80 {
		fmt.Fprintf(&b, "word%02d ", i)
	}
	return strings.TrimSpace(b.String())
}()

type service struct {
	t *testing.T
	Runner
	home string
	unit string
	node string
}

// newService starts a runner with an empty state folder.
func newService(t *testing.T) *service {
	t.Helper()
	t.Parallel()
	// Not t.TempDir(), whose path is too long for a socket.
	home, err := os.MkdirTemp("", "hs-")
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	host, err := filepath.Abs("../../../host")
	if err != nil {
		t.Fatal(err)
	}
	s := &service{t: t, home: home, node: node, unit: "hyperspanner-test-" + filepath.Base(home)}
	s.StateDir = filepath.Join(home, "state")
	s.HostMain = filepath.Join(host, "src", "main.ts")
	s.Pi = filepath.Join(host, "tests", "fake-pi", "fake-pi.mjs")

	scenario, _ := json.Marshal(map[string]any{"default": []any{
		map[string]any{"assistant": map[string]any{"text": words, "chunk": 7, "every": 50}},
	}})
	write(t, filepath.Join(home, "scenario.json"), string(scenario))
	// The host only finds the fake pi's scenario and Node through the login shell.
	write(t, filepath.Join(home, ".profile"), fmt.Sprintf(`echo "a start file that prints something"
export PATH="%s:$PATH" FAKE_PI_SCENARIO="$HOME/scenario.json" PI_CODING_AGENT_DIR="$HOME/pi"
`, filepath.Dir(node)))

	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("journalctl", "--user", "--no-pager", "-u", s.unit).CombinedOutput()
			t.Logf("the runner's log:\n%s", out)
			logs, _ := filepath.Glob(filepath.Join(s.StateDir, "logs", "*"))
			for _, path := range logs {
				b, _ := os.ReadFile(path)
				t.Logf("%s:\n%s", path, b)
			}
		}
		exec.Command("systemctl", "--user", "stop", s.unit, s.scope("*"), s.slice()).Run()
		exec.Command("systemctl", "--user", "revert", s.slice()).Run() // deletes the limit
		os.RemoveAll(home)
	})
	programtest.BindUnits(s.unit+".service", s.scope("*"), s.slice())
	s.start()
	return s
}

func (s *service) start() {
	s.t.Helper()
	cmd := programtest.Bind(exec.Command("systemd-run", "--user", "--collect", "--quiet", "--unit="+s.unit,
		"--setenv=HOME="+s.home, "--setenv=SHELL=/bin/bash", "--",
		program, "serve", "--state-dir", s.StateDir, "--node", s.node, "--host", s.HostMain, "--pi", s.Pi))
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("systemd-run: %v\n%s", err, out)
	}
	s.eventually("the runner listens", func() bool {
		conn, err := net.Dial("unix", socketPath(s.StateDir))
		if err == nil {
			conn.Close()
		}
		return err == nil
	})
}

func (s *service) stop() {
	s.t.Helper()
	if out, err := exec.Command("systemctl", "--user", "stop", s.unit).CombinedOutput(); err != nil {
		s.t.Fatalf("systemctl stop: %v\n%s", err, out)
	}
}

func (s *service) folder(name string) string {
	s.t.Helper()
	path := filepath.Join(s.home, name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		s.t.Fatal(err)
	}
	return path
}

func (s *service) noFilesOf(session string) {
	s.t.Helper()
	filepath.WalkDir(s.StateDir, func(path string, _ os.DirEntry, _ error) error {
		if strings.HasPrefix(filepath.Base(path), session) {
			s.t.Errorf("remove left %s", path)
		}
		return nil
	})
}

func (s *service) eventually(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("timed out: %s", what)
		}
	}
}

// app is a program connected over the Unix socket.
type app struct {
	s    *service
	conn *net.UnixConn
	ids  int

	mu      sync.Mutex
	own     []map[string]any            // the runner's records
	hosts   map[string][]map[string]any // the hosts' records, by session
	screens map[string]*screen          // by terminal
	badLine string
}

func (s *service) connect() *app {
	s.t.Helper()
	dialed, err := net.Dial("unix", socketPath(s.StateDir))
	if err != nil {
		s.t.Fatal(err)
	}
	conn := dialed.(*net.UnixConn)
	a := &app{s: s, conn: conn, hosts: map[string][]map[string]any{}, screens: map[string]*screen{}}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for r := bufio.NewReader(conn); ; {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var env struct {
				Session, Terminal string
				Rec               map[string]any
			}
			err = json.Unmarshal(line, &env)
			a.mu.Lock()
			if err != nil || env.Rec == nil {
				a.badLine = string(line)
			} else if env.Terminal != "" {
				a.screens[env.Terminal].take(line)
			} else if env.Session != "" {
				a.hosts[env.Session] = append(a.hosts[env.Session], env.Rec)
			} else {
				a.own = append(a.own, env.Rec)
			}
			a.mu.Unlock()
		}
	}()
	s.t.Cleanup(func() {
		conn.CloseWrite()
		<-ended
		conn.Close()
		if a.badLine != "" {
			s.t.Errorf("a line that is not a record: %s", a.badLine)
		}
	})
	return a
}

func (a *app) send(v map[string]any) {
	a.s.t.Helper()
	b, _ := json.Marshal(v)
	if _, err := a.conn.Write(append(b, '\n')); err != nil {
		a.s.t.Fatal(err)
	}
}

// ask sends a request to the runner and returns the answer's error text.
func (a *app) ask(op, session string, folder ...string) string {
	a.s.t.Helper()
	rec := map[string]any{"op": op, "session": session}
	if folder != nil {
		rec["folder"] = folder[0]
	}
	_, err := a.request(rec)
	return err
}

// request sends a request to the runner and returns the answer's data or error text.
func (a *app) request(rec map[string]any) (data any, err string) {
	a.s.t.Helper()
	return a.answer(a.sendRequest(rec))
}

func (a *app) sendRequest(rec map[string]any) (id string) {
	a.s.t.Helper()
	a.ids++
	id = strconv.Itoa(a.ids)
	rec["t"], rec["id"] = "req", id
	a.send(map[string]any{"rec": rec})
	return id
}

func (a *app) answer(id string) (data any, err string) {
	a.s.t.Helper()
	res := a.find("request "+id+" is answered", func(r map[string]any) bool { return r["t"] == "res" && r["id"] == id })
	if res["ok"] == true {
		return res["data"], ""
	}
	return nil, res["error"].(string)
}

func (a *app) must(op, session string, folder ...string) {
	a.s.t.Helper()
	if err := a.ask(op, session, folder...); err != "" {
		a.s.t.Fatalf("%s %s: %s", op, session, err)
	}
}

// find waits for a record of the runner.
func (a *app) find(what string, ok func(map[string]any) bool) (found map[string]any) {
	a.s.t.Helper()
	a.s.eventually(what, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		i := slices.IndexFunc(a.own, ok)
		if i >= 0 {
			found = a.own[i]
		}
		return i >= 0
	})
	return found
}

func (a *app) detached(session string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.own {
		if r["t"] == "detached" && r["session"] == session {
			n++
		}
	}
	return n
}

// list returns the newest list, by session ID.
func (a *app) list() map[string]entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := map[string]entry{}
	for _, r := range slices.Backward(a.own) {
		if r["t"] == "sessions" {
			b, _ := json.Marshal(r["sessions"])
			var entries []entry
			json.Unmarshal(b, &entries)
			for _, e := range entries {
				list[e.ID] = e
			}
			break
		}
	}
	return list
}

// listNow returns the list with what another connection has changed before.
// The runner sends the newest list before each answer.
func (a *app) listNow() map[string]entry {
	a.s.t.Helper()
	a.must("close_saved_sessions", "")
	return a.list()
}

// attach attaches to a session and returns the welcome of its host.
func (a *app) attach(session string) map[string]any {
	a.s.t.Helper()
	a.must("attach", session)
	a.mu.Lock()
	a.hosts[session] = nil
	a.mu.Unlock()
	a.toHost(session, map[string]any{"t": "hello", "v": 2})
	a.s.eventually("the snapshot of "+session, func() bool { return len(a.fromHost(session)) >= 2 })
	return a.fromHost(session)[0]
}

func (a *app) toHost(session string, rec map[string]any) {
	a.s.t.Helper()
	a.send(map[string]any{"session": session, "rec": rec})
}

func (a *app) fromHost(session string) []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.hosts[session])
}

func (a *app) prompt(session, text string) {
	a.s.t.Helper()
	a.toHost(session, map[string]any{"t": "req", "id": "p", "op": "send", "text": text})
}

// timeline returns the session's phase and the texts of its messages, built from the records since
// the last attach.
func (a *app) timeline(session string) (phase string, texts []string) {
	var ids []string
	items := map[string]string{}
	for _, r := range a.fromHost(session) {
		if state, ok := r["state"].(map[string]any); ok && state["phase"] != nil {
			phase = state["phase"].(string)
		}
		if r["t"] == "snapshot" {
			ids = nil
		}
		for _, list := range []any{r["items"], r["upsert"]} {
			list, _ := list.([]any)
			for _, it := range list {
				it := it.(map[string]any)
				if it["kind"] != "user" && it["kind"] != "assistant" {
					continue
				}
				id := it["id"].(string)
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
				items[id] = it["text"].(string)
			}
		}
	}
	for _, id := range ids {
		texts = append(texts, items[id])
	}
	return phase, texts
}

// idleWith waits until the session is idle with exactly these messages.
func (a *app) idleWith(session string, want ...string) {
	a.s.t.Helper()
	var phase string
	var texts []string
	defer func() {
		if a.s.t.Failed() {
			a.s.t.Logf("%s is %s with %q", session, phase, texts)
		}
	}()
	a.s.eventually(session+" is idle with all messages", func() bool {
		phase, texts = a.timeline(session)
		return phase == "idle" && slices.Equal(texts, want)
	})
}

func (a *app) answering(session string) {
	a.s.t.Helper()
	a.s.eventually(session+" is answering", func() bool {
		_, texts := a.timeline(session)
		return len(texts) > 0 && strings.HasPrefix(texts[len(texts)-1], "word00")
	})
}

func hostPid(welcome map[string]any) int {
	return int(welcome["host"].(map[string]any)["pid"].(float64))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionLifecycle(t *testing.T) {
	s := newService(t)
	folder := s.folder("project")
	a := s.connect()
	welcome := a.find("the welcome", func(map[string]any) bool { return true })
	if welcome["t"] != "welcome" || welcome["v"] != 2.0 || welcome["version"] != "dev" {
		t.Errorf("the first record is %v", welcome)
	}

	for folder, want := range map[string]string{
		"project":                         "not a full path",
		filepath.Join(s.home, "none"):     "does not exist",
		filepath.Join(s.home, ".profile"): "not a folder",
	} {
		if err := a.ask("start", "one", folder); !strings.Contains(err, want) {
			t.Errorf("start in %s: %q, want %q", folder, err, want)
		}
	}
	if err := a.ask("start", "../one", folder); err == "" {
		t.Error("an ID with a path was taken")
	}
	if n := len(a.list()); n != 0 {
		t.Errorf("%d sessions are left of the failed starts", n)
	}

	a.must("start", "one", "~/project")
	created := a.list()["one"].Created
	if age := time.Since(created); age < 0 || age > time.Minute {
		t.Errorf("the session is from %v", created)
	}
	if e := a.list()["one"]; e.Folder != folder || !e.Open || !e.Running {
		t.Errorf("after start: %+v", e)
	}
	pid := hostPid(a.attach("one"))
	a.must("start", "one", folder)
	if again := hostPid(a.attach("one")); again != pid {
		t.Errorf("a repeated start replaced the host %d with %d", pid, again)
	}
	if err := a.ask("start", "one", s.home); !strings.Contains(err, "another folder") {
		t.Errorf("start in another folder: %q", err)
	}

	a.prompt("one", "hello")
	a.idleWith("one", "hello", words)
	s.eventually("the list has the title and the phase", func() bool {
		e := a.list()["one"]
		return e.Title != nil && *e.Title == "hello" && e.Phase != nil && *e.Phase == "idle"
	})

	a.must("close", "one")
	if e := a.list()["one"]; e.Open || e.Running || e.Phase != nil || *e.Title != "hello" || !e.Created.Equal(created) {
		t.Errorf("after close: %+v", e)
	}
	s.eventually("the app hears that the host is gone", func() bool { return a.detached("one") == 1 })
	if s.inScope(pid, "one") {
		t.Error("the host runs after close")
	}
	if err := a.ask("attach", "one"); !strings.Contains(err, "does not run") {
		t.Errorf("attach to a closed session: %q", err)
	}
	a.must("start", "one", folder) // a late repeat
	if a.list()["one"].Open {
		t.Error("a repeated start opened a closed session")
	}

	a.must("open", "one")
	a.attach("one")
	a.idleWith("one", "hello", words) // the same pi session

	write(t, filepath.Join(s.folder("state/attachments/one"), "picture.png"), "")
	write(t, filepath.Join(s.folder("state/images/one"), "picture.png"), "")
	write(t, filepath.Join(s.folder("state/messages"), "one.jsonl"), "")
	a.must("remove", "one")
	a.must("remove", "one")
	if n := len(a.list()); n != 0 {
		t.Errorf("%d sessions after remove", n)
	}
	s.noFilesOf("one")
	if files, _ := filepath.Glob(filepath.Join(s.home, "pi", "sessions", "*", "*.jsonl")); len(files) != 1 {
		t.Errorf("pi's session files after remove: %v", files)
	}
}

func TestRunGoesOnWithoutTheRunner(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "one", s.folder("project"))
	pid := hostPid(a.attach("one"))
	a.prompt("one", "hello")
	a.answering("one")

	// As an update does: systemd ends the service and all that belongs to it.
	s.stop()
	if phase, _ := a.timeline("one"); phase != "working" {
		t.Fatalf("the run was over before the runner stopped: %s", phase)
	}
	s.start()

	b := s.connect()
	s.eventually("the runner finds the host again", func() bool { return b.list()["one"].Running })
	if again := hostPid(b.attach("one")); again != pid {
		t.Errorf("the host is %d, and was %d", again, pid)
	}
	if phase, texts := b.timeline("one"); phase != "working" {
		t.Errorf("the run did not last until the runner was back: %s, %q", phase, texts)
	}
	b.idleWith("one", "hello", words)
	b.must("close", "one") // also a host of the runner before
	if s.inScope(pid, "one") {
		t.Error("the host runs after close")
	}
}

func TestTwoAppsFollowDifferentSessions(t *testing.T) {
	s := newService(t)
	a, b := s.connect(), s.connect()
	a.must("start", "one", s.folder("one"))
	b.must("start", "two", s.folder("two"))
	a.attach("one")
	b.attach("two")
	a.prompt("one", "from a")
	b.prompt("two", "from b")
	a.idleWith("one", "from a", words)
	b.idleWith("two", "from b", words)
	if len(a.fromHost("two")) != 0 || len(b.fromHost("one")) != 0 {
		t.Error("an app got records of a session that it did not attach to")
	}
	for _, x := range []*app{a, b} {
		s.eventually("both apps have both sessions", func() bool { return len(x.list()) == 2 })
	}

	// One app can also follow both, and stop following one.
	a.attach("two")
	a.idleWith("two", "from b", words)
	a.must("detach", "two")
	before := len(a.fromHost("two"))
	b.toHost("two", map[string]any{"t": "req", "id": "n", "op": "set_name", "name": "renamed"})
	s.eventually("the list has the new name", func() bool {
		e := a.list()["two"]
		return e.Title != nil && *e.Title == "renamed"
	})
	if len(a.fromHost("two")) != before || a.detached("two") != 0 {
		t.Error("the app still got records after detach")
	}
}

func TestHostThatEndsByItself(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "one", s.folder("project"))
	pid := hostPid(a.attach("one"))
	syscall.Kill(pid, syscall.SIGKILL)
	s.eventually("the app hears that the host is gone", func() bool { return a.detached("one") == 1 })
	s.eventually("the list shows it", func() bool {
		e := a.list()["one"]
		return e.Open && !e.Running && e.Phase == nil
	})
	a.prompt("one", "lost")
	s.eventually("the app hears that nobody got its record", func() bool { return a.detached("one") == 2 })
	a.must("open", "one")
	if again := hostPid(a.attach("one")); again == pid {
		t.Error("open did not start another host")
	}

	syscall.Kill(hostPid(a.fromHost("one")[0]), syscall.SIGKILL)
	s.eventually("the app hears that the second host is gone", func() bool { return a.detached("one") == 3 })
	a.must("remove", "one")
	s.noFilesOf("one")
}

func TestHostThatDoesNotStart(t *testing.T) {
	s := newService(t)
	s.stop()
	main := s.HostMain
	s.HostMain = filepath.Join(s.home, "broken.ts")
	write(t, s.HostMain, `throw new Error("broken on purpose");`)
	s.start()
	a := s.connect()
	if err := a.ask("start", "one", s.home); !strings.Contains(err, "broken on purpose") {
		t.Errorf("start: %q", err)
	}
	if n := len(a.list()); n != 0 {
		t.Errorf("%d sessions are left of the failed start", n)
	}

	s.stop()
	s.HostMain = main
	s.start()
	b := s.connect()
	b.must("start", "one", s.home)
	b.must("close", "one")
	os.WriteFile(filepath.Join(s.home, ".profile"), []byte("exit 3\n"), 0o600)
	if err := b.ask("open", "one"); !strings.Contains(err, "login shell") {
		t.Errorf("open: %q", err)
	}
	if e := b.list()["one"]; e.Open {
		t.Error("a session whose host did not start is open")
	}
}

// savedSession writes a session file as pi does, and returns its path.
func (s *service) savedSession(name, folder string, texts ...string) string {
	s.t.Helper()
	lines := []any{map[string]any{"type": "session", "version": 3, "id": name, "timestamp": "2026-01-02T03:04:05.000Z", "cwd": folder}}
	for i, text := range texts {
		var parent any
		if i > 0 {
			parent = fmt.Sprintf("m%d", i-1)
		}
		lines = append(lines, map[string]any{"type": "message", "id": fmt.Sprintf("m%d", i), "parentId": parent, "timestamp": "2026-01-02T03:04:05.000Z",
			"message": map[string]any{"role": []string{"user", "assistant"}[i%2], "content": []any{map[string]any{"type": "text", "text": text}}}})
	}
	var b strings.Builder
	for _, line := range lines {
		l, _ := json.Marshal(line)
		b.Write(append(l, '\n'))
	}
	path := filepath.Join(s.folder(filepath.Join("pi", "sessions", "--"+name+"--")), name+".jsonl")
	write(s.t, path, b.String())
	return path
}

// listing returns the pids of the processes that list the saved sessions.
func (s *service) listing() []string {
	out, _ := exec.Command("systemctl", "--user", "show", "--property=ControlGroup", "--value", s.unit).Output()
	pids, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimSpace(string(out)), "cgroup.procs"))
	var found []string
	for _, pid := range strings.Fields(string(pids)) {
		b, _ := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		if strings.HasSuffix(string(b), "\x00sessions\x00") {
			found = append(found, pid)
		}
	}
	return found
}

func TestResumeSavedSession(t *testing.T) {
	s := newService(t)
	folder := s.folder("project")
	parser := s.savedSession("parser", folder, "Fix the parser", "The tokenizer was wrong.")
	docs := s.savedSession("docs", folder, "Write the docs", "Done.")
	gone := s.savedSession("gone", filepath.Join(s.home, "gone"), "In a folder that went", "Fine.")
	a := s.connect()

	find := func(a *app, query string) (paths []string) {
		t.Helper()
		for {
			data, err := a.request(map[string]any{"op": "saved_sessions", "query": query})
			if err != "" {
				t.Fatal(err)
			}
			paths = nil
			for _, row := range data.(map[string]any)["sessions"].([]any) {
				paths = append(paths, row.(map[string]any)["path"].(string))
			}
			if data.(map[string]any)["loading"] == nil {
				return paths
			}
		}
	}
	if got := find(a, "TOKENIZER"); !slices.Equal(got, []string{parser}) {
		t.Errorf("the search found %q", got)
	}
	if got := len(find(a, "")); got != 3 {
		t.Errorf("the list has %d sessions, want 3", got)
	}
	first := s.listing()
	if len(first) != 1 {
		t.Fatalf("%d processes list the sessions, want one for both requests", len(first))
	}
	pid, _ := strconv.Atoi(first[0])
	syscall.Kill(pid, syscall.SIGKILL)
	s.eventually("the process has ended", func() bool { return len(s.listing()) == 0 })
	s.eventually("another process answers", func() bool {
		_, err := a.request(map[string]any{"op": "saved_sessions"})
		return err == ""
	})
	if _, err := a.request(map[string]any{"op": "close_saved_sessions"}); err != "" {
		t.Error(err)
	}
	if n := len(s.listing()); n != 0 {
		t.Errorf("%d processes list the sessions after the close", n)
	}
	b := s.connect()
	find(b, "")
	b.conn.CloseWrite()
	s.eventually("the process ends with the connection", func() bool { return len(s.listing()) == 0 })

	start := func(id, folder, file string) string {
		t.Helper()
		_, err := a.request(map[string]any{"op": "start", "session": id, "folder": folder, "file": file})
		return err
	}
	if err := start("one", filepath.Join(s.home, "gone"), gone); !strings.Contains(err, "does not exist") {
		t.Errorf("a session whose folder is gone: %q", err)
	}
	if err := start("one", folder, parser+".none"); !strings.Contains(err, "could not read the saved session") {
		t.Errorf("a session whose file is gone: %q", err)
	}
	if n := len(a.list()); n != 0 {
		t.Errorf("%d sessions are left of the failed starts", n)
	}
	if err := start("one", folder, parser); err != "" {
		t.Fatal(err)
	}
	a.attach("one")
	a.idleWith("one", "Fix the parser", "The tokenizer was wrong.")
	if e := a.list()["one"]; e.File == nil || *e.File != parser || e.Title == nil || *e.Title != "Fix the parser" {
		t.Errorf("the list has %+v", e)
	}

	// An extension can put pi on another session, and the entry then follows it.
	a.must("close", "one")
	chat := filepath.Join(s.StateDir, "chats", "one.json")
	text, err := os.ReadFile(chat)
	if err != nil {
		t.Fatal(err)
	}
	write(t, chat, strings.ReplaceAll(string(text), parser, docs))
	a.must("open", "one")
	a.attach("one")
	a.idleWith("one", "Write the docs", "Done.")
	if e := a.list()["one"]; e.File == nil || *e.File != docs {
		t.Errorf("the list has %+v", e)
	}
}

// A person types, closes the list and opens it again, all faster than the answers come.
// The newest search always gets its answer.
func TestSearchesInOrder(t *testing.T) {
	s := newService(t)
	folder := s.folder("project")
	for i := range 20 {
		s.savedSession(fmt.Sprintf("s%d", i), folder, fmt.Sprintf("Task %d", i), strings.Repeat("words ", 5000))
	}
	a := s.connect()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	for range 10 {
		for range random.IntN(12) {
			if random.IntN(4) == 0 {
				a.sendRequest(map[string]any{"op": "close_saved_sessions"})
			} else {
				a.sendRequest(map[string]any{"op": "saved_sessions", "query": strconv.Itoa(random.IntN(20)), "refresh": random.IntN(2) == 0})
			}
		}
		if _, err := a.answer(a.sendRequest(map[string]any{"op": "saved_sessions", "query": "task"})); err != "" {
			t.Fatal(err)
		}
	}
	for i := range a.ids {
		a.answer(strconv.Itoa(i + 1))
	}
	if n := len(s.listing()); n != 1 {
		t.Errorf("%d processes list the sessions, want 1", n)
	}
}

func TestNoNetworkPort(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "one", s.folder("project"))
	a.attach("one")
	out, err := exec.Command("systemctl", "--user", "show", "--property=MainPID", "--value", s.unit).Output()
	if err != nil {
		t.Fatal(err)
	}
	unix, err := os.ReadFile("/proc/net/unix")
	if err != nil {
		t.Fatal(err)
	}
	fds := filepath.Join("/proc", strings.TrimSpace(string(out)), "fd")
	entries, err := os.ReadDir(fds)
	if err != nil {
		t.Fatal(err)
	}
	sockets := 0
	for _, e := range entries {
		target, _ := os.Readlink(filepath.Join(fds, e.Name()))
		if inode, ok := strings.CutPrefix(target, "socket:["); ok {
			sockets++
			if !strings.Contains(string(unix), " "+strings.TrimSuffix(inode, "]")) {
				t.Errorf("the runner has a socket that is not a Unix socket: %s", target)
			}
		}
	}
	if sockets < 3 { // its own, the app's and the host's
		t.Errorf("found only %d sockets", sockets)
	}
	if info, err := os.Stat(filepath.Join(s.StateDir, "sockets")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the folder of the sockets: %v, %v", info.Mode(), err)
	}
}

// Operations in any order leave the list as they should, for two apps and also after a restart of
// the runner.
func TestRandomOperations(t *testing.T) {
	s := newService(t)
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	apps := []*app{s.connect(), s.connect()}
	want := map[string]bool{} // whether a session is open
	for step := range 40 {
		id := []string{"one", "two", "three"}[random.IntN(3)]
		a := apps[random.IntN(2)]
		isOpen, exists := want[id]
		op := []string{"start", "open", "close", "remove", "attach", "detach", "restart"}[random.IntN(7)]
		t.Logf("%d: %s %s", step, op, id)
		ok := true
		switch op {
		case "restart":
			s.stop()
			s.start()
			apps = []*app{s.connect(), s.connect()}
		case "start":
			if !exists {
				want[id] = true
			}
		case "open", "close":
			ok = exists
			if exists {
				want[id] = op == "open"
			}
		case "remove":
			delete(want, id)
		case "attach":
			ok = isOpen
		}
		if op != "restart" {
			if err := a.ask(op, id, s.home); (err == "") != ok {
				t.Fatalf("%s %s: %q", op, id, err)
			}
		}
		for _, a := range apps {
			got := map[string]bool{}
			s.eventually(fmt.Sprintf("the list is %v", want), func() bool {
				clear(got)
				for id, e := range a.list() {
					if e.Open != e.Running {
						return false
					}
					got[id] = e.Open
				}
				return maps.Equal(got, want)
			})
		}
	}
}

func TestProjectOfAFolder(t *testing.T) {
	real, home := t.TempDir(), filepath.Join(t.TempDir(), "home")
	if err := errors.Join(os.Symlink(real, home), os.Mkdir(filepath.Join(real, "projects"), 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for folder, want := range map[string]string{
		home + "/projects/shop":             "shop",
		home + "/projects/shop/api":         "shop",
		home + "/projects/shop/api/src":     "shop",
		real + "/projects/shop/api":         "shop",
		home + "/projects/shop-old/api":     "shop-old",
		home + "/projects":                  "",
		home + "/projects-old/shop":         "",
		home + "/work/projects/shop":        "",
		home + "/shop":                      "",
		"/elsewhere" + home + "/projects/x": "",
	} {
		if got := projectOf(folder, projectFolders()); got != want {
			t.Errorf("%s is in %q, want %q", folder, got, want)
		}
	}
}
