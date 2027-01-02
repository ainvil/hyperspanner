# Protocol of the runner (version 2)

The contract between the runner and a program that connects to it, such as the app.
The app reaches the runner through the server, as the [protocol of the server](../../server/docs/protocol.md#connection-from-an-app-to-a-runner) describes.
So does the runner of [another machine](#sessions-on-other-machines), if the person allows it.
A program on the same machine can also connect to the Unix socket `sockets/runner.sock` in the state folder, as `hyperspanner-runner join` does.
The records are the same on all of these ways.
Both sides send JSON records in UTF-8, one per line, split on `\n` only.

A record has one of three forms:

```jsonc
{"session":"<id>","rec":{…}}   // to or from the chat host of that session
{"terminal":"<id>","rec":{…}}  // to or from that terminal
{"rec":{…}}                    // to or from the runner itself
```

The runner passes the `rec` of a chat host on unread.
The [protocol of the chat host](../../host/docs/protocol.md) says what it holds.
The section [Terminals](#terminals) says it for a terminal.

## Records of the runner

```jsonc
{"rec":{"t":"welcome","v":2,"version":"…"}}
{"rec":{"t":"sessions","sessions":[Session, …]}}
{"rec":{"t":"terminals","terminals":[Terminal, …]}}
{"rec":{"t":"res","id":"r1","ok":true,"data":{}}}      // or {"ok":false,"error":"text"}
{"rec":{"t":"detached","session":"<id>"}}             // or "terminal":"<id>"
```

- The `welcome` comes first.
  Its `v` is the version of this protocol, `ProtocolVersion` in `runner/internal/runner/client.go`.
  Raise it with a change that breaks existing clients.
  A program on the same machine also gets `"server":{"reached":true,"machine":"<id>"}`, which says whether the runner has reached its server since it started.
  The `machine` is the ID that this machine had there last, and is missing before that.
  The `web` is the form of its web addresses, and is missing if the server has none.
  The `error` beside it says why the last try failed.
- The record `sessions` has the whole list, oldest session first.
  It comes after the `welcome` and after each change.
- The record `terminals` comes at the same times, with all [terminals](#terminals), oldest first.
  A runner from before the terminals never sends it.
- A `res` answers the request with the same `id`.
  The changes that an operation makes to the lists come before its `res`.
- The runner sends `detached` if the connection to a session's host ended without a `detach`, such as after a crash.
  It also sends one for each record to a session that the program is not attached to.
  Both hold for a terminal too.

```ts
type Session = {
  id: string;
  folder: string;
  project?: string; // the name of the folder in `~/projects` that `folder` is or lies in, if it does. The server knows whether that is a project
  open: boolean; // the person wants it open
  running: boolean; // its chat host runs and can be reached
  title: string | null; // null until a host has known it
  phase: string | null; // the chat host's phase, or null if it does not run
  file: string | null; // the agent's own file of the session, or null until it is known
  asks: boolean; // a question of one of pi's extensions waits for an answer. Also true without a host, if the next host asks it again
  created: string; // when it was made, as an ISO time. A program can order the sessions of several machines by it
  startedBy: SessionRef | null; // the session or the plugin that started it, or null if the person did
  guard: boolean; // whether the host keeps the agent from editing files in a main checkout
  worktrees: Worktree[]; // those that are there, oldest first
  waitsFor?: SessionRef[]; // the sessions on other machines from which it expects reports, if there are any
  reports?: number; // how many reports the messages to this session have led to so far, if there are any. The server compares it with the last one
  runs?: { finished: number; failed: number; questions: number }; // what has happened since the session started. Missing if its chat host is from before the counts
};

type Worktree = {
  checkout: string; // the repo's main checkout
  path: string;
  branch: string; // the one that it is on now, or empty if it is on none
};

type SessionRef = {
  machine: string; // the ID of the session's machine, or empty for the runner's own
  session: string;
  plugin?: string; // the ID of a plugin, which stands here in place of a session. The other two are then empty
};
```

The counts in `runs` come from the [chat host's file](../../host/docs/protocol.md), and only grow.
The fields `finished` and `failed` count the runs that have ended without and with an error, and `questions` those that a run has asked the person.
A run that somebody stopped is in neither.
If the chat host has ended during a run, without its end in the file, the runner counts that run as failed.
The server finds out from the counts [what to tell the plugins](../../server/docs/protocol.md#events-for-server-parts).

A session is `open` and not `running` while its host starts, after its host crashed, and after the machine restarted.
The operation `open` then starts the host, and so does a message or a report for the session.

## Requests

```jsonc
{ "rec": { "t": "req", "id": "r1", "op": "start", "session": "<id>", "folder": "~/projects/x" } }
```

The operations down to `use` name a `session`.
The `error` of a failed one is a text for the person.

| Op                     | What it does                                                                                                      |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `start`                | Makes a session in `folder`, a full path or one that starts with `~/`, and starts its host                        |
| `open`                 | Starts the host of a session that has none running, on the same pi session                                        |
| `close`                | Stops the host and all that it started. The session stays in the list                                             |
| `remove`               | Does the same, then takes the session off the list and deletes its files in the state folder. Pi's own file stays |
| `archive`              | Keeps the session's files, and removes its worktrees and all that it started, see [Archiving](#archiving)         |
| `restore`              | Brings an archived session back into the list, as a closed one                                                    |
| `create_worktree`      | Makes a Git worktree for the session and sets it up, see [Worktrees](#worktrees)                                  |
| `run_start`            | Runs the script `start` for the session's chat host, see [The script start](#the-script-start)                    |
| `agent_parts`          | Gets what plugins bring for the agent, see [Parts for the agent](#parts-for-the-agent)                            |
| `set_guard`            | Turns the [guard of the main checkouts](../../host/docs/protocol.md#worktrees) `on` (true or false)               |
| `attach`               | Connects this program to the session's host. It fails if the host does not run                                    |
| `detach`               | Ends that connection                                                                                              |
| `send_message`         | Sends a message of one session to another, see [Messages between sessions](#messages-between-sessions)            |
| `await_message`        | Answers once something has become of such a message                                                               |
| `stop_run`             | Stops the run of the session for another one                                                                      |
| `start_session`        | Starts a session for a plugin and sends its first message, see [Sessions and plugins](#sessions-and-plugins)      |
| `read_session`         | Returns a part of the conversation, see [the same place](#sessions-and-plugins)                                   |
| `use`                  | Says that the person uses the session in an app, see [What needs the machine](#what-needs-the-machine)            |
| `open_terminal`        | Starts a terminal, see [Terminals](#terminals)                                                                    |
| `close_terminal`       | Ends a terminal and all that runs in it                                                                           |
| `attach_terminal`      | Connects this program to a terminal, which sends it the last part of its output                                   |
| `detach_terminal`      | Ends that connection                                                                                              |
| `archived_sessions`    | Lists the archived sessions, the one that was archived last first                                                 |
| `saved_sessions`       | Lists all saved sessions of the agent, newest first, or searches them for the words of `query`                    |
| `close_saved_sessions` | Ends the process that `saved_sessions` started                                                                    |
| `list_machines`        | Lists the person's machines, see [Sessions on other machines](#sessions-on-other-machines)                        |
| `create_machine`       | Has the server create a machine, see [Machines for agents](#machines-for-agents)                                  |
| `get_machine`          | Asks the server how a machine is                                                                                  |
| `start_machine`        | Has the server start a machine                                                                                    |
| `stop_machine`         | Has the server stop a machine that nothing needs                                                                  |
| `delete_machine`       | Has the server ask the person whether to delete a machine                                                         |
| `list_plugins`         | Lists the person's plugins and what waits for them, see [Plugins for agents](#plugins-for-agents)                 |
| `link_plugin`          | Has the server ask the person whether to link a `folder`                                                          |
| `list_projects`        | Lists the person's projects and what waits for them, see [Projects for agents](#projects-for-agents)              |
| `place_project`        | Has the server ask the person whether to put a `project` on a `machine`                                           |
| `update_project`       | Has the server run the scripts of a `project`, or of `personal/`                                                  |
| `read_project_output`  | Asks the server what such a script has printed                                                                    |
| `list_tools`           | Lists the tools of plugins, see [Tools of plugins](#tools-of-plugins)                                             |
| `call_tool`            | Has a plugin answer the call of a tool                                                                            |
| `connect_machine`      | Makes this connection one to another machine                                                                      |
| `join`                 | Joins a server. The command `hyperspanner-runner join` sends it                                                   |
| `hold`                 | Starts nothing new for anybody else, see [the end of the machine](#what-the-end-of-the-machine-would-lose)        |
| `find_loss`            | Looks for what would be lost with the machine, see [the same place](#what-the-end-of-the-machine-would-lose)      |

- **IDs:** the program that sends `start` makes up the session's ID, such as a UUID.
  It can have 1 to 40 letters, digits, `-` and `_`.
- **Repeats:** a program that got no answer can send the same request again.
  A `start` with the ID of a session that exists does not make another one, and does not open a closed one.
  If the session is open and its host does not run, it starts the host, as `open` does.
- **The session that asks:** the `machine` of a `by` is empty.
  If the request comes from another machine, the runner puts in the ID that the server named for the connection, whatever the request says.
- **Started by a session:** a `start` with `by`, a `SessionRef`, comes from an agent in that session.
  The runner refuses it while eight sessions that were started this way are open.
  Each plugin can have eight more, see [Sessions and plugins](#sessions-and-plugins).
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
- **Warnings:** the `data` of `open`, `archive` and `restore` is `{"warnings":["…"]}`, with texts for the person.
  The list is mostly empty.
- **Order:** the runner works on several requests at once, but on one at a time for each session.
  Wait for the answer before you send what depends on it.
  Only `create_worktree`, `run_start` and `agent_parts` do not hold up the other operations of their session.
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
The `data` is then `{"path":"<the worktree>","output":"…"}`.
The `output` is the end of what `setup` has printed, and empty if it did not run.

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
  To delete them with the session, use [`archive`](#archiving) instead.
  To delete one after a `remove`, use `git worktree remove` in the main checkout.

## The script start

The chat host sends this each time before it starts pi:

```jsonc
{ "t": "req", "id": "1", "op": "run_start", "session": "<id>" }
```

The runner runs the person's script [`start`](scripts.md#what-the-script-start-gets), and the `data` is `{"variables":{"VAULT_TOKEN":"…"}}`.
Without the script, the `variables` are empty, and the answer comes at once.

- **Errors:** if the script fails or takes longer than a minute, the `error` has the end of its output.
  The host then starts pi without the variables.
- **Secrets:** the runner does not write the variables to a disk, and answers only a program on the same machine.
- **End of the connection:** the script ends with the connection that asked for it, and with its chat host.
  So a host that starts pi anew meanwhile closes the connection and asks again.
- **Beside other scripts:** `run_start` does not hold up the other operations of its session, and `setup` can run at the same time.

## The form of the web addresses

The runner sets the variable `HYPERSPANNER_WEB_ADDRESS` for each chat host that it starts, and so for pi and the commands of the agent.
It holds the form of the [web addresses](../../server/docs/protocol.md#web-addresses) of this machine, as in `https://{port}--dev-box.apps.example.com`.
The agent puts the port of its web server in place of `{port}`.

- The runner gets the form from its server, each time it connects.
  The variable is missing if the server has no web addresses, and if the runner has not reached the server since it started.
- A session that is open keeps the variable that it has, until it is closed and opened again.

## Parts for the agent

The chat host sends this each time before it starts pi:

```jsonc
{ "t": "req", "id": "1", "op": "agent_parts", "session": "<id>" }
```

The runner gets the [parts of plugins for the agent](../../server/docs/protocol.md#parts-for-the-agent) from the server.
The `data` is `{"parts":[{"plugin":"tickets","folder":"/…/agents/<session>/tickets"}],"error":""}`.
Each `folder` has the layout of a package for pi, and the host gives it to pi with `-e`.

- **Each session has folders of its own,** and the runner replaces them only when pi starts. So a new version does not change them during a run.
- **Errors:** if the server does not answer within 20 seconds, or a part cannot be saved, the folders stay as they were.
  The `parts` are then those of pi's last start, and the `error` says why.
- **Without a server,** there are no parts.
- **Only the chat host** on the same machine can ask for them.

## Terminals

A terminal runs the person's login shell on this machine:

```jsonc
{
  "t": "req",
  "id": "r1",
  "op": "open_terminal",
  "terminal": "<an ID that the program makes up>", // as that of a session
  "folder": "~/projects/x", // a full path or one that starts with `~/`, or `~` for the home folder
  "session": "<id>", // in place of the `folder`
  "cols": 80, // optional, as are the rows
  "rows": 24
}
```

With a `session`, the terminal starts where the [commands of its agent](../../host/docs/protocol.md#worktrees) do: in its newest worktree that is there, or else in its folder.
It also gets the variables that the script `setup` has set.

The record `terminals` lists those that run:

```ts
type Terminal = {
  id: string;
  folder: string; // the one in which it started
  session?: string; // the one that it was opened from, if it was
  created: string; // as an ISO time
};
```

A program sends `attach_terminal` with the ID of the `terminal`, and then gets and sends these records:

```jsonc
{"terminal":"<id>","rec":{"t":"size","cols":80,"rows":24}}            // from the terminal: its size, at first and after each change
{"terminal":"<id>","rec":{"t":"output","reset":true,"seen":true,"data":"<Base64>"}} // from the terminal
{"terminal":"<id>","rec":{"t":"ack","bytes":32768}}                   // to the terminal: the program has shown so much more of the `data`
{"terminal":"<id>","rec":{"t":"input","text":"ls\r"}}                  // to the terminal: what the person types
{"terminal":"<id>","rec":{"t":"size","cols":100,"rows":30}}           // to the terminal: its new size
```

- **Output:** the first `output` has `reset`, and begins the last part of the output, which is about 256 KiB, or up to twice as much, if there was so much.
  For a `reset`, the program clears its terminal, also its modes, and then shows the `data`.
  The `data` is bytes, and can end in the middle of a character.
- **Questions in the output:** a program in the terminal can ask something, such as where the cursor is, and reads the answer as if the person had typed it.
  An `output` with `seen` has `data` for which a program has sent an `ack`, or which another program has got that is still attached.
  Do not answer the questions in it, so that each one gets one answer.
  Send the `ack` for a question after its answer: if the program goes before its `ack`, the next one gets the question without `seen`.
- **Acknowledgements:** a program that has 128 KiB of `data` without an `ack` gets no more until it sends one.
  So the records of chats on the same connection never wait behind more than that of each terminal.
- **A slow program:** the terminal waits for nobody.
  If a program falls so far behind that the terminal has dropped what comes next, it gets an `output` with `reset` again, with the last part.
- **Several programs** can be attached to one terminal.
  They share its size, which is the one that came last.
- **Repeats:** an `open_terminal` for a terminal that runs does nothing, and neither does a `close_terminal` for one that is gone.
- **What outlives what:** a terminal goes on without programs, and while the runner is stopped or updates itself.
- **The end:** a terminal ends if its shell exits, with `close_terminal`, or with the machine.
  All that still runs in it then ends too, also in the background.
  The program gets the list without the terminal, and then `detached`.
  After a `detached` for a terminal that is still in the list, attach again.
  If the terminal's process was killed, that fails, and the list follows within a second.
  Archiving a session ends those that began in its worktrees, and deleting the machine ends all.
  If a project [leaves the machine](projects.md#when-a-project-leaves-the-machine), those in its folder and in the worktrees of its repos end.
- **Input that nobody reads:** the terminal keeps 1 MiB of it, and drops an `input` that does not fit any more.
- **Secrets:** the runner and the terminal's process keep what is typed or shown in memory, and write it neither to a log nor to the disk.
  The shell can have a file with its history.
- **Who can use them:** every program that can start a session, so also [another machine](#sessions-on-other-machines) that the person lets reach this one.

A terminal's process is `hyperspanner-runner terminal`, in a systemd scope of its own in the slice of the sessions.
If there is no memory left, Linux ends the programs in a terminal before pi and the chat hosts, as it does with those that an agent starts.

## SSH

For each [SSH connection](../../server/docs/protocol.md#ssh-connection-to-a-machine) that comes through the server, the runner starts OpenSSH's `sshd` as its own user.
This `sshd` talks over a socket that the runner hands it, so it does not listen on a port.

- **Who gets in:** only whoever has the key that came with this connection. There are no passwords.
- **Settings of its own:** it does not read those of the machine's own `sshd`, nor anything in `~/.ssh`.
  Commands, terminals, SFTP, and the forwarding of ports, sockets and agents work.
- **The environment:** the shell gets the `HOME` and the `XDG_RUNTIME_DIR` of the runner, and `LANG` and `LC_*` from the client.
  PAM does not run, so what a machine sets through it, such as in `/etc/environment`, is missing.
- **The end:** the `sshd` and a shell in a terminal end with the connection.
  A program that was started with `nohup` goes on, as does a command without a terminal that does not notice the end of its input.
- **An update of the runner** ends the connections, since they go through the runner.
- **Memory:** the `sshd` and what it starts run in the slice of the sessions, in a scope of their own, `<id>.ssh`.

The runner finds `sshd` on its `PATH`, in `/usr/sbin` or in `/usr/local/sbin`, and needs `ssh-keygen` for the host key.

## Archiving

The request `{"op":"archive","session":"<id>"}` does this:

1. The runner looks for work that would be lost: changes that are not committed, and commits that no remote has.
   It fetches first, and asks each remote which commits it has now.
   If it finds any, it refuses, and the session goes on.
2. It ends the chat host and all that it started, and the [terminals](#terminals) in its worktrees, and looks again, since the agent could still work until now.
   From here on, the session is closed.
3. It copies the session's files into the folder `archive/<id>/` in the state folder, and runs the person's script [`archive`](scripts.md#what-the-scripts-archive-and-restore-get).
4. It runs the script `teardown` for each worktree, and looks for work a last time.
5. It deletes the worktrees and the folder `.sessions/<session>/`.
6. It deletes the files where they came from, also pi's own file, so the list of saved sessions does not show the session any more.
   The session is then archived, and not in the record `sessions`.

- **Work that would be lost:** the answer names it in its `error`, and also in its `data`:

  ```jsonc
  {
    "t": "res",
    "id": "r1",
    "ok": false,
    "error": "the session is not archived, since this work would be lost: …",
    "data": {
      "lost": [
        {
          "path": "/home/me/projects/.sessions/<id>/worktrees/x",
          "changes": ["?? new.ts", " M old.ts"], // as `git status --porcelain` names them
          "commits": ["1a2b3c4 Fix y"], // newest first
          "problem": "" // why the runner could not look into this worktree, if it could not
        }
      ],
      "warnings": [] // such as that a remote did not answer
    }
  }
  ```

  Each list ends with a text such as `and 7 more` after twenty entries.
  With `"lose":true`, the request goes on in spite of such work.
  Only the person can say that, so the runner refuses it together with `by`.
  In a repo without a remote, all commits count.

- **Not named:** files that Git ignores, and all files in `.sessions/<session>/` outside the worktrees, such as those in `scratch/`.
  Archiving deletes them.
- **If a remote does not answer,** the runner compares with what it last knew, and says so in the `warnings`.
- **Branches:** the runner deletes the branch of a worktree only if it has made that branch itself and a remote has all its commits.
  Otherwise the branch stays in the repo, also after `"lose":true`.
- **Other sessions:** the runner refuses if another open session works in `.sessions/<session>/`, or if another session or program has the same transcript.
- **If a step fails,** the `error` says why, and for a script it has the end of its output.
  The session is in the list, as a closed one.
  The next `archive` goes on at the step that failed, so a script that has succeeded does not run again, unless the transcript has changed since.
  An `open` instead brings back what is missing, as `restore` does, and the session goes on.
  Both also work after the runner has ended at any step.
- **Time:** each script can take ten minutes, and the work with Git five in each step.
  The other operations of the session wait until then.

The request `{"op":"restore","session":"<id>"}` runs the script `restore` and puts the files back at their old place.
It then makes each worktree again, and runs `setup` in it.
The session is closed after that, and the program opens it with `open`.

- **Worktrees:** each one is at its branch, which is the one in the repo, or else the remote's.
  If neither has the branch, the runner makes it again at the commit that the worktree had.
  If another worktree has the branch, the new worktree is at the commit, without a branch.
- **If neither the repo nor a remote has the commit any more,** a warning says so, and the session goes on without that worktree.
- **If a worktree does not come back for another reason,** such as a remote that does not answer, a warning says so too.
  Another `restore` tries it again, also while the session is open.
  So does the next `open` after a `close`.
- **If `setup` fails,** that is a warning, and the tool `create_worktree` runs it again.
- **If the script `restore` fails,** or a file is missing or not as it was archived, the session stays archived.

**To delete an archived session for good,** send `{"op":"remove","session":"<id>","archived":"<time>"}` after the person has said yes to that.
The `archived` is the one from the `data` of `archived_sessions`.
If somebody has restored the session since then, the runner refuses, also if the session is archived again.
Otherwise, the runner deletes all that it has of the session, which can be the only copy of the transcript.
What the script `archive` has put elsewhere stays, and so do the branches of the session's worktrees.
If the runner ends before it has deleted everything, the session is still archived, and the next such `remove` completes the work.

The operation `open` refuses an archived session, and so does `remove` without `archived`.
For a sender that waits for one of its messages, an archived session is a `removed` one.
So if the session has an open question, the message ends as `stopped`. Restoring brings the question back for the person, but the sender gets no further report.

**From another machine,** a program can archive and restore sessions as it can close and remove them, if the person lets that machine [reach this one](#sessions-on-other-machines).
For an agent's tool, the own runner passes on `archive`, but never `lose` or `restore`.
The runner also refuses a `remove` with `archived` that has a `by`.

The `data` of `archived_sessions` is this:

```ts
type Archived = {
  sessions: {
    id: string;
    folder: string;
    project?: string; // as in `Session`, and so is `runs`
    runs?: { finished: number; failed: number; questions: number };
    title: string | null;
    created: string;
    archived: string; // when archiving began, as an ISO time
    startedBy: SessionRef | null;
    // Oldest first. The `remote` is the address of the repo's remote without a password, or empty if it has none.
    // The `branch` is empty if the worktree was on none.
    worktrees: { checkout: string; remote: string; branch: string; commit: string }[];
  }[];
};
```

## The list on the server

While the runner is connected to its server, it sends the server the [list of its sessions](../../server/docs/protocol.md#lists-of-sessions).
It has the same sessions as the record `sessions`, and the archived ones as in the `data` of `archived_sessions`.

- The runner sends the whole list after it has connected and after each change, also if no program is connected to it.
- It sends at most one list in a second, so changes that follow each other quickly go in one request.
- If a request fails, the runner sends the newest list a little later, at most ten seconds.
- A list can have 8 MiB. From a longer one, the runner leaves out the sessions that were archived first.

## Messages between sessions

An agent in one session can send a message to another session, here one on the same machine:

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

The runner gives the message to the [chat host](../../host/docs/protocol.md#messages-of-other-sessions-and-plugins) in the sender's name, and the `data` is the host's answer, such as `{"disposition":"started"}`.
If the host got the message and its answer is lost, the `disposition` is `unknown`, and the sender's report says what became of the message.

- **Repeats:** a sender that got no answer sends the request again with the same `message`.
  The other session gets the message once, and the sender gets its reports once.
- **Errors:** after an error, the other session does not have the message, and no report follows.
  The runner refuses a message to a session that is closed.
  If the session is open and its host does not run, the runner starts the host first.
  It also refuses one to a host that is too old to keep what became of a message: the person has to close that session and open it again.

The sender can also be a [plugin](#sessions-and-plugins), which gets no reports.

### Reports

The sender gets one report for each question that the run with its message asks the person, and one for the end of that run.
A report is a message of its own, which the agent gets at its next step, or which starts a run.

- The reports that are new at the same time come as one message, which lists each.
  So a session that was closed gets one message once it is open again.
  If a session is open and its host does not run, the runner starts the host for the report.
- In the report's [`fromSession`](../../host/docs/protocol.md#messages-of-other-sessions-and-plugins) is the session that it is about, or the first of several.
  The message's ID starts with `report-`.
- If a session was closed or removed, the report says so.
- A report about a session on another machine names that machine too.
- A run can also end because its host does.
  The report then does not wait for the session's next host.
  But if the run has left a [question](../../host/docs/protocol.md#questions-after-a-restart) open, it goes on with the person's answer, and only then comes the report about its end.
  This holds for a closed session too.
- A report never causes a report, and neither does a run that the person starts.
- **Own stops:** if the sender itself stops the run with `stop_run`, or closes the session with `close`, it gets no report about the messages that end by that.
  Both name it in `by`, which `stop_run` always needs.
- **Limit of runs:** if the sender's host refuses a report since [100 runs went by without the person](../../host/docs/protocol.md#messages-of-other-sessions-and-plugins), the report waits until the person writes.
- If pi does not take a report, the runner sends it again with a new ID.
  It waits a second before the first repeat and twice as long before each further one, up to five minutes.
- **Exactly once:** this holds also if the runner, a host or pi ends meanwhile.
- **Messages in a queue:** if a host ends before pi has taken a message of another session or a plugin, the chat's [next host](../../host/docs/protocol.md#the-queue-after-a-restart) sends it.
  The runner starts that host by itself if the session is open.
  It tries again after a pause, which grows from a second up to five minutes.
  If the session is closed, removed or archived first, the message is `lost`.

### Waiting for a message

The request `{"op":"await_message","session":"…","message":"…","questions":1}` gets its answer once the message has ended, or its run has asked more questions than the number in `questions`:

```jsonc
{
  "questions": ["Delete the folder?"], // those after the first `questions` ones
  "end": null, // or "done", "failed", "stopped" or "lost"
  "session": "open", // or "closed" or "removed"
  "title": "Fix the parser", // the session's
  "known": true // the session's host has got the message
}
```

- A program that wants the end asks again with the new number of questions, until `end` is set or the `session` is `removed`.
- It works without a running host, and also after the connection or the runner has ended.
  If the session was removed more than ten minutes ago, or the runner started since then, the `end` is null and the `session` is `removed`: the runner does not know the message any more.
- With `"now":true`, the answer comes at once, whatever has become of the message.
- If the session is open and its host has not got the message within 30 seconds, the `end` is `lost`.
  The sender can still repeat the message after that.

## What needs the machine

The server can [put the machine to sleep](../../server/docs/protocol.md#sleep) if it has created it.
The runner therefore tells the server what needs the machine, as a list that an app can show:

```ts
type Need = {
  kind: string;
  session?: string; // the ID of the session that it belongs to, if it is one's
  text?: string; // more about it
};
```

| `kind`      | What needs the machine                                                                                                               | The `text`            |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------ | --------------------- |
| `agent`     | An agent works, or its host has a message that waits. An agent that only waits for the person's answer does not count                |                       |
| `subagent`  | Subagents of the session work                                                                                                        | How many              |
| `process`   | The session has processes in the background: those of pi's extension, and those that lost their parent, as after `nohup` or with `&` | How many, or its name |
| `script`    | A [script](scripts.md) of the session runs, or without a `session` the runner [sets up projects](projects.md)                        |                       |
| `plugin`    | The [machine part](../../server/docs/protocol.md#machine-parts) of a plugin works on a call                                          | The plugin's ID       |
| `operation` | The runner works on a request, such as Git for a worktree                                                                            | The operation         |
| `use`       | The person uses the session in an app                                                                                                |                       |
| `terminal`  | A command runs in a [terminal](#terminals), also in the background, or the person has just typed in one                              | The command, if any   |
| `ssh`       | Somebody is logged in over SSH, through the server or the machine's own `sshd`                                                       | How many logins       |
| `report`    | A report is on its way, or the runner has yet to ask another machine for one                                                         | The machine           |
| `update`    | The runner updates itself                                                                                                            | The version           |
| `unknown`   | The runner cannot find out whether something needs the machine                                                                       | Why                   |

- **What does not count:** a chat that is only open on a screen, an open question, and a session that waits for a report.
  Two kinds of questions do count: one with a time limit, since the agent goes on by itself after that, and one that no tool of the agent has asked, such as a command's.
- **Use:** an app sends the operation `use` once a minute while the person uses a session.
  It counts for 90 seconds.
- **Terminals:** one that only shows its shell's prompt does not count, and neither does what the shell's start files have started, such as an agent for SSH keys.
  The runner takes that to be all that runs when the person first presses Enter, and what is in the shell's own process group.
  A daemon that a command has started does not count either, since it has left the shell's session.
  A key counts for five seconds, and after that the server's time begins.
- **SSH:** a connection through the server counts until it ends, also if nobody types.
  What it has left running does not count.
- **The person's use of a page at a web address** is not in this list.
  The runner does not know of it, and the [server](../../server/docs/protocol.md#sleep) adds it.
- **Before the machine sleeps,** the runner asks each host and each machine that it waits for, and does not rely on what they said last.
  While it asks, nothing new begins.
- **Once the machine is about to sleep,** the runner ends the connection of a program that asks for something new, without an answer, and passes nothing more on to a host.
  The program then sends the same request again, which wakes the machine.
- **Hosts from before this version** do not say what they do, so they count as `unknown` until the person closes and opens the session.
- **Not noticed:** what runs outside the session's own processes, such as a container that `docker run -d` has started, a program in a `tmux` that nobody shows, or a program that goes on after an SSH login has ended.
  For such work, set the machine's time to `"never"`.

## What the end of the machine would lose

The server can [delete the machine](../../server/docs/protocol.md#deleting-a-machine) if it has created it.
It then opens a connection of its own to the runner, and sends these two operations, which the runner refuses to an app and to another machine.

**The operation `hold`:** from now on, the runner starts nothing new, except for what comes over this connection.
It refuses all other operations that change something, with an `error` that says that the machine is being deleted.
This lasts until the connection ends, or until another connection sends `hold`.

**The operation `find_loss`** looks at the whole machine.
With `"stop":true`, it first ends all agents and what they started, all terminals, and all [SSH connections](#ssh) through the server with what they have left running. It then waits for what else the runner was working on.
The sessions stay open then, so their agents start again if the machine is not deleted.
The terminals do not.
The `data` is this:

```ts
type FoundLoss = {
  sessions: string[]; // the IDs of those that are not archived, oldest first
  lost: {
    sessions: LostSession[]; // only those that would lose something
    repos: LostRepo[]; // the same for each place outside of the sessions' worktrees
  };
};
type LostSession = {
  id: string;
  title: string | null;
  work: LostWork[]; // in its worktrees
  transcript: boolean; // it is only on this machine, since no script `archive` has taken it or would do so
  problem: string; // why the session cannot be archived, or empty
};
type LostRepo = LostWork & { sessions: string[] }; // the sessions that began in the repo or have had a worktree of it
type LostWork = {
  path: string;
  changes: string[]; // these three are as in the answer of `archive`
  commits: string[];
  problem: string;
  rest?: string; // stands for the entries that the lists leave out, and changes with them
};
```

- **Which repos:** those of all sessions, also of archived ones, and all others in the home folder, except in folders named `node_modules`, `.cache` or `.cargo`.
  The runner's own clone of the person's repo does not count, and neither does a clone for a project that is not complete yet.
  A folder that the runner cannot read is in the list too, with the reason as its `problem`.
- **Where in a repo:** the changes in its main checkout and in its other worktrees, and the commits of all branches, tags and stashes that no remote has.
- **Remotes in the home folder** do not count, since they go with the machine.
- **If a remote does not answer,** the runner compares with what it last knew, and the repo has that as its `problem`.
- **Not found:** repos that no session has used and that are only behind a symbolic link, repos without a main checkout that no worktree or clone names, commits that are on no branch, and what the [server's protocol](../../server/docs/protocol.md#deleting-a-machine) names.

## Sessions and plugins

A plugin can start, read, message, stop and archive sessions.
It asks the runner in one of three ways, and each request has `"by":{"plugin":"<its ID>"}`:

- **The app part** asks through its app.
- **The server part** asks through the plugin host. The server says in its record `connect` that a connection is one of the plugin host.
  The runner then does only the operations `start_session`, `read_session`, `send_message`, `stop_run` and `archive`, and only with a plugin in `by`.
  Such a connection cannot `attach`, since a message that goes to a chat host on that way could pass for one of the person.
- **The machine part** asks its own runner, or the one of another machine if the person lets this machine [reach the others](#sessions-on-other-machines).

The two operations for plugins alone:

- **`start_session`** takes the `session`, whose ID the plugin's side makes up, the `folder`, the `text` of the first message, and if wanted a `title` and a `model` as `provider/id`.
  If the model is unknown or the agent does not get the message, the runner removes the session again.
  A repeat with the same ID does nothing twice.
- **`read_session`** takes the `session`, and the ID of an item in `before` for what comes before that one.
  If the session is open and its host does not run, the runner starts the host first.
  The `data` is a part of the conversation:

  ```ts
  type Conversation = {
    title: string | null;
    phase: string | null;
    question: string | null; // what the session asks the person now
    items: {
      id: string;
      kind: "user" | "assistant" | "tool" | "notice";
      created: string; // as an ISO time
      text: string; // for a tool, the title of the call
      status?: string; // of a tool
      error?: string;
      from?: string; // who sent a user's message, if not the person
      fromSession?: SessionRef;
      fromPlugin?: string;
    }[]; // the oldest first, without what the agent thinks and without the output of tools
    hasOlder: boolean;
  };
  ```

  The texts of an answer have at most 512 KiB together, unless the last item alone is longer.

For the other operations:

- **Messages:** a plugin gets no report about a message, so it reads the session to see the answer.
  A host from before this section cannot tell such a message from one of the person, so the runner refuses it there until the person has closed the session and opened it again.
- **Losing work:** only the person can say that archiving may lose work, so the runner refuses `lose` together with `by`.
- **The agents' tools:** they do not stop, close or archive a session that a plugin has started.

**The limits** hold for each plugin on each machine:

- The runner refuses a start while eight sessions that the plugin started are open.
- It refuses a start or a message after 100 of them within an hour.
  A repeat of a message that the host has does not count again.
  This stops a plugin that archives what it has started and goes on, and one that writes to an agent that never ends its run.
  The runner forgets the count when it starts again.
- A session takes no more messages of plugins and other sessions after [100 runs without the person](../../host/docs/protocol.md#messages-of-other-sessions-and-plugins).

The programs of a plugin read the lists of sessions and machines [from the server](../../server/docs/protocol.md#sessions-for-the-programs-of-plugins), which wakes no machine.

## Sessions on other machines

If the person allows it, this machine can [connect to their other machines](../../server/docs/protocol.md#connection-from-a-machine-to-another-one) through the server.
Only the runner does this, with its key, and only for a program on its own machine.
An app, or another machine, cannot get further from here.

- **`list_machines`:** the `data` is the [server's list](../../server/docs/protocol.md#connection-from-a-machine-to-another-one).
  It is `{}` if the runner has not joined a server.
- **`connect_machine`** takes the ID of the other `machine`.
  After its `res`, this connection is one to the runner of that machine, which begins with its `welcome` and its `sessions`.
  The own runner then only passes on what either side sends.
  If the `res` has an error, the connection stays one to the own runner.
- **With a `machine`:** the operations `send_message`, `stop_run`, `close` and `archive` take the ID of another machine, on which the `session` is.
  They go to the own runner, since that one keeps the messages that its sessions wait for.
  It passes them on to the other runner, with the sender's title as `from`, for the note that the other agent sees.
- **`unsure`:** a `res` with `"ok":false,"unsure":true` says that the other machine may have done what was asked.
  Send the same request again, with the same IDs.

The sender's runner writes each message into its `reports.json` before it passes it on.
Then it asks the other runner with `await_message` what became of it, and writes down each answer before it makes a report of it.
So each report comes once, whatever ends meanwhile: the server, either runner or the network.

The runner keeps one connection to another machine while a session here waits for a message there, and connects again if it ends.
Without such a message, a connection lasts only as long as the program or the request that needs it.

The other machine can be [asleep](../../server/docs/protocol.md#sleep).
A message, `connect_machine` and the other operations wake it, and the runner waits up to five minutes until it is there.
Waiting for reports does not wake it, since nothing runs there.
Only a runner that has just started wakes it to ask once, because the other machine could have finished while this one was off.

If the person takes the permission back or removes the other machine, the runner cannot learn any more about the messages there.
The sender then gets one last report for each, which says that nobody knows what became of the message.

### Machines for agents

With the same permission, an agent can have the server [create, start and stop machines](../../server/docs/protocol.md#requests-of-agents), and ask the person to delete one.
The operations `create_machine`, `get_machine`, `start_machine`, `stop_machine` and `delete_machine` work only for a program on the runner's own machine, and have a `by`.

- **Arguments:** `create_machine` takes an `attempt`, a `name` and a `size`, and the others take the ID of the `machine`.
  A repeat of `create_machine` with the same `attempt` does not create a second machine.
- **Answer:** the `data` is the server's answer, `{"machine":{…},"kept":false}`.
- **`unsure`** is true here too if the server may have done what was asked.
- **The agent's own machine:** the server refuses to stop it, since the agent works there.

### Plugins for agents

Every agent can see the person's plugins and [ask for changes to them](../../server/docs/protocol.md#requests-for-plugins), also without the permission above.
These two operations work only for a program on the runner's own machine.

- **`list_plugins`:** the `data` is `{"clone":"<command>","list":{…}}`.
  The `list` is the server's answer.
  The `clone` is a command for a shell that clones the person's repo.
  It sets this program as the clone's only [credential helper](../../server/docs/protocol.md#the-git-repo), so git needs no login of the person, and the command does not have the key.
  If the runner is installed, the command names the link `~/.local/bin/hyperspanner-runner`, so the clone goes on working after an update.
- **`link_plugin`** takes a `folder` and a `by`.
  The runner finds the full path without symbolic links, and looks for the folder's `plugin.json`.
  It answers as soon as the server has the request: `{"folder":"<the full path>","linked":false}`.
  The field `linked` is true if the folder is linked already.

### Projects for agents

An agent can see the person's projects, run their scripts, and ask for a machine for one, as the [docs of the server](../../server/docs/protocol.md#projects-for-agents) say.
These four operations work only for a program on the runner's own machine, and all but the first have a `by`.

- **`list_projects`:** the `data` is `{"clone":"<command>","list":{…}}`, as for [`list_plugins`](#plugins-for-agents).
- **`place_project`** takes a `project` and a `machine`. Without a `machine`, it is this one.
- **`update_project`** and **`read_project_output`** take a `project`, and the server knows its machine.
  Without one, they are about the folder `personal/` on the `machine`, or on this one.
- **Answer:** for these three, the `data` is the server's answer.

## The command `mcp`

An agent gets the operations above as tools, from the MCP server `hyperspanner-runner mcp --session <id> --state-dir <dir>`.
The session is the agent's own, and is the `by` of all that the server asks the runner for.
The server speaks MCP over its input and output, and ends when its input ends.
The runner gives each chat host the path of the runner's program, and the host's extension `host/extension/hyperspanner-mcp.ts` hands the server to pi, which shows the tools as `mcp__hyperspanner__<tool>`.
A server with the name `hyperspanner` in the person's `mcp.json` takes its place.

| Tool                  | Arguments                                                      | What it asks for                                                                             |
| --------------------- | -------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| `create_worktree`     | `repo`, `branch`, `base?`                                      | `create_worktree`                                                                            |
| `list_machines`       |                                                                | `list_machines`. It lists only the agent's own machine if the runner has not joined a server |
| `create_machine`      | `name`, `cpus?`, `memory_mib?`, `disk_gib?`                    | `create_machine`                                                                             |
| `get_machine`         | `machine`                                                      | `get_machine`                                                                                |
| `start_machine`       | `machine`                                                      | `start_machine`                                                                              |
| `stop_machine`        | `machine`                                                      | `stop_machine`                                                                               |
| `delete_machine`      | `machine`                                                      | `delete_machine`                                                                             |
| `list_plugins`        |                                                                | `list_plugins`                                                                               |
| `link_plugin`         | `folder`                                                       | `link_plugin`                                                                                |
| `list_projects`       |                                                                | `list_projects`                                                                              |
| `place_project`       | `project`, `machine?`                                          | `place_project`                                                                              |
| `update_project`      | `project?`, `machine?`                                         | `update_project`                                                                             |
| `read_project_output` | `project?`, `machine?`                                         | `read_project_output`                                                                        |
| `list_sessions`       | `machine?`                                                     | The record `sessions`, open sessions first                                                   |
| `read_session`        | `session`, `machine?`, `before?`                               | `attach`, and the host's `snapshot` and `history`                                            |
| `start_session`       | `folder`, `message`, `machine?`, `title?`, `model?`, `report?` | `start`, the host's `models`, `set_model` and `set_name`, and `send_message`                 |
| `send_message`        | `session`, `message`, `machine?`, `after_run?`, `report?`      | `send_message`, with the mode `followUp` for `after_run`                                     |
| `stop_run`            | `session`, `machine?`                                          | `stop_run`                                                                                   |
| `close_session`       | `session`, `machine?`                                          | `close`                                                                                      |
| `archive_session`     | `session`, `machine?`                                          | `archive`, without `lose`                                                                    |

- **Plugins:** `list_plugins` answers with a JSON object that has the command `clone`, the `plugins`, what is `waitingForThePerson`, and their `lastAnswers`.
  Changes go through Git: the agent pushes a branch, and nothing of it runs before the person's yes.
  The texts of both tools tell the agent not to ask again after a no, unless the person tells it to.
- **Projects:** `list_projects` answers in the same way, with the `projects`, and with how the folder `personal/` is on each machine as `personal`.
  The text of `place_project` also tells the agent not to ask again after a no.
  The tool `read_project_output` answers with a line of JSON that has the `state`, the `step` and the `error` of the setup, and then with at most the last 20 KB of the output.
  If a run that was asked for has not begun, the state is `waiting`, and the output is that of the run before it.
- **Another machine:** with a `machine`, the tools for sessions work on the sessions of that one, as [above](#sessions-on-other-machines).
  Without it, or with the ID of the agent's own machine, they work on this one.
  The IDs of sessions on two machines can be the same.
  The tool `create_worktree` does not take one, and makes worktrees only on the agent's own machine.
- **Machines:** the five tools for [machines](#machines-for-agents) answer with a JSON object, which says in the field `state` how the machine is.
  The field `ready` is there once the agent can start sessions on it, and `needs`, `error` and `deletion` if there is something to say.
- **The new worktree:** the answer of `create_worktree` is a JSON object, `{"path":"<the worktree>","note":"…"}`.
  If `setup` fails, the answer is the error, with the end of the script's output.
- **Time:** the answers of `create_worktree` and `archive_session` can take many minutes.
  Until then, the server sends MCP's progress notifications every five seconds, since pi gives up after three minutes without one.
- **Only what an agent started:** the tools `stop_run`, `close_session` and `archive_session` refuse a session whose `startedBy` is null or a plugin.
  This protects against mistakes, and not against an attack: the runner does the operations for everybody.
- **The agent's own session:** these three and `send_message` refuse it.
- **A long list:** if `list_sessions` would have more than 20 KB, it leaves out the oldest closed sessions, and says how many.
- **The new session's ID:** the answer of `start_session` is a JSON object, `{"session":"<id>","machine":"<id>","note":"…"}`, so that a card can read the IDs from it.
  The `machine` is missing if it is the agent's own.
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

### Tools of plugins

The MCP server also has the [tools of plugins](../../server/docs/protocol.md#tools-of-plugins), each as `<the plugin's ID>__<the tool's name>`.
The name of a tool has no `__`, so the plugin's ID is what comes before the last one.

- **The list** comes from the operation `list_tools` when the MCP server starts, and stays the same until it ends.
  If the runner or the server does not answer, the MCP server asks again every ten seconds, and tells pi about the tools once it has them.
- **A call** is the operation `call_tool` with the `plugin`, the `tool`, the `arguments` and the agent's own session as `by`.
  The runner passes it to the server, also for a machine part, and so the part answers as it does other calls.
  The `data` is `{"value":…}` or `{"error":"…"}`. The agent reads a text as it is, and any other value as JSON.
- **If the connection ends before the answer,** the error says that the call may be done or not.
  The MCP server does not repeat it, since the plugin can have done its work.
- **Only a program on the same machine** can use the two operations.

## The command `identity`

The command `hyperspanner-runner identity --audience <receiver>` prints a [signed token](../../server/docs/identity.md) that says which machine this is, and which projects are on it.
It asks the server itself, with the key in `server.json`, so the runner does not have to run.
It fails if the machine has not joined a server or was removed there, and if the server has no identity set up.
It is not a request of this protocol, since an app or another machine could then get the token too.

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
      "setUp": true, // `setup` has succeeded, or there is none
      "ownBranch": true // the runner has made the branch. Missing if the branch was there before
    }
  ],
  "variables": { "R_LIBS": "/home/me/projects/.sessions/<id>/library" },
  "guardOff": true // missing if the guard is on
}
```

The chat host reads this file for [what it does with the worktrees](../../host/docs/protocol.md#worktrees).
If the session is archived, or archiving or restoring it has begun and is not complete, the file also has `archive`:

```jsonc
{
  "step": "archived", // or "archive", "teardown", "remove", "files" or "setup" on the way there and back
  "time": "2026-12-24T12:00:00Z",
  "files": { "transcript.jsonl": "…", "attachments/a.png": "…" }, // what `restore` has to bring back, with the SHA-256 of each
  "worktrees": [
    // how to make each again
    {
      "checkout": "/home/me/projects/x",
      "path": "/home/me/projects/.sessions/<id>/worktrees/x",
      "remote": "git@github.com:me/x.git",
      "branch": "fix-y", // the one that it was on
      "commit": "…",
      "pushed": true, // a remote has the commit
      "tornDown": true // `teardown` has succeeded, or there is none
    }
  ],
  "taken": true // the script `archive` has succeeded. Missing if it has not run
}
```

The session's files are in `archive/<id>/` then, unless the script `archive` has moved them.
The host's own file `chats/<id>.json` stays, with the title and the path of pi's file.
The [parts of plugins for the agent](#parts-for-the-agent) are in `agents/<id>/`, a folder for each plugin.
The output of each script's last run is in `logs/<id>.<script>.out`, and the variables that `setup` writes are in `setup/<id>.env` while it runs.
Those of `start` are never in the state folder: while it runs, they are in a file in `$XDG_RUNTIME_DIR`.
The runner's clone of the person's repo is in `repo/`.
The output of each step that [sets up](projects.md) the machine or a project is in `setups/`, as in `setups/personal.setup.out` and `setups/projects/shop.clone.out`.
The file `setups/kept.json` has what the runner remembers about the scripts of each folder, such as `personal` or `projects/shop`:

```jsonc
{
  "folder": "…", // the hash in Git with which `setup` has worked last. Missing while one runs, and after `teardown`
  "shared": "…", // the same for the folders that projects can share
  "ran": "2030-01-15T12:00:00Z", // when a `setup` or an `update` has worked last
  "failed": { "attempt": "…", "at": "…", "setup": {} }, // if the last run has failed: what it depended on, when, and what the server hears about it
  "asked": "…", // the person's last request for an update that is done
  "waits": "…", // since when an automatic run waits for the agents
  "tornDown": true // `teardown` has worked, and `setup` has not run since
}
```

The chat host writes the [files of its own](../../host/docs/protocol.md#files-in-the-state-folder), which the runner reads twice a second while a program or its server is connected.
The file `reports.json` has the messages that each session waits for, and the report that is on its way to it.
For a message on another machine, it also has what that machine has said so far.
A message is in it from before the runner sends it until pi has taken the report about its end.
What a host prints goes to `logs/<id>.out`.
The file `ssh_host_key` is the key by which a program with [SSH](#ssh) knows the machine, and `ssh_host_key.pub` is its public part.
The settings and the key for a connection are in a folder in `$XDG_RUNTIME_DIR` until it ends.
The file `server.json` has the address of the server that the runner has joined, and the key for it.
Whoever has this key can take the machine's place on the server and get its identity, so only the user can read the file.

The file `update.json` says which version the runner could not [update itself](../../server/docs/protocol.md#updates-of-a-runner) to, and why.

For each terminal, its process writes `terminals/<id>.json`, with its folder, its session, and the IDs of its processes.
It listens on `terminals/<id>.sock`, and deletes both files as it ends.

The runner listens on `sockets/runner.sock`, which only the user can open.
