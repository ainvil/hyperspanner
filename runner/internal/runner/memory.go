package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// memoryReserve is what the sessions leave to the rest of the machine, in bytes.
const memoryReserve = 1_000_000_000

// slice is the name of the systemd slice that holds the scopes of all sessions.
// Two runners with state folders of their own never share one.
func (r *Runner) slice() string { return r.unitPrefix() + ".slice" }

// What becomes of the other programs in a scope after Linux has ended one of them for its memory.
const (
	theOthersGoOn = "continue"
	allEndAtOnce  = "kill"
)

// runInScope returns the start of a command that runs a program in a scope of its own in the slice.
// The program and its arguments follow.
func (r *Runner) runInScope(scope, oomPolicy string, properties ...string) []string {
	args := []string{"systemd-run", "--user", "--scope", "--collect", "--quiet",
		"--unit=" + scope, "--property=TimeoutStopSec=10"}
	if r.oomPolicy {
		args = append(args, "--property=OOMPolicy="+oomPolicy)
	}
	// An older systemd lets the others go on, so what must not happen there stays without the limit.
	if r.oomPolicy || oomPolicy == theOthersGoOn {
		args = append(args, "--slice="+r.slice())
	}
	for _, property := range properties {
		args = append(args, "--property="+property)
	}
	return append(args, "--")
}

// endFirst is the start of a command that runs a program which Linux ends before pi and the chat hosts if there is no memory left.
// The program and its arguments follow. The shell becomes the program, which passes the value on to all that it starts.
// The host's extension hyperspanner-memory.ts does the same for what pi starts.
var endFirst = []string{"/bin/sh", "-c", `echo 1000 2>/dev/null >/proc/self/oom_score_adj; exec "$0" "$@"`}

// endAfterCommands has Linux end this program, the MCP server of a session, only after the commands of the agent, and still before pi.
// It got the same value as the commands from the host's extension, so Linux would otherwise end it before a smaller program of a command.
// Where pi did not raise the value, this one must not raise it either.
func endAfterCommands() {
	const path = "/proc/self/oom_score_adj"
	b, err := os.ReadFile(path)
	if err != nil {
		return // not on Linux
	}
	if value, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && value > 900 {
		os.WriteFile(path, []byte("900"), 0) // without it, the server works too
	}
}

// limitMemory limits what all sessions can use together.
// If they need more, Linux ends the largest of the programs with endFirst.
// The error says why there is no limit. The sessions work without one too.
func (r *Runner) limitMemory() error {
	out, err := exec.Command("systemctl", "--user", "show", "--property=Version", "--property=ControlGroup").Output()
	if err != nil {
		return fmt.Errorf("systemctl --user show: %w", err)
	}
	manager := map[string]string{}
	for line := range strings.Lines(string(out)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		manager[name] = value
	}
	r.oomPolicy = systemdVersion(manager["Version"]) >= 253 // an older one refuses the property for a scope

	// Systemd accepts a limit that it cannot set.
	path := filepath.Join("/sys/fs/cgroup", manager["ControlGroup"], "cgroup.controllers")
	if b, err := os.ReadFile(path); err != nil {
		return err
	} else if !strings.Contains(string(b), "memory") {
		return errors.New("the systemd user manager cannot limit memory here")
	}

	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return err
	}
	limit, err := sessionMemory(string(b))
	if err != nil {
		return err
	}
	// With swap, the sessions would first fill it up, and slow the whole machine down.
	memory, swap := "infinity", "infinity"
	if limit > 0 {
		memory, swap = strconv.FormatInt(limit, 10), "0"
	}
	if out, err := exec.Command("systemctl", "--user", "set-property", "--runtime", r.slice(), "MemoryMax="+memory, "MemorySwapMax="+swap).CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl --user set-property: %w: %s", err, tail(out))
	}
	if limit == 0 {
		return errors.New("the machine has less than 2 GB")
	}
	return nil
}

// sessionMemory returns how many bytes the sessions can use on a machine with this /proc/meminfo.
// It is 0 on a machine that is too small for a limit.
func sessionMemory(meminfo string) (int64, error) {
	for line := range strings.Lines(meminfo) {
		var kib int64
		if n, _ := fmt.Sscanf(line, "MemTotal: %d kB", &kib); n == 1 {
			if total := kib * 1024; total >= 2*memoryReserve {
				return total - memoryReserve, nil
			}
			return 0, nil
		}
	}
	return 0, errors.New("/proc/meminfo does not say how much memory the machine has")
}

// systemdVersion returns the number in a version such as "255.4-1ubuntu8", or 0 if there is none.
func systemdVersion(version string) (n int) {
	fmt.Sscanf(version, "%d", &n)
	return n
}
