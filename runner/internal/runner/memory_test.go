package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hog takes memory until Linux ends it, or until it has far more than the limit of the test.
// It first makes sure that it is in the slice of the test, with that limit.
const hog = `
const fs = require("node:fs");
const [slice, limit] = process.argv.slice(2);
const group = fs.readFileSync("/proc/self/cgroup", "utf8").trim().slice("0::".length);
const end = group.indexOf("/" + slice + "/");
if (end < 0) throw new Error("not in the slice: " + group);
const read = (name) => fs.readFileSync("/sys/fs/cgroup" + group.slice(0, end) + "/" + slice + "/" + name, "utf8").trim();
if (Number(read("memory.max")) > Number(limit) || read("memory.swap.max") !== "0") throw new Error("the slice has another limit");
console.log("takes memory");
const taken = [];
while (taken.length * 1e7 < 2 * limit) taken.push(Buffer.alloc(1e7, 1));
console.log("got all the memory");
`

const testLimit = 500_000_000

// hog returns a shell command with the program, which succeeds even if Linux ends the program.
func (s *service) hog() string {
	s.t.Helper()
	path := filepath.Join(s.home, "hog.cjs")
	write(s.t, path, hog)
	return fmt.Sprintf("'%s' '%s' %s %d 2>&1 | cat; echo went on", s.node, path, s.slice(), testLimit)
}

// setLimit replaces the limit that the runner has set when it started.
func (s *service) setLimit() {
	s.t.Helper()
	if out, err := exec.Command("systemctl", "--user", "set-property", "--runtime", s.slice(), fmt.Sprint("MemoryMax=", testLimit), "MemorySwapMax=0").CombinedOutput(); err != nil {
		s.t.Fatalf("systemctl set-property: %v\n%s", err, out)
	}
}

func (s *service) limit() string {
	out, _ := exec.Command("systemctl", "--user", "show", "--property=MemoryMax", "--value", s.slice()).Output()
	return strings.TrimSpace(string(out))
}

func TestMemoryLimit(t *testing.T) {
	s := realPi(t)
	s.stop()
	// Pi is the largest program, and leaves the command less than it has itself.
	ballast := filepath.Join(s.home, "ballast.ts")
	write(t, ballast, "const ballast = Buffer.alloc(1e8, 1);\nexport default () => void ballast.length;\n")
	// Only the session `one` needs the real pi.
	fake, _ := filepath.Abs("../../../host/tests/fake-pi/fake-pi.mjs")
	pi := strings.Replace(read(t, s.Pi), "\n", fmt.Sprintf("\n[ \"$PI_CHAT_ID\" = one ] || exec '%s' \"$@\"\nset -- \"$@\" -e '%s'\n", fake, ballast), 1)
	write(t, s.Pi, pi)
	s.start()
	s.setLimit()
	out, _ := exec.Command("systemctl", "--user", "show", "--property=MainPID", "--value", s.unit).Output()
	runnerPid := string(out)

	a := s.connect()
	a.start("one", "two")
	one, two := hostPid(a.attach("one")), hostPid(a.attach("two"))
	piPid, _ := s.newPi("one", 0)
	command := s.hog()
	step, _ := json.Marshal(args{"command": command})

	a.prompt("two", "hello")
	a.answering("two")
	a.prompt("one", "bash "+string(step))

	var result string
	var slowest time.Duration
	s.eventually("the agent has the result", func() bool {
		start := time.Now()
		a.listNow()
		slowest = max(slowest, time.Since(start))
		h, _ := s.readHost("one")
		if h.SessionFile == nil {
			return false
		}
		b, _ := os.ReadFile(*h.SessionFile)
		for line := range strings.Lines(string(b)) {
			if strings.Contains(line, `"toolResult"`) {
				result = line
			}
		}
		return result != ""
	})
	// Linux may end more than one program of the command, and the text then has their number.
	for _, want := range []string{"takes memory", "went on", "Linux has ended "} {
		if !strings.Contains(result, want) {
			t.Errorf("the result lacks %q: %s", want, result)
		}
	}
	if strings.Contains(result, "got all the memory") {
		t.Error("Linux has not ended the program")
	}
	if slowest > 2*time.Second {
		t.Errorf("the runner took %s to answer", slowest)
	}
	s.eventually("the first session goes on", func() bool { return s.phase("one") == "idle" })
	a.idleWith("two", "hello", words)
	for session, pid := range map[string]int{"one": one, "two": two} {
		if h, running := s.readHost(session); !running || h.Pid != pid {
			t.Errorf("the host of %s has ended", session)
		}
	}
	if pid, _ := s.pi("one"); pid != piPid {
		t.Error("pi has ended")
	}
	// Pi starts its MCP servers itself, and not through a shell.
	if servers := s.mcpServers("one"); len(servers) != 1 {
		t.Errorf("%d MCP servers run", len(servers))
	} else if value := read(t, fmt.Sprintf("/proc/%d/oom_score_adj", servers[0])); value != "900\n" {
		t.Errorf("the value of the MCP server is %q", value)
	}
	if out, _ := exec.Command("systemctl", "--user", "show", "--property=MainPID", "--value", s.unit).Output(); string(out) != runnerPid {
		t.Error("the runner has started again")
	}
}

