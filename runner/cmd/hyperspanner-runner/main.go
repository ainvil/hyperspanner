// Command hyperspanner-runner starts chat hosts on this machine, and passes records between them
// and the apps.
// See runner/docs/protocol.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ainvil/hyperspanner/runner/internal/runner"
)

// The build sets the version, with -ldflags "-X main.version=…".
var version = "dev"

const usage = `hyperspanner-runner serve [--host <main.ts>] [--node <path>] [--pi <path>] [--state-dir <dir>]
  Runs until it is stopped. The chat hosts go on without it.
  --host names the chat host's program, and --node and --pi the programs that run it and that it runs.
  By default, the host is host/src/main.ts next to this program, and node and pi come from the PATH of the login shell.
hyperspanner-runner join <address> [--state-dir <dir>]
  Connects the running runner to the server at this address. It reads the machine's token, which the server gave out, from its input.
hyperspanner-runner mcp --session <id> [--state-dir <dir>]
  Gives the agent of this session tools that manage other sessions. It is an MCP server over stdin and stdout, which the chat host hands to the agent.
hyperspanner-runner identity --audience <receiver> [--state-dir <dir>]
  Prints a token that proves to another service, such as OpenBao, which machine this is (server/docs/identity.md). It is valid for five minutes.
  The receiver is the name that this service expects in a token for it, such as its address.
hyperspanner-runner credential [--state-dir <dir>] get
  Gives git the login for the person's repo on the server. It is a credential helper, which git itself calls (server/docs/protocol.md).
hyperspanner-runner plugins --state-dir <dir> [--node <path>]
  Runs the server parts of a person's plugins, until it is stopped. This is the program of the container beside the server (server/docs/deploy/README.md).
  The variable HYPERSPANNER_PUBLIC_URL has the address of the server, and HYPERSPANNER_PLUGIN_HOST_TOKEN the token from its page.
hyperspanner-runner install [--update=<version>]
  Makes this version the one that runs as the user's service (install/install-runner.sh).
  With --update, as a runner calls it that updates itself to this version of its server, the old version runs again if the new one does not reach the server.
hyperspanner-runner terminal --id <id> [--session <id>] [--cols <n>] [--rows <n>] [--state-dir <dir>]
  Holds a terminal with a shell in the current folder, which goes on without the runner. The runner itself calls it.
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
			// The folder of this version, also if a link led here:
			// a chat host keeps using it after an update.
			self, err := os.Executable()
			if err != nil {
				log.Fatal(err)
			}
			c.HostMain = filepath.Join(filepath.Dir(self), "host", "src", "main.ts")
		}
		if c.HostMain, err = filepath.Abs(c.HostMain); err == nil {
			c.StateDir = stateFolder(*stateDir)
			setRuntimeDir()
			if *stateDir == "" { // the one of the service
				c.Releases = runner.Releases()
			}
			err = runner.Serve(c)
		}
	case "join":
		if len(os.Args) < 3 || strings.HasPrefix(os.Args[2], "-") {
			flags.Usage()
			os.Exit(2)
		}
		flags.Parse(os.Args[3:])
		if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprint(os.Stderr, "The machine's token: ")
		}
		var machine string
		if machine, err = runner.Join(stateFolder(*stateDir), os.Args[2], os.Stdin); err == nil {
			fmt.Printf("This machine has joined the server as %q.\n", machine)
		}
	case "mcp":
		session := flags.String("session", "", "")
		flags.Parse(os.Args[2:])
		err = runner.ServeMCP(stateFolder(*stateDir), *session, version)
	case "terminal":
		id, session := flags.String("id", "", ""), flags.String("session", "", "")
		cols, rows := flags.Uint("cols", 0, ""), flags.Uint("rows", 0, "")
		flags.Parse(os.Args[2:])
		if *id == "" {
			flags.Usage()
			os.Exit(2)
		}
		err = runner.ServeTerminal(stateFolder(*stateDir), *id, *session, uint16(*cols), uint16(*rows))
	case "identity":
		audience := flags.String("audience", "", "")
		flags.Parse(os.Args[2:])
		if *audience == "" || flags.NArg() > 0 {
			flags.Usage()
			os.Exit(2)
		}
		var token string
		if token, err = runner.Identity(stateFolder(*stateDir), *audience); err == nil {
			fmt.Println(token)
		}
	case "credential":
		flags.Parse(os.Args[2:])
		err = runner.Credential(stateFolder(*stateDir), flags.Arg(0), os.Stdin, os.Stdout)
	case "plugins":
		c := runner.PluginHostConfig{Server: os.Getenv("HYPERSPANNER_PUBLIC_URL"), Token: os.Getenv(runner.PluginHostToken), Version: version}
		flags.StringVar(&c.Node, "node", "node", "")
		flags.Parse(os.Args[2:])
		c.StateDir = stateFolder(*stateDir)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err = runner.ServePlugins(ctx, c)
	case "install":
		update := flags.String("update", "", "")
		flags.Parse(os.Args[2:])
		setRuntimeDir()
		if *update != "" {
			err = runner.Update(version, *update, stateFolder(""))
		} else {
			err = runner.Install(version, stateFolder(""))
		}
	default:
		flags.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// setRuntimeDir sets the variable that systemd's commands need.
// A terminal without a login session, such as one in a container, lacks it.
func setRuntimeDir() {
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		os.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid()))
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
