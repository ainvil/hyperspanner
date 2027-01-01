// Command hyperspanner-server signs in people and their apps, and holds the control connection of each app.
// See server/docs/protocol.md.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/ainvil/hyperspanner/server/internal/server"
)

// A build can set the version, with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := server.ReadConfig(os.LookupEnv)
	if err == nil {
		c.Version = version
		err = server.Serve(ctx, c)
	}
	if err != nil {
		slog.Error("the server stops", "error", err)
		os.Exit(1)
	}
}
