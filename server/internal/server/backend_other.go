//go:build !linux

package server

import "os/exec"

// endWithServer needs Linux, where the server runs for real.
func endWithServer(*exec.Cmd) {}
