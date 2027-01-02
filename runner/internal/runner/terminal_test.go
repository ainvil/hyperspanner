package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// screen is what an app shows of a terminal.
type screen struct {
	a      *app
	id     string
	stuck  bool // it does not acknowledge what it gets
	output []byte
	got    int // in all
	resets int
	size   terminalSize
}

// take is for the goroutine that reads the app's connection, which holds the lock.
func (v *screen) take(line []byte) {
	var env struct {
		Rec struct {
			outputRecord
			terminalSize
		}
	}
	if err := json.Unmarshal(line, &env); err != nil {
		v.a.badLine = string(line)
		return
	}
	switch rec := env.Rec; rec.T {
	case "size":
		v.size = rec.terminalSize
	case "output":
		if rec.Reset {
			v.output, v.resets = nil, v.resets+1
		}
		v.output = append(v.output, rec.Data...)
		v.got += len(rec.Data)
		if !v.stuck {
			fmt.Fprintf(v.a.conn, `{"terminal":"%s","rec":{"t":"ack","bytes":%d}}`+"\n", v.id, len(rec.Data))
		}
	}
}

func (v *screen) send(rec map[string]any) {
	v.a.s.t.Helper()
	v.a.send(map[string]any{"terminal": v.id, "rec": rec})
}

func (v *screen) types(text string) {
	v.a.s.t.Helper()
	v.send(map[string]any{"t": "input", "text": text})
}

func (v *screen) text() string {
	v.a.mu.Lock()
	defer v.a.mu.Unlock()
	return string(v.output)
}

func (v *screen) shows(texts ...string) {
	v.a.s.t.Helper()
	defer func() {
		if v.a.s.t.Failed() {
			v.a.s.t.Logf("the terminal shows %q", tail([]byte(v.text())))
		}
	}()
	v.a.s.eventually(fmt.Sprintf("the terminal %s shows %q", v.id, texts), func() bool {
		text := v.text()
		return !slices.ContainsFunc(texts, func(want string) bool { return !strings.Contains(text, want) })
	})
}

// runs has the shell run a command and returns once it has ended. The mark that the terminal then shows is not in the command.
func (v *screen) runs(command string) {
	v.a.s.t.Helper()
	n := strconv.Itoa(rand.IntN(1e9))
	v.types(command + "; echo done-''" + n + "\r")
	v.shows("done-" + n)
}

func (a *app) terminalRequest(op, id string, more map[string]any) string {
	a.s.t.Helper()
	rec := map[string]any{"op": op, "terminal": id}
	for name, value := range more {
		rec[name] = value
	}
	_, err := a.request(rec)
	return err
}

func (a *app) mustTerminal(op, id string, more map[string]any) {
	a.s.t.Helper()
	if err := a.terminalRequest(op, id, more); err != "" {
		a.s.t.Fatalf("%s %s: %s", op, id, err)
	}
}

// watch attaches to a terminal.
func (a *app) watch(id string) *screen {
	a.s.t.Helper()
	v := &screen{a: a, id: id}
	a.mu.Lock()
	a.screens[id] = v
	a.mu.Unlock()
	a.mustTerminal("attach_terminal", id, nil)
	a.s.eventually("the first output of "+id, func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return v.resets == 1 && v.size.Cols > 0
	})
	return v
}

func (a *app) openTerminal(id string, more map[string]any) *screen {
	a.s.t.Helper()
	a.mustTerminal("open_terminal", id, more)
	return a.watch(id)
}

// terminals returns the newest list.
func (a *app) terminals() (ids []string, entries map[string]terminalEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries = map[string]terminalEntry{}
	for _, r := range slices.Backward(a.own) {
		if r["t"] == "terminals" {
			b, _ := json.Marshal(r["terminals"])
			var list []terminalEntry
			json.Unmarshal(b, &list)
			for _, e := range list {
				ids = append(ids, e.ID)
				entries[e.ID] = e
			}
			break
		}
	}
	return ids, entries
}

func (a *app) listsTerminals(want ...string) {
	a.s.t.Helper()
	a.s.eventually(fmt.Sprintf("the list has the terminals %q", want), func() bool {
		ids, _ := a.terminals()
		return slices.Equal(ids, want)
	})
}

