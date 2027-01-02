package dockertest

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

const image = "postgres:17-alpine"

func start() (container string, stop func(), err error) {
	return Start([]string{"POSTGRES_PASSWORD=test"}, []string{"--tmpfs", "/var/lib/postgresql/data", "--env", "POSTGRES_PASSWORD"}, image, "postgres")
}

// TestMain is also the program that TestKilled kills.
func TestMain(m *testing.M) {
	if os.Getenv("START_AND_WAIT") == "" {
		os.Exit(m.Run())
	}
	container, _, err := start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(container)
	time.Sleep(time.Minute)
}

func exists(container string) bool {
	return exec.Command("docker", "inspect", container).Run() == nil
}

func TestStop(t *testing.T) {
	container, stop, err := start()
	if err != nil {
		t.Fatal(err)
	}
	if !exists(container) {
		t.Errorf("%s does not run", container)
	}
	stop()
	if exists(container) {
		t.Errorf("%s is left", container)
	}
}

func TestStopIsNotKept(t *testing.T) {
	container, _, err := start()
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		runtime.GC()
		time.Sleep(500 * time.Millisecond)
	}
	if !exists(container) {
		t.Errorf("%s has ended", container)
	}
}

func TestKilled(t *testing.T) {
	program := exec.Command(os.Args[0])
	program.Env = append(os.Environ(), "START_AND_WAIT=yes")
	program.Stderr = os.Stderr
	stdout, err := program.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	program.Process.Kill()
	program.Wait()
	if err != nil {
		t.Fatal(err)
	}
	container := strings.TrimSpace(line)
	for deadline := time.Now().Add(20 * time.Second); exists(container); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			exec.Command("docker", "rm", "--force", "--volumes", container).Run()
			t.Fatalf("%s still runs", container)
		}
	}
}

func TestStartFails(t *testing.T) {
	if container, _, err := Start(nil, []string{"--no-such-option"}, image); err == nil {
		t.Errorf("%s has started", container)
	}
	if container, _, err := StartMachine([]string{"--no-such-option"}, image); err == nil || !strings.Contains(err.Error(), "exit status") {
		t.Errorf("%s: %v", container, err)
	}
}
