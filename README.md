# Hyperspanner

Hyperspanner is one place to manage coding projects, the machines they run on and the agent sessions that work on them.
It is at its very start: so far, there are a server that answers a health check, and a host that runs one chat with [Pi](https://pi.dev).

The plan is the [roadmap](https://github.com/ainvil/hyperspanner/wiki/Roadmap) on this repo's wiki.

## Run the server

```sh
go run ./server/cmd/hyperspanner-server
```

It prints the address that it listens on.

## Run a chat

The chat host needs Node 24 or newer, and `pi` on the `PATH`.

```sh
node host/src/main.ts serve --chat demo --cwd . &
node host/src/main.ts send --chat demo "What is in this folder?"
node host/src/main.ts inspect --chat demo --wait phase=idle
node host/src/main.ts op --chat demo shutdown
```

The [protocol](host/docs/protocol.md) says how a client talks to it.
