# Hyperspanner

One place to manage coding projects, the machines they run on and the agent sessions that work on them.
The [roadmap](https://github.com/ainvil/hyperspanner/wiki/Roadmap) on the repo's wiki holds the design and the phases: read it before you plan a change.

- [`server/`](server/) holds the server, in Go.
- The runner, the chat host and the app get folders of their own once their first code lands.

## Checks

CI runs these on every pull request and on every push to `main`:

```sh
gofmt -l .               # prints nothing if all files are formatted
go vet ./...
go build ./...
go test ./... -count=1
```

## Rules

- **Listen on 127.0.0.1 or a Unix socket only,** until the server has a login. Anyone who reaches it could run commands on every machine.
- **Our own features use the plugin interfaces.** Do not give the app, an adapter or a backend that ships with Hyperspanner a way in that a plugin lacks.
- **Borrowed code keeps its notice.** Name the project, the file and the commit it comes from in `THIRD_PARTY.md`, and check the licence first.
