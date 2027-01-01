# Hyperspanner

Hyperspanner is one place to manage coding projects, the machines they run on and the agent sessions that work on them.
It is at its very start: so far, there are a runner that starts and lists sessions, a host that runs one chat with [Pi](https://pi.dev), an app that shows the sessions and the chat, and a server through which the app can reach the machine without SSH.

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

### Use a server in place of SSH

The app can also reach the machine through a server of your own.
[Deploy the server](server/docs/deploy/README.md) says how to run one.

1. Quit the app.
2. Put the server's address into the file `~/Library/Application Support/Hyperspanner/settings.json` in place of the machine, as in `{"server": "https://hyperspanner.example"}`.
   The address starts with `https://`, except for a server on your own computer.
3. Open the app, and sign in once in the browser.

The app uses the first machine that was added on the server, and stays with it until you quit the app.
[Add a machine](#add-a-machine) says how to add one.
If messages from the time with SSH were not sent yet, the app moves them aside and shows you the file.
The command above still updates everything, and the app stays with the server.

### Add a machine

The panel “Machines and apps” lists your machines and your signed-in apps.
⌘J opens the panels to the right of the chat, and so does the button at the top right.

1. Install the runner on the machine, as above.
2. In the panel, give the machine a name and choose “Add…”.
   A dialog of the system asks whether to add it.
3. Run the command that the app shows on the machine, and paste the token when the command asks for it.
   The token works once, and for ten minutes.

If you set the machine up anew, choose “New command…” there, and run that one.
The machine keeps its place and its name in the app.
A machine or an app that you remove loses its connection at once.
If you remove the machine that the app uses, the app uses another one only after you have quit it and opened it again.

### The app and macOS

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
The file `settings.json` in the app's folder names that machine, as in `{"machine": "devbox"}`, or a server, as in `{"server": "https://hyperspanner.example"}`.
The variable `HYPERSPANNER_SERVER` names a server in place of the file.
The folder is `~/Library/Application Support/Hyperspanner` on a Mac, and `~/.config/Hyperspanner` on Linux.
The app cannot answer a question of `ssh`, so `ssh devbox` has to work without a password.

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
Environment variables configure the server, and it does not start if one is missing:

| Variable                          | What it holds                                                                                      |
| --------------------------------- | -------------------------------------------------------------------------------------------------- |
| `HYPERSPANNER_LISTEN`             | The address and port to listen on, such as `127.0.0.1:8080`                                        |
| `HYPERSPANNER_PUBLIC_URL`         | The server's address for browsers and apps. It starts with `https://`, except on your own computer |
| `HYPERSPANNER_DATABASE_URL`       | The database, as in `postgres://user:password@host/name`                                           |
| `HYPERSPANNER_OIDC_ISSUER`        | The issuer's address, exactly as the login provider writes it                                      |
| `HYPERSPANNER_OIDC_CLIENT_ID`     | The ID of the client                                                                               |
| `HYPERSPANNER_OIDC_CLIENT_SECRET` | The secret of the client                                                                           |
| `HYPERSPANNER_OIDC_SCOPES`        | The scopes, separated by spaces, such as `openid`                                                  |
| `HYPERSPANNER_ALLOWED_SUBS`       | The people who can sign in, by the provider's `sub`, separated by commas                           |

```sh
go build ./server/cmd/hyperspanner-server
./hyperspanner-server
```

To learn your `sub`, start the server with an empty `HYPERSPANNER_ALLOWED_SUBS` and sign in: the page that refuses you shows it.
The server speaks plain HTTP, so put something in front of it that adds TLS.
Limit the rate of requests to `/login` there, since anybody can make the server ask the login provider.
Run one server for each database.

To run it for real, use its container image: [Deploy the server](server/docs/deploy/README.md) has an example for Docker Compose and one for Kubernetes.

A runner connects out to the server, so its machine does not need an open port.
[Add a machine](#add-a-machine) says how it joins.

The [protocol of the server](server/docs/protocol.md) has its addresses and the steps of the sign-in.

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
