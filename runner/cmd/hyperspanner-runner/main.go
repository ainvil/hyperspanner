// Command hyperspanner-runner starts chat hosts on this machine, and passes records between them
// and the apps.
// See runner/docs/protocol.md.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/ainvil/hyperspanner/runner/internal/runner"
)

// The build sets the version, with -ldflags "-X main.version=…".
var version = "dev"

const usage = `hyperspanner-runner serve --host <main.ts> [--node <path>] [--pi <path>] [--state-dir <dir>]
  Runs until it is stopped. The chat hosts go on without it.
  --host names the chat host's program, and --node and --pi the programs that run it and that it runs.
  By default, node and pi come from the PATH of the login shell.
hyperspanner-runner connect [--state-dir <dir>]
  Joins its input and output to the running runner.
The default state folder is ~/.local/state/hyperspanner.
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("hyperspanner-runner: ")
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	flags.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	stateDir := flags.String("state-dir", "", "")
	var err error
	switch os.Args[1] {
	case "serve":
		c := runner.Config{Version: version}
		flags.StringVar(&c.HostMain, "host", "", "")
		flags.StringVar(&c.Node, "node", "node", "")
		flags.StringVar(&c.Pi, "pi", "pi", "")
		flags.Parse(os.Args[2:])
		if c.HostMain == "" {
			log.Fatal("serve needs --host")
		}
		if c.HostMain, err = filepath.Abs(c.HostMain); err == nil {
			c.StateDir = stateFolder(*stateDir)
			// Systemd's commands need it.
			// A terminal without a login session, such as one in a container, lacks it.
			if os.Getenv("XDG_RUNTIME_DIR") == "" {
				os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))
			}
			err = runner.Serve(c)
		}
	case "connect":
		flags.Parse(os.Args[2:])
		err = runner.Connect(stateFolder(*stateDir), os.Stdin, os.Stdout)
	default:
		flags.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func stateFolder(flag string) string {
	if flag == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Fatal(err)
		}
		return filepath.Join(home, ".local", "state", "hyperspanner")
	}
	abs, err := filepath.Abs(flag)
	if err != nil {
		log.Fatal(err)
	}
	return abs
}
