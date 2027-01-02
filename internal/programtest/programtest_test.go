package programtest

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain is also the program that the test kills.
func TestMain(m *testing.M) {
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))
	}
	unit := os.Getenv("START_UNIT")
	if unit == "" {
		os.Exit(m.Run())
	}
	if err := start(unit); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if os.Getenv("THEN") == "wait" {
		time.Sleep(time.Minute)
	}
}

// start starts a unit, and a program that starts another one. It prints the IDs of these two processes.
func start(unit string) error {
	BindUnits(unit + "-*.service")
	if out, err := exec.Command("systemd-run", "--user", "--collect", "--quiet", "--unit="+unit+"-one", "sleep", "60").CombinedOutput(); err != nil {
		return fmt.Errorf("systemd-run: %w\n%s", err, out)
	}
	program := Bind(exec.Command("sh", "-c", "sleep 60 & echo $$ $!; wait"))
	stdout, err := program.StdoutPipe()
	if err != nil {
		return err
	}
	if err := program.Start(); err != nil {
		return err
	}
	line, err := bufio.NewReader(stdout).ReadString('\n') // both run
	fmt.Print(line)
	return err
}

func TestNothingIsLeft(t *testing.T) {
	for name, then := range map[string]string{"killed": "wait", "ended": "end"} {
		t.Run(name, func(t *testing.T) {
			unit := "hyperspanner-test-" + strings.ToLower(rand.Text())
			t.Cleanup(func() { exec.Command("systemctl", "--user", "stop", unit+"-one").Run() })
			tests := exec.Command(os.Args[0])
			tests.Env = append(os.Environ(), "START_UNIT="+unit, "THEN="+then)
			tests.Stderr = os.Stderr
			stdout, err := tests.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := tests.Start(); err != nil {
				t.Fatal(err)
			}
			var pid, child int
			_, err = fmt.Fscan(bufio.NewReader(stdout), &pid, &child)
			running := func() (n int) {
				if exec.Command("systemctl", "--user", "--quiet", "is-active", unit+"-one").Run() == nil {
					n++
				}
				for _, pid := range []int{pid, child} {
					if syscall.Kill(pid, 0) == nil {
						n++
					}
				}
				return n
			}
			before := 0
			if err == nil && then == "wait" {
				before = running()
				tests.Process.Kill()
			}
			tests.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if then == "wait" && before != 3 {
				t.Fatalf("%d of 3 ran before the kill", before)
			}
			for deadline := time.Now().Add(20 * time.Second); running() > 0; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%d still run", running())
				}
			}
		})
	}
}
