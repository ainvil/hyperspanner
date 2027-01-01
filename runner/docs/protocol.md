# Protocol of the runner (version 1)

The contract between the runner and a program that connects to it, such as the app.
The app reaches the runner through the server, as the [protocol of the server](../../server/docs/protocol.md#connection-from-an-app-to-a-runner) describes.
A program on the same machine can also connect to the Unix socket `sockets/runner.sock` in the state folder, as `hyperspanner-runner join` does.
The records are the same on both ways.
Both sides send JSON records in UTF-8, one per line, split on `\n` only.

A record has one of two forms:

```jsonc
{"session":"<id>","rec":{…}}   // to or from the chat host of that session
{"rec":{…}}                    // to or from the runner itself
```

The runner passes the `rec` of a chat host on unread.
The [protocol of the chat host](../../host/docs/protocol.md) says what it holds.

## Records of the runner

```jsonc
{"rec":{"t":"welcome","v":1,"version":"…"}}
{"rec":{"t":"sessions","sessions":[Session, …]}}
{"rec":{"t":"mods","mods":[Mod, …]}}
{"rec":{"t":"res","id":"r1","ok":true,"data":{}}}      // or {"ok":false,"error":"text"}
{"rec":{"t":"detached","session":"<id>"}}
```

- The `welcome` comes first.
  Its `v` is the version of this protocol, `ProtocolVersion` in `runner/internal/runner/client.go`.
  Raise it with a change that breaks existing clients.
  A program on the same machine also gets `"server":{"reached":true}`, which says whether the runner has reached its server since it started.
  The `error` beside it says why the last try failed.
- The record `sessions` has the whole list, oldest session first.
  It comes after the `welcome` and after each change.
- The record `mods` has the whole list of mods, in the order of their folders' names.
  It comes once the runner has built each of them, and after each change.
- A `res` answers the request with the same `id`.
  The changes that an operation makes to the list come before its `res`.
- The runner sends `detached` if the connection to a session's host ended without a `detach`, such as after a crash.
  It also sends one for each record to a session that the program is not attached to.

```ts
type Session = {
  id: string;
  folder: string;
  open: boolean; // the person wants it open
  running: boolean; // its chat host runs and can be reached
  title: string | null; // null until a host has known it
  phase: string | null; // the chat host's phase, or null if it does not run
  file: string | null; // the agent's own file of the session, or null until it is known
  asks: boolean; // a question of one of pi's extensions waits for an answer
};
```

A session is `open` and not `running` while its host starts, after its host crashed, and after the machine restarted.
The runner does not start the host by itself then: the operation `open` does.

## Mods

A mod is a folder in `~/.config/hyperspanner/mods/`, or a link to one, as the [guide for its author](../../app/docs/mods.md) describes.
While a program is connected, the runner looks at the files four times a second.
Once a changed file stays the same for a quarter of a second, the runner builds the mod with esbuild, into one ES module that imports `react`, `react/jsx-runtime` and `hyperspanner`.

```ts
type Mod = {
  id: string; // the folder's name
  name: string; // from mod.json, or the folder's name if that has none
  api: number; // the version of the mod API that the build is for
  hash: string | null; // names the last build that worked, or null if there is none
  error: string | null; // why the files as they are now cannot be built, for the person
};
```

The hash changes with the code, the name and the API's version.
The runner keeps the last build that worked in the state folder, so a mod that is broken also has it after a restart of the runner.

## Requests

```jsonc
{ "rec": { "t": "req", "id": "r1", "op": "start", "session": "<id>", "folder": "~/projects/x" } }
```

The first six operations of the table name a `session`.
The `error` of a failed one is a text for the person.

| Op                     | What it does                                                                                                      |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `start`                | Makes a session in `folder`, a full path or one that starts with `~/`, and starts its host                        |
| `open`                 | Starts the host of a session that has none running, on the same pi session                                        |
| `close`                | Stops the host and all that it started. The session stays in the list                                             |
| `remove`               | Does the same, then takes the session off the list and deletes its files in the state folder. Pi's own file stays |
| `attach`               | Connects this program to the session's host. It fails if the host does not run                                    |
| `detach`               | Ends that connection                                                                                              |
| `saved_sessions`       | Lists all saved sessions of the agent, newest first, or searches them for the words of `query`                    |
| `close_saved_sessions` | Ends the process that `saved_sessions` started                                                                    |
| `mod_code`             | Gives a piece of a mod's build, from the byte `offset` on                                                         |
| `join`                 | Joins a server. The command `hyperspanner-runner join` sends it                                                   |

- **IDs:** the program that sends `start` makes up the session's ID, such as a UUID.
  It can have 1 to 40 letters, digits, `-` and `_`.
- **Repeats:** a program that got no answer can send the same request again.
  A `start` with the ID of a session that exists does not make another one, and does not open a closed one.
  If the session is open and its host does not run, it starts the host, as `open` does.
- **Saved sessions:** a `start` with a `file`, the `path` of a saved session, goes on in that session.
  Its `folder` is the one that the saved session ran in.
  The program first looks for the `file` in the list of sessions, since a second session with it could not open it.
- **The list of saved sessions:** the first `saved_sessions` starts a process of the chat host, and the `data` is [what that process answers](../../host/docs/protocol.md#the-command-sessions).
  The runner takes up these two operations in the order in which they come.
  A new search ends one that still runs, and that one fails.
  The process keeps what it read, so end it with `close_saved_sessions` when the person closes the list.
  It also ends with the program's connection.
  Send `refresh: true` when the person opens the list.
- **Order:** the runner works on several requests at once, but on one at a time for each session.
  Wait for the answer before you send what depends on it.
- **Pieces of a mod:** `mod_code` takes the `mod`'s ID, the `hash` of its build and an `offset`.
  Its `data` is `{"code": "<base64>", "bytes": <size of the whole build>}`, with at most 256 KiB of the code.
  It fails if the mod has another build by now, whose hash the next `mods` has.
- **Joining:** `join` takes the address of the `server` and the machine's `token`, which works once.
  The runner exchanges the token for a key, and leaves the server that it had joined before.
  The `data` is `{"machine":"<its name on the server>"}`.
  The runner refuses this operation to an app that came through a server.
- **After `attach`:** the program sends the host's `hello` as its first record to the session.
  The host then sends its `welcome` and `snapshot`.
  A second `attach` replaces the first connection.

## Files in the state folder

The runner writes `sessions/<id>.json` with the session's ID, its folder, whether it is open, and the saved session that it began with.
The chat host writes the [files of its own](../../host/docs/protocol.md#files-in-the-state-folder), which the runner reads twice a second while a program is connected.
What a host prints goes to `logs/<id>.out`.
The last build of each mod that worked is in `mods/<folder>.json`.
The file `server.json` has the address of the server that the runner has joined, and the key for it.
Whoever has this key can take the machine's place on the server, so only the user can read the file.

The file `update.json` says which version the runner could not [update itself](../../server/docs/protocol.md#updates-of-a-runner) to, and why.

The runner listens on `sockets/runner.sock`, which only the user can open.
