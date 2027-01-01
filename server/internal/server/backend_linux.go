package server

import (
	"os/exec"
	"syscall"
)

// endWithServer has the system end the program if the server is killed.
// Otherwise the next start of the server could run a second action for the same machine beside it.
func endWithServer(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
