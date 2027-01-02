// Package programtest ends the programs that tests start, also if something kills the test program.
package programtest

import (
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

// This shell runs beside the test program, which holds its input open. Each line of the input names a unit.
// The shell leads a process group, which the programs of the tests join. Once its input closes, it ends these programs.
// Only then does it stop the units, since a runner that still runs could start another one.
const untilInputCloses = `while read -r unit; do
	units="$units $unit"
	case $unit in *.slice) slices="$slices $unit" ;; esac
done
trap "" TERM
kill -TERM 0
tries=0
while left=$(pgrep -g $$) && [ "$left" != $$ ] && [ $tries -lt 100 ]; do
	tries=$((tries + 1))
	sleep 0.1
done
for pid in $left; do
	[ $pid = $$ ] || kill -KILL $pid
done
set -f # systemctl reads the patterns
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
[ -z "$units" ] || systemctl --user stop $units
[ -z "$slices" ] || systemctl --user revert $slices # the runner has set a limit for them`

type shell struct {
	group int
	units io.Writer // Go closes it once nothing refers to it any more
}

var startedShell = sync.OnceValue(func() shell {
	cmd := exec.Command("/bin/sh", "-c", untilInputCloses)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl+C in a terminal reaches the group of the test program
	units, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		panic(fmt.Errorf("the shell that ends the tests' programs: %w", err))
	}
	return shell{cmd.Process.Pid, units}
})

// Bind has a command that has not started yet end with this process, however that ends.
// The command stays a child of this process, so a test can end it earlier.
// What it starts ends too, except in a process group of its own.
func Bind(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: startedShell().group}
	return cmd
}

// BindUnits has units of the systemd user manager end with this process, also those that start later.
// A name can be a pattern of systemctl. Slices also lose the limits that the runner has set for them.
func BindUnits(names ...string) {
	if _, err := io.WriteString(startedShell().units, strings.Join(names, "\n")+"\n"); err != nil {
		panic(fmt.Errorf("the shell that ends the tests' programs: %w", err))
	}
}