// nothingLeft waits until no process and no file of a terminal is left.
func (s *service) nothingLeft(id string) {
	s.t.Helper()
	s.eventually("nothing of the terminal "+id+" is left", func() bool {
		return len(s.scopes()[terminalScope(id)]) == 0 && !exists(terminalPath(s.StateDir, id)) && !exists(terminalSocket(s.StateDir, id))
	})
}

func (s *service) hasLost(a *app, id string) {
	s.t.Helper()
	a.find("the app hears that the terminal is gone", func(r map[string]any) bool { return r["t"] == "detached" && r["terminal"] == id })
}

func TestTerminalFolders(t *testing.T) {
	s := newService(t)
	// The path of the terminal's own folder can be a link.
	repo := s.repo("projects/x")
	s.script(filepath.Join(s.home, "projects"), `echo "FROM_SETUP=of the session" >"$HYPERSPANNER_ENV_FILE"`)
	a := s.connect()
	a.listsTerminals()

	in := func(id, folder string, more map[string]any) *screen {
		t.Helper()
		v := a.openTerminal(id, more)
		v.runs("echo \"in [$(pwd -P)]\"; echo \"[$FROM_SETUP] [$TERM] [$0] [$-]\"; tty")
		v.shows("in ["+folder+"]", "[xterm-256color]", "/dev/pts/")
		return v
	}
	in("home", s.home, map[string]any{"folder": "~"})
	// A signal that the terminal's process ignored would be ignored here too.
	a.screens["home"].runs(`yes | head -1; echo "[${PIPESTATUS[0]}]"`)
	a.screens["home"].shows("[141]")
	in("project", repo, map[string]any{"folder": "~/projects/x", "cols": 100, "rows": 30}).runs("stty size")
	a.screens["project"].shows("30 100")

	a.must("start", "one", repo)
	in("session", repo, map[string]any{"session": "one"})
	// As the agent's commands, it starts in the worktree, with what setup has set.
	worktree := a.worktree("one", repo, "b1", "")
	in("worktree", worktree, map[string]any{"session": "one"}).shows("[of the session]")
	a.listsTerminals("home", "project", "session", "worktree")
	_, entries := a.terminals()
	if e := entries["worktree"]; e.Session != "one" || e.Folder != worktree || e.Created.IsZero() {
		t.Errorf("the list has %+v", e)
	}
	if e := entries["home"]; e.Session != "" || e.Folder != s.home {
		t.Errorf("the list has %+v", e)
	}

	refused := func(id string, more map[string]any, want string) {
		t.Helper()
		if err := a.terminalRequest("open_terminal", id, more); !strings.Contains(err, want) {
			t.Errorf("open_terminal %s %v: the error is %q, and not %q", id, more, err, want)
		}
	}
	refused("new", map[string]any{"folder": "~/nowhere"}, "does not exist")
	refused("new", map[string]any{"folder": "projects"}, "not a full path")
	refused("new", nil, "not a full path")
	refused("new", map[string]any{"session": "two"}, errNoSession.Error())
	refused("new", map[string]any{"session": "one", "folder": "~"}, "not in both")
	refused("../new", map[string]any{"folder": "~"}, errBadTerminalID.Error())
	if err := a.terminalRequest("attach_terminal", "new", nil); err != errNoTerminal.Error() {
		t.Errorf("attaching to no terminal gives %q", err)
	}
	a.send(map[string]any{"terminal": "new", "rec": map[string]any{"t": "input", "text": "x"}})
	s.hasLost(a, "new")

	// Archiving deletes the worktree, and nothing may go on in it.
	a.mustTerminal("open_terminal", "inside", map[string]any{"folder": worktree})
	a.must("archive", "one")
	a.listsTerminals("home", "project", "session")
	s.nothingLeft("worktree")
	refused("new", map[string]any{"session": "one"}, errArchived.Error())
}