// mcpServers returns the process IDs of the session's MCP servers.
func (s *service) mcpServers(session string) (pids []int) {
	s.t.Helper()
	for _, p := range s.scopes()[session] {
		if strings.HasPrefix("hyperspanner-runner", p.name) {
			pids = append(pids, p.pid)
		}
	}
	return pids
}

// Linux ends the programs of a command before the MCP server, even if each of them is smaller.
func TestCommandEndsBeforeMCPServer(t *testing.T) {
	s := realPi(t)
	s.setLimit()
	a := s.connect()
	a.start("one")
	a.attach("one")
	piPid, _ := s.newPi("one", 0)
	var servers []int
	s.eventually("the MCP server runs", func() bool {
		servers = s.mcpServers("one")
		return len(servers) == 1
	})

	// Each program holds 5 MB for 5 seconds, in which the others start, and then says so if Linux has not ended it.
	// The MCP server has more than twice as much.
	out := filepath.Join(s.home, "out")
	const size, programs = 5_000_000, testLimit / 5_000_000
	command := fmt.Sprintf(`for i in $(seq %d); do { head -c %d /dev/zero; sleep 5; } | tail -c %[2]d >/dev/null && echo >>'%[3]s.held' & done; wait; echo >'%[3]s'`, programs, size, out)
	step, _ := json.Marshal(args{"command": command})
	a.prompt("one", "bash "+string(step))
	s.eventually("the command ends", func() bool {
		_, err := os.Stat(out)
		return err == nil
	})
	held, _ := os.ReadFile(out + ".held")
	if n := strings.Count(string(held), "\n"); n == programs {
		t.Error("Linux has not ended a program of the command")
	}
	s.eventually("the session goes on", func() bool { return s.phase("one") == "idle" })
	if now := s.mcpServers("one"); !slices.Equal(now, servers) {
		t.Errorf("the MCP server %d has ended, and %d run", servers, now)
	}
	if pid, _ := s.pi("one"); pid != piPid {
		t.Error("pi has ended")
	}
}

// Linux ends the scripts of a session before pi and the chat hosts.
func TestScriptsEndFirst(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	for _, name := range []string{"setup", "start"} {
		s.scriptNamed(s.home, name, "cat /proc/self/oom_score_adj")
	}
	a := s.connect()
	a.must("start", "one", repo)
	a.worktree("one", repo, "b1", "")
	s.newPi("one", 0)
	for _, name := range []string{"setup", "start"} {
		if out := read(t, filepath.Join(s.StateDir, "logs", "one."+name+".out")); out != "1000\n" {
			t.Errorf("the value of the script %s is %q", name, out)
		}
	}
	pi, _ := s.pi("one")
	h, _ := s.readHost("one")
	for what, pid := range map[string]int{"pi": pi, "the chat host": h.Pid} {
		if own := read(t, fmt.Sprintf("/proc/%d/oom_score_adj", pid)); own == "1000\n" {
			t.Errorf("%s has the value of a script", what)
		}
	}
}

