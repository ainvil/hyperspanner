# Hyperspanner

One place to manage coding projects, the machines they run on and the agent sessions that work on them.
The [roadmap](https://github.com/ainvil/hyperspanner/wiki/Roadmap) on the repo's wiki holds the design and the phases: read it before you plan a change.

- [`runner/`](runner/) holds the runner, in Go.
  It runs once on each machine, starts and stops the chat hosts, and passes records between them and the apps, as [`runner/docs/protocol.md`](runner/docs/protocol.md) says.
  It sends the server the list of its sessions (`list.go`), and what needs the machine, so that it does not sleep (`sleep.go`).
  It makes the Git worktrees of a session (`worktree.go`), archives and restores sessions (`archive.go`), and runs the person's scripts for both (`script.go`), as [`runner/docs/scripts.md`](runner/docs/scripts.md) says.
  It sets up the machine and its projects with the scripts of the person's repo, updates them (`projects.go`), and takes a project off the machine (`leaving.go`), as [`runner/docs/projects.md`](runner/docs/projects.md) says.
  It connects the server to a port of its machine, for the web addresses (`port.go`).
  Before each start of pi, it runs the person's script `start` for the chat host (`start.go`).
  It finds what would be lost with its machine (`deletion.go`).
  It runs terminals for the person (`terminal.go`), each in a process of its own that goes on without the runner (`terminalprocess.go`).
  It starts an `sshd` for each SSH connection that an app opens through the server (`ssh.go`).
  The chat hosts, the terminals, these `sshd`s and these scripts run in one systemd slice with a memory limit (`memory.go`). Start each further program of a session in it too, with `runInScope`.
  Tests run the examples of these scripts in `runner/docs/examples/`. Those for projects run on a machine in a container (`server/internal/server/examples_test.go`).
  It also sends the server the source of each plugin whose folder is linked on its machine (`plugins.go`).
  It runs the machine parts of plugins, each in a process of its own (`machineparts.go`).
  It gets the skills and extensions of plugins for each start of pi (`agentparts.go`), and passes on the calls of their tools (`plugintools.go`).
  Its command `credential` gives git the runner's key for the person's Git repo on the server (`credential.go`).
  Its command `plugins` is the plugin host, which runs the server parts of plugins in a container beside the server (`pluginhost.go`, `program.go`), and passes on their calls, updates and stores (`programcalls.go`).
  What plugins do with sessions and machines is in `pluginsessions.go`.
  The folder `program/` has what runs in the Node process of a server part or a machine part, and its module `hyperspanner/program`.
  Its command `mcp` is the MCP server that gives an agent the tools to manage other sessions and to get a worktree (`mcp.go`), to manage the person's machines (`manage.go`), to ask for changes of their plugins (`pluginrequests.go`), and to work with their projects (`projecttools.go`).
- [`host/`](host/) holds the chat host, in TypeScript, which Node runs without a build.
  A chat host runs one agent (`pi --mode rpc`) for one chat, and its clients talk to it over a Unix socket, as [`host/docs/protocol.md`](host/docs/protocol.md) says.
  It loads extensions of our own into Pi, from `host/extension/`. One of them keeps the agent from editing files in a main checkout (`hyperspanner-worktrees.ts`).
  It gives Pi the skill in `host/skills/hyperspanner/`, which tells an agent how to extend Hyperspanner, with a page for each topic.
  The skill points to the guides, the types and the samples in this repo, which [`install/build-linux.sh`](install/build-linux.sh) puts at the same paths into the runner's archive: add a folder there if a page points to a new one.
- [`app/`](app/) holds the app, in TypeScript with Electron and React.
  Its main process (`src/main/`) holds the sign-in and the connections to the server (`server.ts`), and the messages that no host has answered yet.
  For each machine, it has a `Client` (`client.ts`), which speaks with that machine's runner through the server, and `machines.ts` brings them together.
  It gives the machines their names for SSH on the person's computer (`ssh.ts`), and `ssh` runs a program of its own to reach one (`ssh-command.ts`), which asks the app.
  Outside of `Client`, the ID of a session names its machine too, since two machines can have sessions with the same IDs.
  The window (`src/renderer/`) runs in Electron's sandbox, and can only call the functions of `src/shared/api.ts`.
  The plugin API is in `src/renderer/plugins/`: its types are in `api.ts`, and `hyperspanner.ts` is the module that plugins import from.
  [`docs/plugins.md`](app/docs/plugins.md) is the guide for the author of a plugin, and tests run its example and its samples in `docs/samples/`.
  The app's own tool cards (`src/renderer/cards/`), its commands (`src/renderer/commands/`), its sections on the page of a machine (`src/renderer/machines/page.tsx`) and its panels with the apps, projects, plugins and terminals (`src/renderer/machines/`) are plugins too, and import from that module only.
  The list of machines in the sidebar and the frame of a machine's page are in `src/renderer/machine/`. What the sidebar warns about is in `standing.ts` there.
  The component `TerminalView` shows a terminal with xterm.js (`src/renderer/components/screen.ts`).
- [`install/`](install/) holds what builds, installs and updates the other three.
  Its `install.sh` installs the app on a Mac, and its `install-runner.sh` installs the runner and the chat host on a machine and joins it.
  People get both from their server, which fills in its own address, and the two download from that server.
  Its `proxmox-template.sh` builds the template for machines on Proxmox, and runs on the Proxmox host.
  The file `github/install.sh` is the last installer at the old address on GitHub, and only says where the installer is now.
- [`server/`](server/) holds the server, in Go, with its data in PostgreSQL.
  It signs in people and their apps, and joins the apps to the runners of their machines, as [`server/docs/protocol.md`](server/docs/protocol.md) says.
  It holds a Git repo for each person, whose branch `main` has the plugins that run and the person's projects (`repo.go`).
  Machines push other branches (`git.go`), and `main` moves only after the person's yes.
  The person sees what a branch changes, and the agents learn of the answer (`requests.go`). An agent can also ask for the link of a folder there.
  The package `internal/repo/` reads and writes the objects of a repo.
  The server pushes `main` to the person's remote, and brings what others push there as the branch `remote/main` (`remote.go`). Its Git client is in `internal/remote/`.
  The person publishes a linked folder there, or takes a plugin back to an earlier state (`publish.go`).
  The server builds the plugins on `main`, and those in linked folders, which run in place of them (`plugins.go`).
  It reads the projects on `main`, adds a new one there, and knows on which machine each one is and how far its setup is (`projects.go`).
  An agent can list the projects, run their scripts and read the output, and ask the person to put one on a machine (`projectrequests.go`).
  A project leaves its machine only after the person has learned what would be lost (`leaving.go`).
  It holds the last list of each machine's sessions (`sessions.go`).
  It creates, starts and stops machines through a [backend](server/docs/backend.md), a program of its own (`backend.go`).
  It stops one that nothing needs, and starts it again once something does (`sleep.go`).
  It deletes one only after it has archived its sessions, and asks the person before something gets lost (`deletion.go`).
  It does this for the agents of a machine that may reach the others too, but deletes nothing for them before the person's yes (`agents.go`).
  It also gives out the installers and what they download, from the folder `release` beside its program (`release.go`).
  It lists the server parts of plugins for the plugin host, once the person has said yes to each (`pluginhost.go`). It never runs one itself.
  It passes calls from the apps to them and their updates to the apps, and holds a store for each (`plugincalls.go`).
  It does the same for the machine parts, which it gives to the runners (`machineparts.go`).
  It tells the server parts what happens to the sessions and machines (`events.go`).
  It gives the runners what plugins bring for the agent, and has the plugins answer the calls of their tools (`agentparts.go`).
  It signs tokens with which a machine or the server parts of plugins log in to another service (`identity.go`), as [`server/docs/identity.md`](server/docs/identity.md) says.
  It has pages for a browser, on which the person manages their machines and apps, and turns a plugin off (`pages.go`, `pages.tmpl`).
  It opens the web servers on a machine at addresses of a second domain, each with a login of its own (`web.go`).
  Its addresses are in `routes` in `internal/server/server.go`, and a test calls each of them without a token, a key or a cookie.
  An address for the apps and a page call the same function for the same work.
  A change to the tables is a new file in `internal/server/schema/`: never change one that is on `main`.
  Each push to `main` that passes CI publishes it as a container image, which `build-image.sh` builds, and the plugin host as another one (`build-plugins-image.sh`).
  The image holds the whole release: the server, the app, the runner and the chat host of one commit.
  It also holds the backend for Proxmox (`cmd/hyperspanner-proxmox/`, `internal/proxmox/`).
  The folder [`server/docs/deploy/`](server/docs/deploy/README.md) has the examples of how to deploy it.
- [`internal/wire/`](internal/wire/) holds what the server and the runner share: the WebSockets between them, with their pings, and the rules for a safe address, a name and a path.
  It also has the name of the folder that a repo gets (`repo.go`).
- [`internal/bundle/`](internal/bundle/) reads `plugin.json`, packs a plugin's source into an archive on its machine, and builds the plugin on the server, from that archive or from the person's Git repo.
  For the repo, it fetches packages from npm (`npm.go`).
- [`internal/dockertest/`](internal/dockertest/) starts the servers that the Go tests need in Docker.
  Use it for each new one: its containers end with the test program, also if something kills that.
- [`internal/programtest/`](internal/programtest/) does the same for the programs and systemd units that the Go tests start on the computer itself.
  Use it for each new one that goes on until a test ends it.

## Checks

CI runs these on every pull request and on every push to `main`:

```sh
npm ci --ignore-scripts  # once, with Node 24 or newer; the Go tests need it too

gofmt -l .               # prints nothing if all files are formatted
go vet ./...
go build ./...
go test ./... -count=1

npm run lint             # Biome: lint rules, format and import order; `npm run format` fixes most findings
npm run typecheck
npm test

node node_modules/electron/install.js  # once: it downloads Electron
npx playwright install chromium-headless-shell  # once: the browser for the tests of the server's pages
xvfb-run -a npm run e2e                # builds the app, and drives it with Playwright
```

The tests of `runner/` start the runner and the chat hosts through the systemd user manager, so they need Linux with one.
So do the Playwright tests in `app/tests/e2e/`, which also build the runner and the server.
Like the tests of `server/`, they need Docker, and use the fake login provider and the fake backend.

The tests of the examples for scripts skip a language that the machine lacks, except in CI.
The one for S3 needs the AWS CLI, and Docker for its S3 server.
The test of the examples for projects, `TestProjectExamples`, needs the internet, from which the examples install their programs. CI runs it in a job of its own.

One test of `runner/` also needs the real Pi, whose program the variable `PI_BIN` names, and skips without it.
The tests of `host/` below show how to install it.

The tests of `server/` need Docker, in which they start a PostgreSQL, an OpenBao and a Gitea.
They sign in through [`server/tests/fake-login/`](server/tests/fake-login/main.go), a login provider that believes everybody.
Some of them also start a real runner with its chat hosts, so they need what the tests of `runner/` need.
The tests of SSH also need OpenSSH with its `sshd`, whose service need not run. They use keys and folders of their own, and never those in `~/.ssh`.
The programs of OpenSSH look for `~/.ssh` without regard to `HOME`, so give each one a file with `-F`.

The test of the server's image starts the example for Docker Compose, without the internet and without a port on your computer.
Only a Mac can build the app's archive, so any other file can stand in for it here:

```sh
install/build-linux.sh test release
cp install/install.sh release
echo "no app" >release/hyperspanner-mac-arm64.tar.gz
server/build-image.sh test hyperspanner-server:test release
server/build-plugins-image.sh test hyperspanner-plugins:test release
server/tests/image.sh test hyperspanner-server:test hyperspanner-plugins:test release
```

CI also checks the example for Kubernetes against the schemas, as the job `image` in [`ci.yml`](.github/workflows/ci.yml) shows.

The test of the runner's installer needs Docker, since it installs the runner and the host in containers, from a real server.
It also tests how a runner updates itself (`runner/internal/runner/update.go`):

```sh
npm run test:linux --workspace @hyperspanner/install
```

The one for the Mac, `test:mac`, replaces the installed app, so it runs only in CI.
Never run an installer, the command that the app shows, or `hyperspanner-runner install` to test a change on a machine that someone uses: they replace its runner.

The tests of `host/` run against a fake Pi, and a few files against the real one with a scripted model.
Those need the real Pi, in the version that CI installs, and skip if there is none:

```sh
npm ci --ignore-scripts --prefix host/tests/real-pi
M="$PWD/host/tests/real-pi/node_modules"
PI_BIN="$M/.bin/pi" PI_SUBAGENTS="$M/@tintinweb/pi-subagents" PI_PROCESSES="$M/@aliou/pi-processes" npm test
```

The tests use state folders, sockets and sessions of their own.
Never point one at `~/.local/state` or `~/.pi`: chats that the user has open live there.

## Rules

- **The runner and the chat host listen on 127.0.0.1 or a Unix socket only.** Anyone who reaches one could run commands on its machine.
  The server may listen elsewhere, since it asks for a token, a key or the cookie of a signed-in browser. Without one, it gives out nothing but the login, a health check, the installers, and the public key for the identities that it signs, with the document that says where the key is. At a web address, it gives out only the way to the login, and the same one for each machine, whether there is one or not.
- **A page of the server takes a change only from the server's own pages.** Each page is a `page` in `routes`, which checks that and the cookie. The cookie's secret is never the token of an app.
- **A web address takes a request only from its own pages,** or a link to one. All other addresses are elsewhere, also the other web addresses and the server's own. The web server on the machine never gets the cookie of the login.
- **Code of a plugin runs in an app, in the plugin host or on a machine beside its runner,** and never in the server. On a machine, the code runs only after the person has said yes to the machine part or to the part for the agent, which pi loads, or to the commit on `main` that has this part. The plugin host reaches neither the database nor the server's own port, and its key opens only the addresses below `/api/plugin-host`.
- **Logs and the database do not hold a token, a code, a key or the secret of a cookie.** The database holds only the SHA-256 of each.
  The logins for remotes come from a file that the environment names, and are not in the database at all.
  The private key for identities comes from a file that the environment names, and is not in the database at all.
- **The app's token stays in its main process.** It opens all machines of the person, so neither the window nor a plugin may get it, also not in the text of an error.
- **The main process asks before a change that a plugin must not make alone,** such as removing a machine, putting a project on one, linking or publishing the folder of a plugin, or accepting a branch (`management.ts`).
  It asks in a dialog of the system: plugins can draw in the window, and call all that the window can.
- **Every old runner can update itself to every later build.** The server's protocol lists [what must never change](server/docs/protocol.md#what-must-never-change) for that.
- **Our own features use the plugin interfaces.** Do not give the app, an adapter or a backend that ships with Hyperspanner a way in that a plugin lacks.
- **Borrowed code keeps its notice.** Name the project, the file and the commit it comes from in `THIRD_PARTY.md`, and check the licence first.