func TestTerminalGoesOn(t *testing.T) {
	s := newService(t)
	a, b := s.connect(), s.connect()
	one := a.openTerminal("one", map[string]any{"folder": "~"})
	secret := "s3cret-" + strconv.Itoa(rand.IntN(1e9))
	one.runs("kept=" + secret + "; echo $kept")

	// A repeat does nothing, and a second client has the same terminal.
	a.mustTerminal("open_terminal", "one", map[string]any{"folder": "~"})
	two := b.watch("one")
	two.runs("echo from-two")
	one.shows("from-two")
	one.send(map[string]any{"t": "size", "cols": 91, "rows": 17})
	s.eventually("both clients know the size", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		b.mu.Lock()
		defer b.mu.Unlock()
		return one.size == terminalSize{91, 17} && two.size == one.size
	})
	two.runs("stty size")
	two.shows("17 91")
	one.send(map[string]any{"t": "size", "cols": 0, "rows": 0}) // such as of a panel that is hidden
	b.mustTerminal("detach_terminal", "one", nil)

	// More than it keeps, in the second screen.
	one.runs(`printf '\033[?1049h\033[?25l'; seq 200000`)
	a.conn.CloseWrite()
	s.eventually("the client has left", func() bool { _, err := a.conn.Write([]byte("\n")); return err != nil })
	two = b.watch("one")
	two.shows("\r\n200000\r\n")
	if text := two.text(); !strings.HasPrefix(text, "\x1b[?25l\x1b[?1049h") || len(text) < keptOutput || len(text) > 3*keptOutput {
		t.Errorf("the client gets %d bytes that start with %q", len(text), text[:min(50, len(text))])
	}
	two.runs("(sleep 3; echo meanwhile) & true")

	s.stop()
	time.Sleep(3 * time.Second)
	s.start()
	c := s.connect()
	c.listsTerminals("one")
	three := c.watch("one")
	three.shows("meanwhile")
	three.runs("echo [$kept]; stty size")
	three.shows("["+secret+"]", "17 91")

	// What a terminal shows is in no log and in no file.
	filepath.WalkDir(s.StateDir, func(path string, e os.DirEntry, _ error) error {
		if e.Type().IsRegular() && strings.Contains(read(t, path), secret) {
			t.Errorf("%s has what was typed", path)
		}
		return nil
	})
	out, err := exec.Command("journalctl", "--user", "--no-pager", "-u", s.unit, "-u", s.scope(terminalScope("one"))).CombinedOutput()
	if err != nil || strings.Contains(string(out), secret) {
		t.Errorf("the log has what was typed, or cannot be read: %v", err)
	}
}

func TestEndOfATerminal(t *testing.T) {
	s := newService(t)
	a := s.connect()
	leaves := "nohup sleep 1000 >/dev/null 2>&1 & setsid sleep 1000 & sh -c 'trap \"\" HUP TERM; sleep 1000' &"
	begin := func(id string) *screen {
		t.Helper()
		v := a.openTerminal(id, map[string]any{"folder": "~"})
		v.runs(leaves + " true")
		a.listsTerminals(id)
		return v
	}
	gone := func(id string) {
		t.Helper()
		s.hasLost(a, id)
		if ids, _ := a.terminals(); slices.Contains(ids, id) && id != "killed" {
			t.Error("the client loses the terminal before it is off the list")
		}
		a.listsTerminals()
		s.nothingLeft(id)
	}

	v := begin("exits")
	v.types("echo the-''end; exit\r")
	v.shows("the-end")
	gone("exits")

	begin("closed")
	a.mustTerminal("close_terminal", "closed", nil)
	if left := s.scopes()[terminalScope("closed")]; len(left) > 0 {
		t.Errorf("after the answer, there is still %v", left)
	}
	gone("closed")
	a.mustTerminal("close_terminal", "closed", nil) // a repeat

	// The shell hears that its terminal ends, and so can a program in it.
	v = a.openTerminal("closed", map[string]any{"folder": "~"})
	v.runs("trap 'echo shell >>~/heard; exit' HUP")
	v.types("bash -c 'trap \"echo program >>~/heard; exit\" HUP; echo re\"\"ady; while :; do sleep 0.1; done'\r")
	v.shows("ready")
	a.mustTerminal("close_terminal", "closed", nil)
	if heard := read(t, filepath.Join(s.home, "heard")); !strings.Contains(heard, "shell") || !strings.Contains(heard, "program") {
		t.Errorf("only these have heard of the end: %q", heard)
	}
	gone("closed")

	begin("killed")
	f, running := s.readTerminal("killed")
	if !running {
		t.Fatal("the terminal does not run")
	}
	exec.Command("kill", "-9", strconv.Itoa(f.Pid)).Run()
	gone("killed")

	// The machine stops and starts again.
	begin("off")
	s.stop()
	exec.Command("systemctl", "--user", "kill", "--signal=KILL", s.scope(terminalScope("off"))).Run()
	s.start()
	a = s.connect()
	a.listsTerminals()
	s.nothingLeft("off")
	v = a.openTerminal("off", map[string]any{"folder": "~"}) // the ID is free again
	v.runs("true")

	// A shell that cannot start.
	s.stop()
	write(t, filepath.Join(s.home, ".profile"), "exit 3")
	s.start()
	a = s.connect()
	a.mustTerminal("close_terminal", "off", nil)
	a.terminalRequest("open_terminal", "short", map[string]any{"folder": "~"})
	a.listsTerminals()
	s.nothingLeft("short")
}