// The scripts of a session share the limit. One of them fails if Linux ends one of its programs.
func TestMemoryLimitOfScripts(t *testing.T) {
	s := newService(t)
	s.setLimit()
	repo := s.repo("projects/x")
	s.script(s.home, s.hog())
	a := s.connect()
	a.must("start", "one", repo)
	a.noWorktree("one", repo, "b1", "", "no memory left")
	if out := read(t, filepath.Join(s.StateDir, "logs", "one.setup.out")); out != "takes memory\n" {
		t.Errorf("the script's output is %q", out)
	}
	if !a.listNow()["one"].Running {
		t.Error("the session's host has ended")
	}
}

func TestRunnerSetsMemoryLimit(t *testing.T) {
	s := newService(t)
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		t.Fatal(err)
	}
	n, err := sessionMemory(string(b))
	if err != nil {
		t.Fatal(err)
	}
	want := "infinity"
	if n > 0 {
		want = fmt.Sprint(n)
	}
	if got := s.limit(); got != want {
		t.Errorf("the limit is %s, not %s", got, want)
	}
	s.setLimit()
	s.stop()
	s.start()
	if got := s.limit(); got != want {
		t.Errorf("after a restart, the limit is %s, not %s", got, want)
	}
}

func TestSessionMemory(t *testing.T) {
	for kib, want := range map[int64]int64{
		1_000_000:  0,
		1_953_124:  0, // just below 2 GB
		1_953_125:  1_000_000_000,
		2_014_000:  1_062_336_000, // a virtual machine with 2048 MiB, of which Linux keeps some
		16_000_000: 15_384_000_000,
	} {
		got, err := sessionMemory(fmt.Sprintf("MemTotal:       %d kB\nMemFree:        1 kB\n", kib))
		if err != nil || got != want {
			t.Errorf("with %d KiB: %d, %v", kib, got, err)
		}
	}
	if _, err := sessionMemory("MemFree: 1 kB\n"); err == nil {
		t.Error("no error without MemTotal")
	}
}

func TestSystemdVersion(t *testing.T) {
	for version, want := range map[string]int{"255.4-1ubuntu8.19": 255, "249.11-0ubuntu3": 249, "257": 257, "v258-rc1": 0, "": 0} {
		if got := systemdVersion(version); got != want {
			t.Errorf("%q is %d", version, got)
		}
	}
}

// A container or an older system can lack what the limit needs. Sessions then start as they did before there was a limit.
func TestNoMemoryLimit(t *testing.T) {
	bin := t.TempDir()
	write(t, filepath.Join(bin, "systemctl"), "#!/bin/sh\n[ \"$2\" = show ] || exit 9\necho Version=249.11-0ubuntu3\necho ControlGroup=/no-such-group\n")
	if err := os.Chmod(filepath.Join(bin, "systemctl"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	r := &Runner{Config: Config{StateDir: t.TempDir()}}
	if err := r.limitMemory(); err == nil || !strings.Contains(err.Error(), "no-such-group") {
		t.Errorf("the error is %v", err)
	}
	if command := strings.Join(r.runInScope(r.scope("one"), theOthersGoOn), " "); strings.Contains(command, "OOMPolicy") || !strings.Contains(command, "--slice") {
		t.Errorf("a host would start with %s", command)
	}
	// The older systemd could not end the whole script.
	if command := strings.Join(r.runInScope(r.scope("one"), allEndAtOnce), " "); strings.Contains(command, "OOMPolicy") || strings.Contains(command, "--slice") {
		t.Errorf("a script would start with %s", command)
	}
}
