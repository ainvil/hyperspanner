# Hyperspanner

Hyperspanner is one place to manage coding projects, the machines they run on and the agent sessions that work on them.
It is at its very start: so far, there are a runner that starts and lists sessions, and a host that runs one chat with [Pi](https://pi.dev).

The plan is the [roadmap](https://github.com/ainvil/hyperspanner/wiki/Roadmap) on this repo's wiki.

## Run the runner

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

## Run a chat without the runner

The chat host needs Node 24 or newer, and `pi` on the `PATH`.

```sh
node host/src/main.ts serve --chat demo --cwd . &
node host/src/main.ts send --chat demo "What is in this folder?"
node host/src/main.ts inspect --chat demo --wait phase=idle
node host/src/main.ts op --chat demo shutdown
```

The [protocol of the chat host](host/docs/protocol.md) says how a client talks to it.