// memoryOf returns what a process uses, in MiB.
func memoryOf(t *testing.T, pid int) int {
	t.Helper()
	for line := range strings.Lines(read(t, fmt.Sprintf("/proc/%d/status", pid))) {
		var kib int
		if n, _ := fmt.Sscanf(line, "VmRSS: %d kB", &kib); n == 1 {
			return kib / 1024
		}
	}
	t.Fatalf("the process %d has ended", pid)
	return 0
}

func TestEndlessOutput(t *testing.T) {
	s := newService(t)
	a := s.connect()
	a.must("start", "chat", s.home)
	a.attach("chat")
	// The fastest answer of several, since other tests run too.
	answers := func() time.Duration {
		best := time.Hour
		for range 20 {
			began := time.Now()
			a.must("close_saved_sessions", "")
			best = min(best, time.Since(began))
		}
		return best
	}

	v := a.openTerminal("flood", map[string]any{"folder": "~"})
	// One client that does not read at all, and one that does not acknowledge what it has.
	deaf, err := net.Dial("unix", socketPath(s.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	defer deaf.Close()
	fmt.Fprintln(deaf, `{"rec":{"t":"req","id":"1","op":"attach_terminal","terminal":"flood"}}`)
	b := s.connect()
	stuck := b.watch("flood")
	b.mu.Lock()
	stuck.stuck = true
	b.mu.Unlock()

	v.types("yes 'a line that never ends'\r")
	s.eventually("the client gets more than the terminal keeps", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return v.got > 20*keptOutput
	})
	out, err := exec.Command("systemctl", "--user", "show", "--property=MainPID", "--value", s.unit).Output()
	if err != nil {
		t.Fatal(err)
	}
	runner, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	f, _ := s.readTerminal("flood")
	before := [2]int{memoryOf(t, runner), memoryOf(t, f.Pid)}

	a.prompt("chat", "hello")
	a.idleWith("chat", "hello", words)
	if took := answers(); took > 200*time.Millisecond {
		t.Errorf("an answer takes %s", took)
	}
	time.Sleep(2 * time.Second)
	after := [2]int{memoryOf(t, runner), memoryOf(t, f.Pid)}
	t.Logf("MiB of the runner and the terminal: %v, then %v", before, after)
	for i := range after {
		if after[i] > before[i]+30 || after[i] > 150 {
			t.Errorf("the memory grows from %v to %v MiB", before, after)
		}
	}
	b.mu.Lock()
	if stuck.got > outputWindow+4096 || stuck.got == 0 {
		t.Errorf("a client that acknowledges nothing has %d bytes", stuck.got)
	}
	b.mu.Unlock()

	// The person stops it, and each client has the end.
	v.types("\x03")
	v.runs("echo after-''wards")
	v.shows("after-wards")
	b.mu.Lock()
	stuck.stuck = false
	got := stuck.got
	b.mu.Unlock()
	stuck.send(map[string]any{"t": "ack", "bytes": got})
	stuck.shows("after-wards")

	// A program that does not read takes no more than a part of a large input, and the chat goes on.
	v.types("stty raw; sleep 1000\r")
	for range 20 {
		v.types(strings.Repeat("x", 256<<10))
	}
	a.must("close_saved_sessions", "")
	if used := memoryOf(t, f.Pid); used > 150 {
		t.Errorf("the terminal uses %d MiB for its input", used)
	}
	a.mustTerminal("close_terminal", "flood", nil)
}

// The terminal keeps the end of any output, and knows the modes at its start.
func TestKeptOutput(t *testing.T) {
	pieces := []string{"\x1b[?25l", "\x1b[?25h", "\x1b[?1049h", "\x1b[?1049l", "\x1b[?1000;1006h", "\x1b[?1000;1006l", "\x1bc", "\x1b[31mred\x1b[0m", "\n", "é€😀", "x"}
	for seed := range uint64(40) {
		random := rand.New(rand.NewPCG(seed, 1))
		// Some outputs have only long lines, or hardly any sequence.
		long := 1 << random.IntN(20)
		var all []byte
		for len(all) < keptOutput*(1+random.IntN(6)) {
			all = append(all, pieces[random.IntN(len(pieces))]...)
			all = append(all, bytes.Repeat([]byte("."), random.IntN(long))...)
		}
		term := &terminal{modes: terminalModes{}}
		most := 1 << random.IntN(16)
		for rest := all; len(rest) > 0; {
			n := min(len(rest), 1+random.IntN(most))
			term.keep(rest[:n])
			rest = rest[n:]
			if len(term.output) > 2*keptOutput {
				t.Fatalf("seed %d: the terminal keeps %d bytes", seed, len(term.output))
			}
		}
		if !bytes.Equal(term.output, all[term.start:]) || term.start > 0 && len(term.output) < keptOutput-4096 {
			t.Fatalf("seed %d: the terminal keeps %d bytes from %d on, which are not the end", seed, len(term.output), term.start)
		}
		want := terminalModes{}
		for _, change := range regexp.MustCompile(`\x1bc|\x1b\[\?[0-9;]+[hl]`).FindAllString(string(all[:term.start]), -1) {
			want.follow([]byte(change))
		}
		if got := string(term.modes.sequences()); got != string(want.sequences()) {
			t.Errorf("seed %d: the modes are %q, and not %q", seed, got, want.sequences())
		}
		if first := term.output[0]; term.start > 0 && first != '\n' && first != '\x1b' && bytes.ContainsAny(term.output[:4000], "\x1b\n") {
			t.Errorf("seed %d: the output starts with %q", seed, term.output[:min(10, len(term.output))])
		}
	}
}

// Clients come, go and fall behind. One gets a byte without `seen` if none has shown it, and none that is there has got it.
func TestSeenOutput(t *testing.T) {
	type client struct {
		*viewer
		got []int64 // the places of the bytes without an ack, or -1 for one that is not from the output
	}
	for seed := range uint64(10) {
		random := rand.New(rand.NewPCG(seed, 2))
		term := &terminal{modes: terminalModes{}, viewers: map[*viewer]bool{}}
		term.changed = sync.NewCond(&term.mu)
		var clients []*client
		var shown []bool // for each place in the output
		var holders []int
		for range 400 {
			if n := random.IntN(12); n == 0 {
				c := &client{viewer: &viewer{at: -1}}
				term.viewers[c.viewer] = true
				clients = append(clients, c)
				continue
			} else if n < 5 {
				b := bytes.Repeat([]byte("x"), 1+random.IntN(40_000))
				term.keep(b)
				shown = append(shown, make([]bool, len(b))...)
				holders = append(holders, make([]int, len(b))...)
				continue
			}
			if len(clients) == 0 {
				continue
			}
			i := random.IntN(len(clients))
			c := clients[i]
			switch n := random.IntN(8); {
			case n == 0:
				term.leave(c.viewer)
				clients = slices.Delete(clients, i, i+1)
				for _, at := range c.got {
					if at >= 0 {
						holders[at]--
					}
				}
			case n < 4:
				acked := random.IntN(len(c.got) + 1)
				term.ack(c.viewer, acked)
				for _, at := range c.got[:acked] {
					if at >= 0 {
						shown[at] = true
						holders[at]--
					}
				}
				c.got = c.got[acked:]
			case c.at < int64(len(shown)) && c.unacked < outputWindow:
				from := max(c.at, term.start)
				rec := term.next(c.viewer).(outputRecord)
				for range int64(len(rec.Data)) - (c.at - from) {
					c.got = append(c.got, -1)
				}
				for at := from; at < c.at; at++ {
					if want := shown[at] || holders[at] > 0; rec.Seen != want {
						t.Fatalf("seed %d: the output at %d has seen=%v", seed, at, rec.Seen)
					}
					holders[at]++
					c.got = append(c.got, at)
				}
			}
		}
	}
}
