// Command hyperspanner-proxmox creates and controls machines on Proxmox VE.
// It reads one request from its input, and writes one answer to its output. See server/docs/backend.md.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ainvil/hyperspanner/server/internal/proxmox"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !proxmox.Run(ctx, os.Getenv, os.Stdin, os.Stdout, os.Stderr) {
		os.Exit(1)
	}
}
