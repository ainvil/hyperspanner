# Protocol of the runner (version 2)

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
{"rec":{"t":"welcome","v":2,"version":"…"}}
{"rec":{"t":"sessions","sessions":[Session, …]}}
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
  created: string; // when it was made, as an ISO time. A program can order the sessions of several machines by it
  startedBy: SessionRef | null; // the session that started it, or null if the person did
  guard: boolean; // whether the host keeps the agent from editing files in a main checkout
};

type SessionRef = {
  machine: string; // the ID of the session's machine, or empty for the runner's own
  session: string;
};
```

A session is `open` and not `running` while its host starts, after its host crashed, and after the machine restarted.
The runner does not start the host by itself then: the operation `open` does.

## Requests

```jsonc
{ "rec": { "t": "req", "id": "r1", "op": "start", "session": "<id>", "folder": "~/projects/x" } }
```

The first eleven operations of the table name a `session`.
The `error` of a failed one is a text for the person.

| Op                     | What it does                                                                                                      |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `start`                | Makes a session in `folder`, a full path or one that starts with `~/`, and starts its host                        |
| `open`                 | Starts the host of a session that has none running, on the same pi session                                        |
| `close`                | Stops the host and all that it started. The session stays in the list                                             |
| `remove`               | Does the same, then takes the session off the list and deletes its files in the state folder. Pi's own file stays |
| `create_worktree`      | Makes a Git worktree for the session and sets it up, see [Worktrees](#worktrees)                                  |
| `set_guard`            | Turns the [guard of the main checkouts](../../host/docs/protocol.md#worktrees) `on` (true or false)               |
| `attach`               | Connects this program to the session's host. It fails if the host does not run                                    |
| `detach`               | Ends that connection                                                                                              |
| `send_message`         | Sends a message of one session to another, see [Messages between sessions](#messages-between-sessions)            |
| `await_message`        | Answers once something has become of such a message                                                               |
| `stop_run`             | Stops the run of the session for another one                                                                      |
| `saved_sessions`       | Lists all saved sessions of the agent, newest first, or searches them for the words of `query`                    |
| `close_saved_sessions` | Ends the process that `saved_sessions` started                                                                    |
| `join`                 | Joins a server. The command `hyperspanner-runner join` sends it                                                   |

- **IDs:** the program that sends `start` makes up the session's ID, such as a UUID.
  It can have 1 to 40 letters, digits, `-` and `_`.
- **Repeats:** a program that got no answer can send the same request again.
  A `start` with the ID of a session that exists does not make another one, and does not open a closed one.
  If the session is open and its host does not run, it starts the host, as `open` does.
- **Started by a session:** a `start` with `by`, a `SessionRef`, comes from an agent in that session.
  The runner refuses it while eight sessions that were started this way are open.
  A session that the person opens again counts too.
  The runner never refuses an `open` or a `start` without `by` for this.
- **Closed by a session:** a `close` can have `by` too, see [Reports](#reports).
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
  Only `create_worktree` does not hold up the other operations of its session.
- **Joining:** `join` takes the address of the `server` and the machine's `token`, which works once.
  The runner exchanges the token for a key, and leaves the server that it had joined before.
  The `data` is `{"machine":"<its name on the server>"}`.
  The runner refuses this operation to an app that came through a server.
- **After `attach`:** the program sends the host's `hello` as its first record to the session.
  The host then sends its `welcome` and `snapshot`.
  A second `attach` replaces the first connection.

## Worktrees

An agent can get a Git worktree of its own, so that two sessions can change the same repo at the same time:

```jsonc
{
  "t": "req",
  "id": "r1",
  "op": "create_worktree",
  "session": "<id>",
  "repo": "~/projects/x", // a full path or one that starts with `~/`, of a folder in the repo or in one of its worktrees
  "branch": "fix-y",
  "base": "origin/release" // a commit, a tag or a branch; optional
}
```

The runner makes the worktree and runs the person's script [`setup`](scripts.md).
The `data` is then `{"path":"<the worktree>"}`.

- **Branch:** if the repo has a local branch of this name, the runner checks it out, and ignores the `base`.
  Git refuses this if another worktree has the branch.
  Otherwise, the runner fetches from the remote `origin`, or from the only remote.
  If the remote has the branch, the worktree gets it from there, and it tracks the remote's.
  If not, the runner makes a new branch, which does not track another one.
  It starts at the `base`, or else at the remote's default branch.
  In a repo without a remote, it starts at the commit of the main checkout.
- **Place:** the worktree is `.sessions/<session>/worktrees/<repo>/`, beside the main checkout of the session's first repo.
  If that is taken, as by another branch of the same repo, the name ends in `-2`, `-3` and so on.
  The folder `.sessions/<session>/scratch/` is for other files of the session.
- **Ignored files:** the file `.worktreeinclude` in the main checkout names files that Git ignores, such as `.env`, in the syntax of `.gitignore`.
  The runner copies them from the main checkout before it runs `setup`.
- **Repeats:** a request with the same repo and branch does not make a second worktree.
  If `setup` has not succeeded there, it runs again in the same worktree.
- **Errors:** if `setup` fails, the `error` has the end of its output, and the worktree stays.
- **Time:** the work with Git can take five minutes, and `setup` ten.
  The requests of one session wait for each other.
  So do those of several sessions for the same repo, until Git is done.
- **Guard:** the chat host keeps the agent from [editing files in a main checkout](../../host/docs/protocol.md#worktrees).
  The request `{"op":"set_guard","session":"<id>","on":false}` turns that off for one session, also for a closed one, and `"on":true` turns it on again.
  It takes effect at once, and is for the app: the agent has no tool for it.
- **End of the session:** `close` and `remove` end a `create_worktree` that runs, and its script.
  The worktrees stay, also after `remove`, since they can hold work.
  To delete one after that, use `git worktree remove` in the main checkout.

## Messages between sessions

An agent in one session can send a message to another session on the same machine:

```jsonc
{
  "t": "req",
  "id": "r1",
  "op": "send_message",
  "session": "<the session that gets it>",
  "by": { "machine": "", "session": "<the sender>" },
  "message": "<an ID that the sender makes up>",
  "text": "…",
  "mode": "auto", // or "followUp" or "steer", as in the host's `send`; optional
  "report": true // false: the sender gets no reports; optional
}
```

The runner gives the message to the [chat host](../../host/docs/protocol.md#messages-of-other-sessions) in the sender's name, and the `data` is the host's answer, such as `{"disposition":"started"}`.
If the host got the message and its answer is lost, the `disposition` is `unknown`, and the sender's report says what became of the message.

- **Repeats:** a sender that got no answer sends the request again with the same `message`.
  The other session gets the message once, and the sender gets its reports once.
- **Errors:** after an error, the other session does not have the message, and no report follows.
  The runner refuses a message to a session that is closed or has no running host.
  It also refuses one to a host that is too old to keep what became of a message: the person has to close that session and open it again.

### Reports

The sender gets one report for each question that the run with its message asks the person, and one for the end of that run.
A report is a message of its own, which the agent gets at its next step, or which starts a run.

- The reports that are new at the same time come as one message, which lists each.
  So a session that was closed gets one message once it is open again.
- In the report's [`fromSession`](../../host/docs/protocol.md#messages-of-other-sessions) is the session that it is about, or the first of several.
  The message's ID starts with `report-`.
- If a session was closed or removed, the report says so.
- A run can also end because its host does.
  The report then does not wait for the session's next host.
  But if the run has left a [question](../../host/docs/protocol.md#questions-after-a-restart) open, it goes on with the person's answer, and only then comes the report about its end.
  This holds for a closed session too.
- A report never causes a report, and neither does a run that the person starts.
- **Own stops:** if the sender itself stops the run with `stop_run`, or closes the session with `close`, it gets no report about the messages that end by that.
  Both name it in `by`, which `stop_run` always needs.
- **Limit of runs:** if the sender's host refuses a report since [100 runs went by without the person](../../host/docs/protocol.md#messages-of-other-sessions), the report waits until the person writes.
- If pi does not take a report, the runner sends it again with a new ID.
  It waits a second before the first repeat and twice as long before each further one, up to five minutes.
- **Exactly once:** this holds also if the runner, a host or pi ends meanwhile, with one exception.
  If a host is killed just after pi took a message and before the host wrote that down, the message counts as `lost`.
  So a report then comes twice, and the report about another message says wrongly that it did not reach the agent.

### Waiting for a message

The request `{"op":"await_message","session":"…","message":"…","questions":1}` gets its answer once the message has ended, or its run has asked more questions than the number in `questions`:

```jsonc
{
  "questions": ["Delete the folder?"], // those after the first `questions` ones
  "end": null, // or "done", "failed", "stopped" or "lost"
  "session": "open" // or "closed" or "removed"
}
```

- A program that wants the end asks again with the new number of questions, until `end` is set or the `session` is `removed`.
- It works without a running host, and also after the connection or the runner has ended.
  If the session was removed more than a minute ago, or the runner started since then, the `end` is null and the `session` is `removed`: the runner does not know the message any more.
- As long as the session is open, the runner also waits for a message that the host has not got yet.

## The command `mcp`

An agent gets the operations above as tools, from the MCP server `hyperspanner-runner mcp --session <id> --state-dir <dir>`.
The session is the agent's own, and is the `by` of all that the server asks the runner for.
The server speaks MCP over its input and output, and ends when its input ends.
The runner gives each chat host the path of the runner's program, and the host's extension `host/extension/hyperspanner-mcp.ts` hands the server to pi, which shows the tools as `mcp__hyperspanner__<tool>`.
A server with the name `hyperspanner` in the person's `mcp.json` takes its place.

| Tool              | Arguments                                          | What it asks for                                                             |
| ----------------- | -------------------------------------------------- | ---------------------------------------------------------------------------- |
| `create_worktree` | `repo`, `branch`, `base?`                          | `create_worktree`                                                            |
| `list_machines`   |                                                    | Whether the runner answers. It lists only the agent's own machine            |
| `list_sessions`   |                                                    | The record `sessions`, open sessions first                                   |
| `read_session`    | `session`, `before?`                               | `attach`, and the host's `snapshot` and `history`                            |
| `start_session`   | `folder`, `message`, `title?`, `model?`, `report?` | `start`, the host's `models`, `set_model` and `set_name`, and `send_message` |
| `send_message`    | `session`, `message`, `after_run?`, `report?`      | `send_message`, with the mode `followUp` for `after_run`                     |
| `stop_run`        | `session`                                          | `stop_run`                                                                   |
| `close_session`   | `session`                                          | `close`                                                                      |

- **The new worktree:** the answer of `create_worktree` is a JSON object, `{"path":"<the worktree>","note":"…"}`.
  If `setup` fails, the answer is the error, with the end of the script's output.
- **Time:** the answer of `create_worktree` can take many minutes.
  Until then, the server sends MCP's progress notifications every five seconds, since pi gives up after three minutes without one.
- **Only what an agent started:** the tools `stop_run` and `close_session` refuse a session whose `startedBy` is null.
  This protects against mistakes, and not against an attack: the runner does the operations for everybody.
- **The agent's own session:** these two and `send_message` refuse it.
- **A long list:** if `list_sessions` would have more than 20 KB, it leaves out the oldest closed sessions, and says how many.
- **The new session's ID:** the answer of `start_session` is a JSON object, `{"session":"<id>","note":"…"}`, so that a card can read the ID from it.
  The `note` is for the agent.
- **A start that fails:** if the model is unknown or the message is refused, the server removes the new session again.
- **Repeats:** if the connection to the runner ends before the answer, the tool answers with an error that asks the agent to call it again.
  The server makes up the IDs of a new session and of a message, and keeps them after such an error.
  The next call of the tool with the same arguments uses them again, so nothing is done twice.
  The IDs are lost if the server itself ends.
- **No runner:** the tools stay, and answer with an error until the runner is back.
- **The text of `read_session`** has at most 20 KB, newest last, and leaves out what the agent thinks and the output of tools.
  If there is earlier text, the answer names the place for `before`, which can be in the middle of a long message.
  The place is valid until the session's host ends.

## Files in the state folder

The runner writes `sessions/<id>.json` with the session's ID, its folder, whether it is open, the saved session that it began with, and the session that started it.
If the session has worktrees, the file also has the folder `dir` that holds them, the `worktrees`, and in `variables` what `setup` has set for the session's commands:

```jsonc
{
  "dir": "/home/me/projects/.sessions/<id>",
  "worktrees": [
    // oldest first
    {
      "checkout": "/home/me/projects/x", // the repo's main checkout
      "branch": "fix-y", // the one in the request
      "path": "/home/me/projects/.sessions/<id>/worktrees/x",
      "made": true, // false while Git makes it
      "setUp": true // `setup` has succeeded, or there is none
    }
  ],
  "variables": { "R_LIBS": "/home/me/projects/.sessions/<id>/library" },
  "guardOff": true // missing if the guard is on
}
```

The chat host reads this file for [what it does with the worktrees](../../host/docs/protocol.md#worktrees).
The output of the last `setup` is in `logs/<id>.setup.out`, and the variables that it writes are in `setup/<id>.env` while it runs.
The chat host writes the [files of its own](../../host/docs/protocol.md#files-in-the-state-folder), which the runner reads twice a second while a program is connected.
The file `reports.json` has the messages that each session waits for, and the report that is on its way to it.
A message is in it from before the runner sends it until pi has taken the report about its end.
What a host prints goes to `logs/<id>.out`.
The file `server.json` has the address of the server that the runner has joined, and the key for it.
Whoever has this key can take the machine's place on the server, so only the user can read the file.

The file `update.json` says which version the runner could not [update itself](../../server/docs/protocol.md#updates-of-a-runner) to, and why.

The runner listens on `sockets/runner.sock`, which only the user can open.
