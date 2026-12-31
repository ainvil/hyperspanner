# Hyperspanner

Hyperspanner is one place to manage coding projects, the machines they run on and the agent sessions that work on them.
It is at its very start: so far, there are a runner that starts and lists sessions, a host that runs one chat with [Pi](https://pi.dev), and an app that shows them.

The plan is the [roadmap](https://github.com/ainvil/hyperspanner/wiki/Roadmap) on this repo's wiki.

## Install and update

Run this on a Mac with Apple silicon, with the name of the machine that runs Pi in place of `devbox`:

```sh
curl -fsSL https://github.com/ainvil/hyperspanner/releases/download/rolling/install.sh | sh -s devbox
```

It installs the app in `/Applications` and the runner and the chat host on `devbox`, and then opens the app.
The same command updates all three to the newest build of `main`.
An update does not stop a session: its chat host goes on in the version that it started with, until you close the session and open it again.
It does restart the app, which loses text that you have typed and not sent.

These conditions must hold:

- The command `ssh devbox` works without a question, such as one for a password.
- The machine runs Linux on x86-64, with systemd.
- Its login shell finds Node 24 or newer and `pi`.
  The runner reads the environment of that shell each time it starts a chat host.

The runner is a systemd user service, `hyperspanner.service`.
The installer turns on lingering for your user, so that systemd does not end the service and the sessions when you log out.
The program's files are in `~/.local/share/hyperspanner`, in one folder for each version that is in use.

The app is not signed with an Apple certificate.
If a browser downloads it, macOS refuses to open it, so install it with the command.

## Run the runner from the source

The runner needs Linux with a systemd user manager, Node 24 or newer, and `pi`.

```sh
go build ./runner/cmd/hyperspanner-runner
./hyperspanner-runner serve --host host/src/main.ts
```

In another terminal, `connect` joins its input and output to the running runner:

```sh
./hyperspanner-runner connect
{"rec":{"t":"req","id":"1","op":"start","session":"demo","folder":"~"}}
{"rec":{"t":"req","id":"2","op":"remove","session":"demo"}}
```

The [protocol of the runner](runner/docs/protocol.md) lists its records.

## Run the app from the source

The app needs Node 24 or newer, and a runner that runs.

```sh
npm ci --ignore-scripts
npm run build --workspace @hyperspanner/app
HYPERSPANNER_CONNECT="$PWD/hyperspanner-runner connect" npm start --workspace @hyperspanner/app
```

Without `HYPERSPANNER_CONNECT`, the app starts `~/.local/bin/hyperspanner-runner connect` on another machine through `ssh`.
The file `settings.json` in the app's folder names that machine, as in `{"machine": "devbox"}`.
The folder is `~/Library/Application Support/Hyperspanner` on a Mac, and `~/.config/Hyperspanner` on Linux.
The app cannot answer a question of `ssh`, so `ssh devbox` has to work without a password.

While you change the window, use `npm run dev --workspace @hyperspanner/app`: it shows each saved change at once.

## Change the app with a mod

A mod is a folder in `~/.config/hyperspanner/mods/` on the machine that runs pi.
It can add a panel to the right of the chat, and draw the calls of a tool in its own way.
[Write a mod](app/docs/mods.md) has an example.

## Run a chat without the runner

The chat host needs Node 24 or newer, and `pi` on the `PATH`.

```sh
node host/src/main.ts serve --chat demo --cwd . &
node host/src/main.ts send --chat demo "What is in this folder?"
node host/src/main.ts inspect --chat demo --wait phase=idle
node host/src/main.ts op --chat demo shutdown
```

The [protocol of the chat host](host/docs/protocol.md) says how a client talks to it.
