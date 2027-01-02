# Hyperspanner

Hyperspanner is one place to manage coding projects, the machines they run on and the agent sessions that work on them.
It is at its very start: so far, there are a runner that starts and lists sessions, a host that runs one chat with [Pi](https://pi.dev), an app that shows the sessions of all machines and the chat, and a server that stands between the app and the machines.

The plan is the [roadmap](https://github.com/ainvil/hyperspanner/wiki/Roadmap) on this repo's wiki.

## Install and update

You need a server of your own, which the app and the machines connect to: [Deploy the server](server/docs/deploy/README.md) says how to run one.
The server gives out everything else, so the commands below have its address in them.

### Install the app

Run this on a Mac with Apple silicon, with your server's address in place of `hyperspanner.example`:

```sh
curl -fsSL https://hyperspanner.example/install.sh | sh
```

It installs the app in `/Applications`, puts the server's address into the app's settings, and opens the app.
Then sign in once in the browser.

### Add a machine

These conditions must hold for the machine:

- It runs Linux on x86-64, with systemd, and has `curl`.
- Its login shell finds Node 24 or newer, `pi` 1.5 or newer, and Git.
  If the packages of its system have an older Node, get one from [NodeSource](https://github.com/nodesource/distributions) or [nodejs.org](https://nodejs.org/en/download).
  The login shell does not read `~/.bashrc` or `~/.zshrc` as your terminal does, so what nvm puts there does not count.
  Set the `PATH` in `~/.profile`, or in `~/.zprofile` for zsh.
  The runner reads the environment of that shell each time it starts a chat host.
- It reaches the server. It does not need an open port.
- To reach it over SSH through the server, it needs OpenSSH's `sshd`, which Debian and Ubuntu have in the package `openssh-server`.
  This package also starts an `sshd` of the machine's own, which listens on port 22.
  Hyperspanner does not need that one, so you can turn it off: `sudo systemctl disable --now ssh.socket ssh.service`.

The panel “Machines and apps” in the app lists your machines and your signed-in apps.
⌘J opens the panels to the right of the chat, and so does the button at the top right.

1. In the panel, give the machine a name and choose “Add…”.
   A dialog of the system asks whether to add it.
2. Run the command that the app shows on the machine.
   It installs the runner and the chat host from the server, and joins the machine to it.
   If the machine lacks something, the command says what, and you can run it again after that.
   It joins one machine, and works for ten minutes.

The runner is a systemd user service, `hyperspanner.service`.
The installer turns on lingering for your user, so that systemd does not end the service and the sessions when you log out.
The program's files are in `~/.local/share/hyperspanner`, in one folder for each version that is in use.

All sessions of a machine together can use its memory except for 1 GB, and no swap.
If they need more, Linux ends the largest program that an agent or a script has started, and the agent is told so.
The runner and your login over SSH keep working.
The limit includes your [scripts](runner/docs/scripts.md), but not what an agent starts outside its session, such as a container in Docker.
There is no limit on a machine with less than 2 GB, or if its systemd cannot set one. The runner's log then says so:

```sh
journalctl --user --unit hyperspanner.service
```

If you set the machine up anew, choose “New command…” there, and run that one.
The machine keeps its place and its name in the app.
A machine or an app that you remove loses its connection at once.

The app shows the sessions of all your machines in one list.
A new session starts on the machine that you pick, and the app first offers the one that you used last.
If the app cannot reach a machine, it says so below the list, and the other machines work as before.
A message that you write meanwhile waits in the app until that machine is back.
After you have opened the app again, it shows the sessions of a machine only once it has reached it.

An agent can start other sessions on its own machine, send them messages and read their results.
To let it do so on your other machines too, tick “Its agents may manage my machines” at its machine in the panel.
A dialog of the system asks first, since every program that runs as your user on that machine can then run commands on all the others.
If your server creates machines, its agents can then also create one, start one, and stop one that nothing needs.
An agent can only ask you to delete a machine.
The panel and the server's pages show the request with the agent's session and with what would be lost, and the machine stays until you say yes.
It is off for each new machine, and again after another “New command…” of this machine was used.

### Add a project

A project has one or more repos, and can have a script `setup` that gets a machine ready for them, such as by installing packages.

1. In the panel “Projects” in the app, choose “New project”.
2. Give it a name and the addresses of its repos.
   Write the script if the project needs one.
3. Pick a machine, or have your server create one.
4. Choose “Add…”. A dialog of the system asks you, since the script then runs on that machine.

The panel then shows which step runs, and what the script prints.
If a script fails, the panel shows why, and “Run it again” tries it once more.
You can start a session in the project meanwhile. The session says what can be missing there.

The project is a folder in [your Git repo on the server](app/docs/plugins.md#keep-your-plugins-in-the-repo).
It can have more scripts, which also run on updates and before the project leaves the machine: [Setting up projects](runner/docs/projects.md) has them all.

### Open a web server on a machine

An agent can start a web server on a machine, such as to show you a page that it builds.
You open it in your browser, at an address with its port and the short name of the machine:

```
https://5173--dev-box.apps.example.com
```

The [server's page](#run-the-server-from-the-source) of the machine shows that address.
Only you can open it. A browser that is not signed in to the server goes to the sign-in first.
The web server can listen on 127.0.0.1 only, and the machine does not need an open port.

If an agent writes a link such as `http://localhost:5173` in a chat, a click in the app opens this address instead.
This holds for links to `localhost`, `127.0.0.1` and `[::1]` that name a port.

Whoever runs the server has to [set up the second domain](server/docs/deploy/README.md#web-addresses) for this.

Some web servers only answer to names that they know.
For [Vite](https://vite.dev), allow the names of your server in `vite.config.js`:

```js
export default {
  server: { allowedHosts: [".apps.example.com"] },
};
```

An agent finds the form of the addresses of its machine in the variable `HYPERSPANNER_WEB_ADDRESS`, as in `https://{port}--dev-box.apps.example.com`.
If a session was already open when the server got its second domain, close the session and open it again.

### Reach a machine over SSH

An editor on your computer can open a folder on a machine over SSH, and so can every other program that uses OpenSSH and its settings.

1. In the panel “Machines and apps”, choose “Set up SSH…”.
   A dialog of the system shows the line that the app adds at the top of `~/.ssh/config`, and asks for your yes.
2. The panel then shows the name of each machine for SSH:

   ```sh
   ssh dev-box.hyperspanner
   ```

The name comes from the one that the machine got first, and stays if you rename the machine.
The app adds and removes names together with the machines, while it runs.
You do not need a key or a password, since the app has a key of its own for this.
Every program that runs as your user on your computer can log in to all your machines this way.

The connection goes through the app, so the app has to be signed in.
If it does not run, `ssh` starts it.
A machine that sleeps starts for the connection, and stays awake until that ends.
If you quit the app or sign out, all these connections end.

“Undo the setup of SSH…” takes the line out again.

### Worktrees, and what happens with a finished session

Before an agent first changes a repo, it gets a Git worktree of its own, on a branch of its own.
So two sessions can change the same repo at the same time, and your main checkout stays as it is.
The header of a session names its worktrees with their branches.
They are in a folder `.sessions/` beside the first repo that the session changed.

If the agent tries to edit a file in a main checkout, a guard refuses the edit.
To turn it off for one session, choose “Guard the main checkouts” in the session's menu (⋯).
To turn it off for a repo, see [Work without worktrees](runner/docs/scripts.md#work-without-worktrees).
If files of a main checkout have changed while the agent worked, the chat says so.

“Archive” in the same menu is for a session whose work is done.
It ends the session and all that it has started, deletes its worktrees, and keeps the chat.
If you have not committed a change, or if no remote has a commit, a dialog of the system names this work first, and nothing is lost unless you say yes.
**The dialog does not come for files that Git ignores,** such as `.env` or build output, nor for files in the session's folder `scratch/`.
Archiving deletes them without a question, so copy those that you need before.

“Archived sessions”, below the list of sessions, has the archived ones of all machines.
“Restore” brings back the chat and the worktrees with what was committed, and opens the session.
If a worktree could not be made again, the app says why.
If the reason has passed, such as a missing network, close the session and open it to try again.
“Delete” deletes an archived session with its chat for good, after a dialog of the system has asked you.
Copies that your script `archive` has made stay, and so do the branches of the worktrees.

You can add five scripts of your own, for example to install the packages for each worktree, or to keep the archived chats in a bucket.
All five are optional:

| Script     | When it runs                                                        |
| ---------- | ------------------------------------------------------------------- |
| `setup`    | After a worktree was made, also when a session is restored          |
| `archive`  | When you archive a session, before anything is deleted              |
| `teardown` | When you archive a session, after `archive`, once for each worktree |
| `restore`  | When you restore a session, before anything else                    |
| `start`    | Each time before pi starts, to set variables that are not saved     |

Put them on the machine into a folder `.hyperspanner/`, and make them executable.
The folder can be in a repo's main checkout, or in any folder above it: the nearest one that has the script counts.
So one folder can be for a single repo, for all repos of a project, or for all in your home folder.

If a script fails, the app shows the end of its output.
If that happens while you archive a session, the session is closed and still in the list.
You can then open it and go on, or archive it again.

[Scripts for a session](runner/docs/scripts.md) says what each script gets, and has examples for R, Python, Node and S3.

### Update

The server's image holds the app, the runner and the chat host of the same commit.

1. [Update the server](server/docs/deploy/README.md).
2. Run the command from [Install the app](#install-the-app) again.
   It restarts the app, which loses text that you have typed and not sent.

The app shows that command while the server has another version than the app.
If a machine's runner already speaks another version of the protocol than the app, the app says so below the list of sessions, and “What to do” shows the command.
The sessions there go on meanwhile, and are back once you have installed the app.
If instead the machine is the one that is behind, as after it was off, the app connects to it once it has updated itself.

Each machine updates itself once it is connected to the updated server, or as soon as it is on again.
If you go back to an older server, the machines go back with it.
The older server does not start if the newer one has changed the database, and [says what to do](server/docs/deploy/README.md#go-back-to-an-older-version).
If the new runner does not reach the server within a minute, the machine goes back to the old one.
The panel “Machines and apps” then shows the version and the error, and “Try again” starts the update once more.
Before that, the machine does not try this version again.

The first runners could not update themselves yet.
If a machine stays at its old version, run this on it once. Without a token, the machine stays joined as it is:

```sh
curl -fsSL https://hyperspanner.example/install-runner.sh | sh
```

An update does not stop a session: its chat host goes on in the version that it started with, until you close the session and open it again.

### Move from SSH to a server

Before it had a server, the app reached one machine over SSH, and a script on GitHub installed everything.
An app and a runner from that time go on as they are until you move them:

1. Deploy the server.
2. Install the app from the server, as above, and sign in.
   It replaces the old app and its settings.
   If messages were not sent yet, the app moves them aside and shows you the file.
3. Add the machine, and run the command that the app shows on it.
   The machine keeps its sessions, also those that run.

### If the server is down

The app does not reach your machines then, but the sessions on them go on.
To work meanwhile, log in to a machine with `ssh` and run `pi` there.
The app and the runners connect again by themselves once the server is back.

### The app and macOS

The app is not signed with an Apple certificate.
If a browser downloads it, macOS refuses to open it, so install it with the command.

## Run the runner from the source

The runner needs Linux with a systemd user manager, Node 24 or newer, `pi` 1.5 or newer, and Git.

```sh
go build ./runner/cmd/hyperspanner-runner
./hyperspanner-runner serve --host host/src/main.ts
```

It listens on a Unix socket, and a program sends it one record per line:

```sh
nc -U ~/.local/state/hyperspanner/sockets/runner.sock
{"rec":{"t":"req","id":"1","op":"start","session":"demo","folder":"~"}}
{"rec":{"t":"req","id":"2","op":"remove","session":"demo"}}
```

A runner from the source does not update itself to the version of its server.
To use it in an app, add a machine in the app, and give the runner the token from the command that the app shows:

```sh
./hyperspanner-runner join https://hyperspanner.example
```

The [protocol of the runner](runner/docs/protocol.md) lists its records.

## Run the app from the source

The app needs Node 24 or newer, and a server.

```sh
npm ci --ignore-scripts
npm run build --workspace @hyperspanner/app
HYPERSPANNER_SERVER=https://hyperspanner.example npm start --workspace @hyperspanner/app
```

Without `HYPERSPANNER_SERVER`, the app takes the server from the file `settings.json` in its folder, as in `{"server": "https://hyperspanner.example"}`.
The folder is `~/Library/Application Support/Hyperspanner` on a Mac, and `~/.config/Hyperspanner` on Linux.

A sign-in to a server ends with an address that only an installed app gets.
To sign in an app from the source, copy the address of the link "Open the app" from the last page in the browser.
Hand it to the running app within a minute, in another terminal:

```sh
npx electron app "hyperspanner://signin?code=…"
```

While you change the window, use `npm run dev --workspace @hyperspanner/app`: it shows each saved change at once.

## Run the server from the source

The server stands between the app and the runners: it signs in people and their apps, and joins an app to the runners.

It needs a PostgreSQL, version 13 or newer, and a client at an OIDC login provider.
At the provider, allow the redirect address `<public address>/login/callback`.
Environment variables configure the server, and it does not start if one is missing, other than the last six:

| Variable                          | What it holds                                                                                          |
| --------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `HYPERSPANNER_LISTEN`             | The address and port to listen on, such as `127.0.0.1:8080`                                            |
| `HYPERSPANNER_PUBLIC_URL`         | The server's address for browsers and apps. It starts with `https://`, except on your own computer     |
| `HYPERSPANNER_DATABASE_URL`       | The database, as in `postgres://user:password@host/name`                                               |
| `HYPERSPANNER_OIDC_ISSUER`        | The issuer's address, exactly as the login provider writes it                                          |
| `HYPERSPANNER_OIDC_CLIENT_ID`     | The ID of the client                                                                                   |
| `HYPERSPANNER_OIDC_CLIENT_SECRET` | The secret of the client                                                                               |
| `HYPERSPANNER_OIDC_SCOPES`        | The scopes, separated by spaces, such as `openid`                                                      |
| `HYPERSPANNER_ALLOWED_SUBS`       | The people who can sign in, by the provider's `sub`, separated by commas                               |
| `HYPERSPANNER_BACKEND`            | The [backend](server/docs/backend.md), a program that creates machines. Without it, there is none      |
| `HYPERSPANNER_MAX_MACHINES`       | How many machines the server creates at most. Without it, there are 10                                 |
| `HYPERSPANNER_IDENTITY_KEY_FILE`  | The file with the key for [identities](server/docs/identity.md). Without it, there are none            |
| `HYPERSPANNER_REMOTE_LOGINS_FILE` | The file with the logins for [remotes](server/docs/protocol.md#the-remote). Without it, there are none |
| `HYPERSPANNER_NPM_REGISTRY`       | The npm registry for the packages of plugins. Without it, this is `https://registry.npmjs.org`         |
| `HYPERSPANNER_WEB_URL`            | The [web addresses](server/docs/protocol.md#web-addresses), as in `https://*.apps.example.com`         |

```sh
go build ./server/cmd/hyperspanner-server
./hyperspanner-server
```

Open the server's address in a browser, such as on a phone, to manage your machines and signed-in apps without the app.

To learn your `sub`, start the server with an empty `HYPERSPANNER_ALLOWED_SUBS` and sign in: the page that refuses you shows it.
A server from the source does not have the installers, unless the folder `release` beside its program holds [what the image gets](server/build-image.sh).
The server speaks plain HTTP, so put something in front of it that adds TLS.
Limit the rate of requests to `/login` there, since anybody can make the server ask the login provider.
Run one server for each database.

To run it for real, use its container image: [Deploy the server](server/docs/deploy/README.md) has an example for Docker Compose and one for Kubernetes.

A runner connects out to the server, so its machine does not need an open port.
[Add a machine](#add-a-machine) says how it joins.

The [protocol of the server](server/docs/protocol.md) has its addresses and the steps of the sign-in.

## Change the app with a plugin

A plugin is a folder on one of your machines.
It can add a panel to the right of the chat, and draw the calls of a tool in its own way.
In the app's panel “Plugins”, you link the folder once.
The machine then sends the plugin's source to your server after each saved change.
The server builds it, and gives the build to all your apps.
To keep your plugins, push them to [your Git repo on the server](app/docs/plugins.md#keep-your-plugins-in-the-repo).
Plugins used to be called mods: [the guide](app/docs/plugins.md#from-a-mod-to-a-plugin) says how to make one of an old mod.
[Write a plugin](app/docs/plugins.md) has an example.

## Run a chat without the runner

The chat host needs Node 24 or newer, and `pi` on the `PATH`.

```sh
node host/src/main.ts serve --chat demo --cwd . &
node host/src/main.ts send --chat demo "What is in this folder?"
node host/src/main.ts inspect --chat demo --wait phase=idle
node host/src/main.ts op --chat demo shutdown
```

The [protocol of the chat host](host/docs/protocol.md) says how a client talks to it.
