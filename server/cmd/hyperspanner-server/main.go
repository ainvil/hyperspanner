// Command hyperspanner-server signs in people and their apps, joins the apps to the runners of their machines, and gives
// out the release that lies in the folder release beside this program.
// See server/docs/protocol.md.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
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
		var self string
		if self, err = os.Executable(); err == nil {
			c.Release = filepath.Join(filepath.Dir(self), "release")
			err = server.Serve(ctx, c)
		}
	}
	if err != nil {
		slog.Error("the server stops", "error", err)
		os.Exit(1)
	}
}
