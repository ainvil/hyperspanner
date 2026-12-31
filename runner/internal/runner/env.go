package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// loginEnv returns the environment that the user's login shell sets up.
// A user service has a bare one, without the PATH and the keys that pi needs.
func loginEnv() ([]string, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The shell's start files can print something too, so a line marks where the environment begins.
	const mark = "hyperspanner-environment"
	cmd := exec.CommandContext(ctx, shell, "-l", "-c", "echo; echo "+mark+"; env -0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no terminal that a start file could wait for
	cmd.WaitDelay = time.Second                          // a program that a start file left running can hold the output open
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	_, list, found := strings.Cut(stdout.String(), "\n"+mark+"\n")
	if err == nil && !found {
		err = errors.New("it printed no environment")
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the environment of the login shell %s: %w\n%s", shell, err, tail(stderr.Bytes()))
	}
	return strings.Split(strings.TrimSuffix(list, "\x00"), "\x00"), nil
}

// tail returns the end of a program's output, for an error text.
func tail(b []byte) string {
	b = bytes.TrimSpace(b)
	return strings.ToValidUTF8(string(b[max(0, len(b)-2000):]), "")
}
