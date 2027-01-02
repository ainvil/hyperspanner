# Protocol of the chat host (version 2)

The contract between a chat's host, which runs `pi --mode rpc`, and its clients: the app, the command line (`node host/src/main.ts` with `inspect`, `send` or `op`) and the tests.
The chat host is `host/src/main.ts`, started with `serve --chat <id> --cwd <dir>`.
With `--runner <path>`, the program of the runner, Pi also gets the [tools that manage other sessions](../../runner/docs/protocol.md#the-command-mcp).
It then also gets the skill in [`host/skills/hyperspanner/`](../skills/hyperspanner/SKILL.md), which tells the agent how to extend Hyperspanner.

## Transport

The host listens on a Unix socket, `<state folder>/sockets/<chat>.<pid>.sock`.
The [registry](#registry) names it.
Only the user can open the folder `sockets` (mode 0700), because whoever connects can run commands as them.
The default state folder is `~/.local/state/hyperspanner`, and `--state-dir` names another one.

- Both sides send JSON records in UTF-8, one per line.
  Split on `\n` only, never on U+2028 or U+2029.
- A client first sends `hello`.
  The host closes a connection that sends anything else first, or that sends no `hello` within 5 s.
- Several clients can be connected at once.
  They all get the same records, except for `state.editorText` and `state.editorImages` (see [Text for the composer](#text-for-the-composer)).
- The host cuts off a client that does not read once more than 64 MiB wait for it.

### Records from the client

```jsonc
{"t":"hello","v":2,"deltas":true,"view":"…"}   // deltas and view are optional: see Deltas and Text for the composer
{"t":"req","id":"r1","op":"<op>", …}           // see Ops
```

### Records from the host

```jsonc
{"t":"welcome","v":2,"chat":"c-…","host":{"pid":1,"version":"0.0.0","startedAt":1793700000000}}
{"t":"refused","v":2,"reason":"…"}             // instead of welcome: see Versions
{"t":"snapshot","seq":1,"state":ChatState,"items":[Item, …],"hasOlder":false}
{"t":"patch","seq":2,"state":{…},"upsert":[Item, …],"remove":["id", …]}
{"t":"res","id":"r1","ok":true,"data":{…}}     // or {"ok":false,"error":"text"}
{"t":"toast","level":"info"|"warning"|"error","text":"…"}
{"t":"bye","reason":"…"}
```

- The host sends a `snapshot` right after `welcome`, and again if it replaces the whole timeline.
  A snapshot holds the newest items, at most 200, oldest first.
  If `hasOlder` is true, the client gets the others with the op `history`.
- The number `seq` grows by 1 with each snapshot and patch of a connection.
- A client applies a `patch` in this order:
  1. It merges `state` into its copy, one level deep.
  2. It replaces each item of `upsert` that it has, by `id`, and appends the others.
     An item with `"d": 1` is a delta (see [Deltas](#deltas)).
  3. It drops the items that `remove` names.
- The host sends the effects of an op before its `res`.
- The host sends changes at most every 50 ms.
  Changes to `phase`, `dialog`, `dialogsPending`, `queue`, `error` and `conflict` go out at once.

## Versions

The `v` of `hello` and `welcome` is the version of this protocol, `PROTOCOL_VERSION` in `host/src/version.ts`.
Raise it with a change that breaks existing clients.
The host answers a client that speaks another version with `refused` and closes the connection.
The `reason` is a text for the person.

## Deltas

If the `hello` says `deltas: true`, the host sends a streaming `assistant` or `thinking` item that the client already has as a delta.
A delta has `id`, `kind`, `"d": 1`, and the fields that changed.
If `text` only grew, the delta has `textAppend`, which is the added text, instead of `text`.
The field `unset` lists the fields that the item no longer has.

The client keeps the other fields, takes over the changed ones, appends `textAppend` to `text`, and deletes the fields in `unset`.
A client that gets a delta for an item that it does not have has missed something, and connects again.
After a snapshot, the first patch of a streaming item can carry it whole.

## ChatState

```ts
type ChatState = {
  phase: "starting" | "idle" | "working" | "compacting" | "exited" | "error" | "conflict";
  error: string | null; // the last fatal or startup error
  cwd: string;
  sessionFile: string | null;
  sessionName: string | null;
  agentVersion: string | null;
  model: {
    provider: string;
    id: string;
    name: string;
    reasoning: boolean;
    contextWindow: number | null;
    input: string[];
  } | null;
  thinking: string | null;
  thinkingLevels: string[]; // the model's levels, lowest first; empty if it has none or Pi has not answered yet
  usage: {
    contextTokens: number | null;
    contextWindow: number | null;
    percent: number | null;
    cost: number | null;
  } | null;
  queue: Queue; // see The queue
  dialog: Dialog | null; // the oldest open dialog of an extension, or a question after a restart
  dialogsPending: number; // all open dialogs, with `dialog`
  statuses: { key: string; spans: Span[] }[]; // an extension's setStatus
  widgets: { key: string; placement: "aboveEditor" | "belowEditor"; lines: Span[][] }[];
  title: string | null; // an extension's setTitle
  editorText: string | null; // see Text for the composer
  editorImages: string[]; // the paths of the attachments that belong to it
  commands: Command[]; // the slash menu: the built-in commands, then Pi's
  conflict: { chat: string | null; terminal: string | null; pid: number } | null; // see One chat per session
  git: { name: string; detached: boolean } | null; // the branch of the folder, or the short commit; null outside a repo
  historyPending: boolean; // Pi is starting on a session whose history is not in the timeline yet
  refusesSessions: boolean; // the limit of runs is reached: see Messages of other sessions and plugins
};

type Span = { text: string; fg?: string; bg?: string; bold?: true; dim?: true; italic?: true; underline?: true };
// fg and bg: "ansi0" to "ansi15", the theme's terminal colours, or "#rrggbb"

type Dialog = {
  id: string;
  method: "select" | "confirm" | "input" | "editor";
  title: string;
  message?: string;
  placeholder?: string;
  prefill?: string;
  options?: { id: string; text: string }[]; // of a select, in order; two can have the same text
  timeoutAt?: number; // when Pi answers the dialog itself, in ms since 1970
};

type Command = {
  name: string; // without the slash
  description: string;
  source: "builtin" | "extension" | "prompt" | "skill";
  handler: "host" | "client"; // who runs it
  args?: string; // a hint, such as "[instructions]"
};
```

While `historyPending` is true, a client that already shows the conversation keeps what it shows, such as after a restart of the host.
The snapshot that carries the history also ends `historyPending`.

## Item

Each item has an `id`, a `kind` and a time `ts` in ms since 1970.
The items come in the order of the timeline.
The host builds the same items from the history of a session as it does live.

```ts
type Item =
  | {
      id;
      kind: "user";
      ts;
      text: string;
      images: number;
      imagePaths?: string[];
      imageSizes?: ({ w: number; h: number } | null)[];
      source: "composer" | "external" | "queued" | "extension";
      from?: string; // who sent it, if not the person
      fromSession?: { machine: string; session: string }; // the session that sent it: see Messages of other sessions and plugins
      fromPlugin?: string; // the ID of the plugin that sent it
      message?: string; // the ID that its `send` request gave; not in the history of a session
      skills?: { name: string; command: string; path?: string; body?: string }[];
    }
  | {
      id;
      kind: "assistant";
      ts;
      text: string;
      streaming: boolean; // text is Markdown
      stopReason?: "stop" | "length" | "toolUse" | "error" | "aborted";
      error?: string;
      autonomous?: true; // from a run that the person did not start
      model?: string;
      durationMs?: number;
      usage?: { input: number; output: number; cacheRead: number; cacheWrite: number; cost: number | null };
    }
  | { id; kind: "thinking"; ts; text: string; streaming: boolean; durationMs?: number }
  | {
      id;
      kind: "tool";
      ts;
      toolCallId: string;
      name: string;
      title: string; // one line, such as "$ ls -la" or "Read src/x.ts:10-40"
      status: "pending" | "running" | "done" | "error";
      args: string; // JSON
      output: string; // the end of the output
      outputTruncated: boolean; // the op `tool_output` gives more
      startedAt?: number; // when the call began to run; ts is when the agent began to write it
      durationMs?: number;
      images?: string[];
      imageSizes?: ({ w: number; h: number } | null)[];
      detail: ToolDetail;
    }
  | {
      id;
      kind: "notice";
      ts;
      level: "info" | "warning" | "error";
      source: "notify" | "retry" | "compaction" | "extension_error" | "host";
      text: string;
      spans?: Span[];
      summary?: string;
    } // Markdown: what the agent wrote in place of messages that it no longer sees
  | { id; kind: "custom"; ts; customType: string; text: string }; // an extension's own message

type ToolDetail =
  | { type: "bash"; command: string; exitCode?: number | null }
  | { type: "read"; path: string; offset?: number; limit?: number }
  | { type: "edit"; path: string; diff: string | null } // a unified diff
  | { type: "write"; path: string; bytes?: number; content?: string } // bytes: the whole file's size; content: its start
  | { type: "search"; tool: string; query?: string; path?: string } // grep, find, ls
  | {
      type: "generic"; // MCP tools and all others
      server?: string;
      tool: string;
      session?: { machine: string; session: string }; // see Calls about sessions
    }
  | { type: "question"; question: string; answer: string | null }; // a finished ask_user; null: the person skipped it
```

- **Calls about sessions:** a call of the MCP server `hyperspanner` has the session that it names in `detail.session`, as a pair like [`fromSession`](#messages-of-other-sessions-and-plugins).
  The host takes it from `session` and `machine` in the call's arguments.
  For `start_session`, it takes the new session from the result, whose text is a JSON object with the same fields.
- **Drawing:** the host does not draw code, diffs or diagrams.
  The app does that from `text`, `output` and `diff`.
- **Colours:** the `output` of a `bash` tool keeps its colour codes (SGR escape sequences) and no other escape sequences.
  If the host cuts the output, the part that it sends starts with the codes that hold there.
  The output of every other tool is plain text.
- **Images:** the host saves the images of tool results and user messages as files, at most 8 per item, and sends their absolute paths.
  An entry of `imageSizes` is the size in pixels of the image at the same place, or null if the host cannot read it.
- **Senders:** `from` is the name that the `send` request gives, or that an envelope `<hc from="…">` around the message gives.
  It is "an extension" for a message that a Pi extension sends.
- **Skills:** a message can start with several skill commands, as in `/skill:a /skill:b text`.
  The item then lists them in `skills`, and `text` is what follows them.
  If the host cannot read the file of a skill, it refuses the message.

## Attachments

The images of the composer are files in `<state folder>/attachments/<chat>/`.
The op `attach_image` copies an image file there, and `upload_image` makes one from the pieces that a client on another machine sends.
The client then sends the path of the attachment with `send`.
The files stay when the host ends, because the composer can still hold them.

### Images in pieces

A record can hold at most 8 MiB, and a large record holds up the ones behind it.
So the bytes of an image travel in pieces of at most 256 KiB, in base64, in both directions.
A client asks for the next piece, or sends it, only once it has the answer to the last one.

- **Upload:** the client names the image, such as `<UUID>.png`, and says how many `bytes` it has.
  The answer says how many the host has `received`, which is the `offset` of the next piece.
  The host does not use a piece that begins elsewhere.
  So a client whose connection ended sends any piece again, and goes on from the answer.
  With the last piece, the host checks the image, and the answer has the `path` of the attachment.
  If the host has the whole image already, each request gets that answer.
- **Read:** the client names an image of the timeline by its item and its position there, or an attachment by the name of its file.
  The answer has the image's `type`, such as `image/png`, and how many `bytes` it has in all.
  No request takes the path of a file to read.

## Ops

A request fails with an `error` text for the person.

| Op                | Arguments                                                                                                                                                                                                                                                                                   | Data                                                                    | Notes                                                                                                                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `send`            | `text`, `images?` (absolute paths), `mode?` (`auto`, `steer`, `followUp`), `from?`, `fromSession?`, `fromPlugin?` (see [Messages of other sessions and plugins](#messages-of-other-sessions-and-plugins)), `source?` (`external`), `message?` (see [Repeated messages](#repeated-messages)) | `{disposition}`: `started`, `queued`, `handled`, `pending` or `unknown` | With `auto`, the message steers Pi if it works, and else starts a run. The host holds a `followUp` until the run has ended. If Pi does not answer within 1.5 s, the disposition is `pending`, and a later failure comes as a notice |
| `abort`           |                                                                                                                                                                                                                                                                                             | `{}`                                                                    | Stops the run. The queued messages go back to the composers, see [Text for the composer](#text-for-the-composer)                                                                                                                    |
| `queue_remove`    | `message`                                                                                                                                                                                                                                                                                   | `{}`                                                                    | See [The queue](#the-queue)                                                                                                                                                                                                         |
| `queue_edit`      | `message`                                                                                                                                                                                                                                                                                   | `{}`                                                                    | Takes the message out of the queue and gives it to this client, see [Text for the composer](#text-for-the-composer)                                                                                                                 |
| `queue_move`      | `message`, `to` (`steer`, `followUp`)                                                                                                                                                                                                                                                       | `{}`                                                                    |                                                                                                                                                                                                                                     |
| `dialog_answer`   | `dialog`, and `option`, `confirmed`, `value` or `cancelled: true`                                                                                                                                                                                                                           | `{}`                                                                    | A select takes the `id` of an `option`, a confirm takes `confirmed`, an input or an editor takes `value`                                                                                                                            |
| `ack_editor_text` |                                                                                                                                                                                                                                                                                             | `{}`                                                                    | See [Text for the composer](#text-for-the-composer)                                                                                                                                                                                 |
| `models`          |                                                                                                                                                                                                                                                                                             | `{models: {provider, id, name, reasoning, enabled}[]}`                  | `enabled` marks a favourite                                                                                                                                                                                                         |
| `set_favorite`    | `provider`, `modelId`, `favorite`                                                                                                                                                                                                                                                           | as `models`                                                             | Edits `enabledModels` in Pi's settings                                                                                                                                                                                              |
| `set_model`       | `provider`, `modelId`                                                                                                                                                                                                                                                                       | `{}`                                                                    |                                                                                                                                                                                                                                     |
| `set_thinking`    | `level`                                                                                                                                                                                                                                                                                     | `{}`                                                                    |                                                                                                                                                                                                                                     |
| `compact`         | `instructions?`                                                                                                                                                                                                                                                                             | `{}`                                                                    |                                                                                                                                                                                                                                     |
| `set_name`        | `name`                                                                                                                                                                                                                                                                                      | `{}`                                                                    |                                                                                                                                                                                                                                     |
| `sessions`        | `scope?` (`cwd`, `all`), `query?`, `refresh?`                                                                                                                                                                                                                                               | `{sessions, loading}`                                                   | The saved sessions, newest first. While the host still reads files, `loading` is `{done, total}`, and the client asks again                                                                                                         |
| `files`           | `query`, `limit?`                                                                                                                                                                                                                                                                           | `{files}`                                                               | Files of the folder, best match first, with paths relative to it                                                                                                                                                                    |
| `find_file`       | `path`                                                                                                                                                                                                                                                                                      | `{files, partial}`                                                      | The files that a path in an answer can mean, with absolute paths. The flag `partial` says that the folder has more files than the host lists                                                                                        |
| `attach_image`    | `path`                                                                                                                                                                                                                                                                                      | `{path, size}`                                                          | See [Attachments](#attachments)                                                                                                                                                                                                     |
| `upload_image`    | `image`, `bytes`, `offset`, `data`                                                                                                                                                                                                                                                          | `{received}`, and at the end also `{path, size}`                        | See [Images in pieces](#images-in-pieces)                                                                                                                                                                                           |
| `read_image`      | `item` and `index`, or `attachment`; `offset?`                                                                                                                                                                                                                                              | `{data, bytes, type}`                                                   | See [Images in pieces](#images-in-pieces)                                                                                                                                                                                           |
| `detach_image`    | `path`                                                                                                                                                                                                                                                                                      | `{}`                                                                    | Removes an attachment, unless a queued message has it                                                                                                                                                                               |
| `history`         | `before` (an item's id), `limit?` (100, at most 500)                                                                                                                                                                                                                                        | `{items, hasOlder}`                                                     | The items just before that one, oldest first. There are fewer than `limit` if they would not fit in a record                                                                                                                        |
| `tool_output`     | `item`                                                                                                                                                                                                                                                                                      | `{text}`                                                                | The end of a tool's output, up to 1 MiB, with colours as in `output`                                                                                                                                                                |
| `needs`           |                                                                                                                                                                                                                                                                                             | `{works, subagents, processes}`                                         | See [What the host still does](#what-the-host-still-does)                                                                                                                                                                           |
| `resume`          |                                                                                                                                                                                                                                                                                             | `{}`                                                                    | Starts Pi again on the same session. In a conflict, it checks again whether the session is free                                                                                                                                     |
| `shutdown`        |                                                                                                                                                                                                                                                                                             | `{}`                                                                    | Ends Pi and the host                                                                                                                                                                                                                |

If Pi is starting again, `send` and the ops that need Pi wait for it.

### Repeated messages

A client whose connection ends cannot know whether its last `send` arrived.
So it gives each message an ID of its own, such as a UUID, in the field `message`, and sends the same request again once it is connected.

- The host writes down each ID before Pi gets the message, and then the answer.
- A repeat gets the first answer, also a failed one, and Pi does not get the message again.
  If the first `send` still runs, the repeat waits for its answer.
- The host answers once Pi has, however long that takes, so the `disposition` is never `pending`.
  A message that Pi did not take stays with the client: it does not come back as [text for the composer](#text-for-the-composer).
- If Pi or an earlier host of the chat ended before it had an answer, the `disposition` is `unknown`: Pi may have the message or not.
  To send it again after all, the client gives it a new ID.

### What became of a message

The file `<state folder>/messages/<chat>.jsonl` says what became of each message that has an ID.
Only the host writes it, and it only appends lines.
Each line is a JSON object with the message's `id` and one more field:

```jsonc
{"id":"m1","open":true}                       // before Pi gets the message
{"id":"m1","kept":true}                       // the chat's next host sends the message, if this one ends before Pi has taken it
{"id":"m1","data":{"disposition":"started"}}  // the answer to `send`, or "error" with its text
{"id":"m1","taken":true}                      // Pi has taken the message into a run
{"id":"m1","question":"Delete the folder?"}   // the run asks the person something: the dialog's title
{"id":"m1","end":"done"}                      // or "failed", "stopped" or "lost"
```

- **The order of the lines** is that of the events, so the answer can come after `taken` and even after `end`.
  Lines can be empty or cut off: a reader skips those.
- **Each message with an `open` line gets one `end`.**
  A message is `lost` if Pi never took it, such as when the run was stopped first or Pi refused the message.
  Otherwise, `end` says how the run ended: `failed` is an error of the model or the end of Pi, and `stopped` is a stop, a `resume` or the end of the chat.
  A command, such as `/name`, starts no run, and is `done` without having been `taken`.
- **A message that steers Pi** belongs to the run that takes it.
  It gets the questions that are still open then and those that come later, but not those that the person had answered before.
- **If the run has left a question open,** its messages stay open while Pi or the host ends, as [Questions after a restart](#questions-after-a-restart) says.
- **If a host was killed,** the chat's next host ends the other messages that are still open when it starts: as `failed` if Pi had taken them, and else as `lost`.
  It first looks for the messages that it cannot be sure of in Pi's session, as [The queue after a restart](#the-queue-after-a-restart) says.
  The runner comes to the same end for such a message without waiting for that host, and does not write it here.
- **A message with a `kept` line** has no end yet if the host ends before Pi has taken it.
  Only messages of other sessions and plugins get this line.
- **Hosts from before this section** wrote only the ID and the answer.
  Their messages have no `open` line, and get no `end`.

### Questions after a restart

If Pi or the host ends while an extension's dialog is open, the program that asked has ended too.
The host keeps the dialog if it opened during a run, whichever extension opened it.
It writes the dialog to the field `questions` of the [registry](#registry) as soon as it opens, so this also holds after a crash, a shutdown of the machine, or a close of the chat.

- **The next host** shows the same dialog in `state.dialog`, with the same `id` and `options`, and it takes `dialog_answer` as before.
  It has no `timeoutAt`, since no program is left that would go on without an answer.
- **The answer** goes to Pi as a message of the person, which has the question too, and it starts a run.
  If several dialogs were open, the message goes out once each has its answer.
  A cancelled one counts as skipped, and the message says so.
- **The choice `Other…`** of a select, with exactly this text, opens an input with the same title, since the extension can no longer do that.
- **If Pi does not take the answer,** the question comes back.
- **If the person writes a message instead,** the questions are gone once Pi has taken it.
  A command that Pi or the host carries out without a run leaves them open.
- **Messages of other sessions and plugins** wait in the lane for follow-ups until then.
  They also wait if the host ends first, as [The queue after a restart](#the-queue-after-a-restart) says.
- **What becomes of the messages** of the run that asked: they end with the run that the answer starts, or the person's message.
  A run that an extension starts meanwhile does not end them.
- **The op `abort`** removes the questions, and the messages end as `stopped`.
  A `resume` while the run still goes on does the same, and one after the run has ended leaves the questions open.
- **A dialog that opened outside a run** is not kept.
  Pi asks it again as it starts, or a command asked it, of which the agent knows nothing.

### Messages of other sessions and plugins

If an agent in another session sends a message, the `send` request has the sender's name in `from`, and its session in `fromSession`:

```jsonc
{
  "t": "req",
  "id": "r1",
  "op": "send",
  "text": "…",
  "message": "…",
  "from": "Fix the parser",
  "fromSession": { "machine": "", "session": "s-…" }
}
```

The `machine` is the ID of the sender's machine.
It is empty if that is the machine that the host runs on.
The host refuses a `fromSession` without a name or a session.

If a plugin sends the message, `from` and `fromPlugin` both have its ID, and there is no `fromSession`.
What follows holds for both kinds of senders.

- **What Pi gets:** the text in an envelope, which the history of the session keeps too.
  The host takes the message out of it again for the timeline, the queue and the list of sessions.

  ```
  <hc from="Fix the parser" machine="…" session="s-…" note="Sent by another agent session, not by the user.">
  The text, in which only a closing tag of the envelope is escaped.
  </hc>
  ```

  For a plugin, it is `<hc from="triage" plugin="triage" note="Sent by a plugin of the user, not by the user.">`.
  An envelope without `session` and `plugin` is one of the command `hc send`, in which nothing is escaped.
- **Commands:** skill commands at the start of the text stay in front of the envelope, so Pi runs them.
  The host refuses its [built-in commands](#built-in-slash-commands).
  Every other command is only text to Pi.
- **The text box:** such a message never goes back to a composer.
  If Pi does not take it, it is `lost`, and `queue_edit` refuses it.
- **Limit:** after 100 runs in a row without a message of the person, the host refuses these messages until the person writes.
  The registry has the count as `runsWithoutPerson`, and `state.refusesSessions` is true meanwhile.
  The host does not write down the ID of a message that it refuses for this, so the sender can send it again later with the same ID.
  Messages that wait in the queue already still run.

### What the host still does

The op `needs` says what an end of the host would cut off now.
The runner asks it before its machine goes to sleep.
The [registry](#registry) has the same three fields, which a host writes after each change.
A host without them is older than this section.

- The `works` says whether Pi works, starts or compacts, whether the host holds a message, and whether it has not answered another request yet.
  It is false while a run only waits for answers to its [questions](#questions-after-a-restart), since the next host asks them again.
  It is true if such a question has a timeout, if another tool runs beside it, or if a message waits behind it.
  It is also true for a question of a command, which the next host does not ask again.
- The `subagents` is the number of subagents that run or wait for a free slot, with those that another subagent has started, and of the workflows that run.
- The `processes` is the number of background processes that run.

The extension `pi-chat-subagents-processes.ts` counts the subagents and processes, and tells the host in the status `pi-chat-running`, which no client gets.

### Worktrees

With `--runner`, the agent can get a [Git worktree](../../runner/docs/protocol.md#worktrees) from the tool `create_worktree`.
Pi then goes on without a restart, and the extension `host/extension/hyperspanner-worktrees.ts` does the following.
It reads the runner's file `<state folder>/sessions/<chat>.json` when Pi starts, and again before and after each tool call.

- **Variables:** it sets the `variables` in Pi's own environment, except for those that the [script `start`](#the-script-start) has set.
  So they reach the commands of Pi, of its subagents and of its background processes.
- **Folder:** Pi's shell commands start in the newest worktree that is there, and in the chat's folder if there is none.
  Pi's other tools, its subagents and its background processes stay in the chat's folder.
  If another extension has a tool `bash` of its own, that one stays as it is.
- **Guard:** it refuses `edit` and `write` for a file in the main checkout of a repo, if Git tracks the file or would track it.
  The answer names the tool `create_worktree`, or the session's worktree of that repo.
  The guard does not refuse a file that Git ignores, one in a repo without a commit, and one in the session's folder `.sessions/<session>/`.
- **Check after each run:** Pi's shell commands and its subagents get past the guard.
  So the extension compares each main checkout with how it was before the run, and a `notice` with the source `notify` names the files that changed.
  Another program can have changed them too, or the person, if they did so between two runs while a background subagent worked.
  If Git does not answer, the notice says that the check failed.
  The extension looks at the main checkout of the chat's folder, at those of the session's worktrees, and at those in which the guard has refused an edit.
- **Without the guard:** the person can turn it off [in a file](../../runner/docs/scripts.md#work-without-worktrees), or for one session with the runner's operation `set_guard`.
  There is no check then either.
  The setting at the end of a run decides whether the run is checked.

### The script start

With `--runner`, the host asks the runner of its state folder to [run the script `start`](../../runner/docs/protocol.md#the-script-start) each time before it starts Pi.
It gives the variables that the script sets to Pi in its environment, and writes them nowhere.
The variable `HYPERSPANNER_START_VARIABLES` has their names, separated by commas.

- The `phase` is `starting` meanwhile, and `send` and the ops that need Pi wait.
- If the script fails, Pi starts without the variables, and a `notice` has the error with the end of the script's output.
- If the runner does not run, such as during its update, the host tries again for ten seconds.
  Then Pi starts without the variables, and a `notice` says so.
- The host ends a running script on a `/reload`, and when the host itself ends.

### Parts of plugins

With `--runner`, the host also asks the runner for the [parts of plugins for the agent](../../runner/docs/protocol.md#parts-for-the-agent) each time before it starts Pi, beside the script `start`.
It gives each folder to Pi with `-e`, after its own extensions.

- If the runner could not get the current parts, Pi starts with those that the session had before, and a `notice` says why.
- Pi does not start if an extension fails to load, or has a tool or a flag of another extension.
  The host then starts it again without the plugin that Pi names, and a `notice` has Pi's reason.
  If Pi names no extension, the host leaves out all plugins. If Pi names one that no plugin brings, the start fails.
  The notice comes only once Pi has started without the plugin.

### Memory

With `--runner`, the chat host and all that it starts share a [memory limit](../../README.md#add-a-machine) with the other sessions.
If there is no memory left, Linux first ends what Pi has started, and not Pi or the chat host: the extension `host/extension/hyperspanner-memory.ts` gives each of these programs the `oom_score_adj` 1000.
This holds for the commands of Pi and its subagents, for background processes and for MCP servers.
If Linux ends a program of the session because there is no memory left, this extension adds a text about it to the next result of a tool.
So the agent knows it even if the command's exit code is 0, and if the program ran in the background.

### Text for the composer

Several clients can show one chat, and each has a composer of its own.
So the host gives each text for a composer to one client only, in its `state.editorText`.
The images of the message that the text comes from are in `state.editorImages`, as paths of attachments.

- A client names itself with `view` in its `hello`, and uses the same `view` when it connects again.
- A message that Pi did not take goes back to the client that sent it, also when a client stops the run.
  If that client is not connected, the text goes to the client that the person used last.
- An extension's `set_editor_text` goes to the client that the person used last.
  It replaces an earlier text of an extension, but not what the person wrote.
- A message that a client takes out of the queue with `queue_edit` goes to that client.
- The client adds the text and the images to what its composer holds, and then sends `ack_editor_text`.
  Until then, the host keeps them and adds later ones at the end.
  If the host ends first, the chat's next host still has the texts of the person with their images, but not those of extensions.

### The queue

```ts
type Queue = {
  steering: string[];
  followUp: string[]; // the texts, oldest first
  steeringIds?: (string | null)[];
  followUpIds?: (string | null)[]; // for the queue ops; null: the host cannot take it back
  steeringRemovable?: boolean[];
  followUpRemovable?: boolean[]; // whether the host can take it back now
  steeringFrom?: (string | null)[];
  followUpFrom?: (string | null)[]; // who sent it; null: the person
  steeringPlugins?: (string | null)[];
  followUpPlugins?: (string | null)[]; // the ID of the plugin that sent it, if one did
  steeringImages?: number[];
  followUpImages?: number[]; // how many images it has
};
```

The other lists are in the order of the texts.
Pi has the steering messages, and the host has the follow-ups.
Once a run has ended, the host sends the oldest follow-up.
If the run was stopped or failed, the follow-ups go back to the composers instead.

### The queue after a restart

The file `<state folder>/queue/<chat>.json` has each message that Pi has not taken yet, with its images and its sender.
It also has the texts that no client has confirmed with `ack_editor_text`.
The host writes a message there before it answers `send`, and before Pi gets it.
So the chat's next host still has them, whether the last one was stopped or killed:

- **The person's messages** go back as [text for the composer](#text-for-the-composer), in their order, also one that was meant to steer the run.
  A client that got no answer for a message with an [ID](#repeated-messages) still has it, so that one does not go back.
- **Messages of other sessions and plugins** wait in the lane for follow-ups again, with their sender, and the host sends them once Pi has started.
  If the session was closed meanwhile, they end as `lost`. The runner says so with the option `--reopened`.
- **No message goes to Pi twice.**
  If the last host had begun to give a message to Pi, the next one looks for it in Pi's session file, to which Pi adds each message that it takes.
  If the file has other messages instead, such as one whose text an extension changed, the host cannot be sure.
  The person then gets their text back and decides, and a message of another session or a plugin counts as taken.

## Built-in slash commands

| Command          | Run by | What it does                                          |
| ---------------- | ------ | ----------------------------------------------------- |
| `/model`         | client | Picks a model, with `models` and `set_model`          |
| `/thinking`      | client | Picks a thinking level, with `set_thinking`           |
| `/compact`       | host   | Compacts the conversation                             |
| `/new`, `/clear` | client | Starts a new session                                  |
| `/name`          | host   | Names the session                                     |
| `/resume`        | client | Opens another session, from `sessions`                |
| `/reload`        | host   | Starts Pi again on the same session, as `resume` does |
| `/copy`          | client | Copies the last answer                                |

A host keeps the session that it started with.
For another session, the client has another host started.
The host sends every other text with a leading slash to Pi, which knows the commands of extensions, prompts and skills.
To sign in to a provider, the person runs `pi` in a terminal, and then `/reload` in the chat.

## The command `sessions`

The runner lists and searches all of Pi's saved sessions through `node host/src/main.ts sessions`, which has no chat.
It reads requests from its input and writes the answers to its output, one JSON record per line.
It ends when its input ends.

```jsonc
{"id":1,"query":"parser tests","refresh":true}
{"id":1,"ok":true,"data":{"sessions":[SavedSession, …],"total":2600,"loading":null}}   // or {"ok":false,"error":"text"}
```

- Both `query` and `refresh` are optional, and work as in the op `sessions` with the scope `all`.
  A new request ends a search that still runs, and that one fails.
- The list `sessions` has at most 200 rows, and `total` says how many sessions were found.
- The field `loading` is as in the op `sessions`.

```ts
type SavedSession = {
  path: string; // Pi's file
  name: string | null;
  firstMessage: string; // its first 200 characters
  modified: number; // ms
  cwd: string | null; // the folder that the session ran in
  match?: { text: string; hit?: true }[]; // the piece of a message that the search found; `hit` marks its words
};
```

## Files in the state folder

### Registry

Clients find a host through `<state folder>/chats/<chat>.json`, which only the host writes, with mode 0600:

```jsonc
{
  "v": 1,
  "chat": "c-…",
  "pid": 4242,
  "socket": "/abs/sockets/c-….4242.sock",
  "cwd": "/abs/dir",
  "sessionFile": "/abs/x.jsonl", // or null
  "agentVersion": "1.5.0", // Pi's, or null
  "title": "…", // for a list of chats; null until the host knows it
  "phase": "idle", // as in ChatState
  "asks": false, // whether a dialog of an extension is open
  "works": false, // this and the next two: see "What the host still does"
  "subagents": 0,
  "processes": 0,
  "lastMessageAt": 1766400000000, // the person's last `send` to this host, or 0
  "runsWithoutPerson": 3, // the runs in a row without a message of the person
  "runs": { "finished": 7, "failed": 1, "questions": 2, "active": false }, // see below
  "takesPlugins": true, // it can tell a message of a plugin from one of the person
  "questions": [] // the open questions of a run: each a Dialog, and its `answer` while the others have none
}
```

- The host writes the file anew and renames it, so a reader never sees half of it.
- Once the host has ended, `pid` and `socket` are null.
  After a crash they are not, so only a `welcome` proves that the host runs.
- A host without `runsWithoutPerson` is older than [Messages of other sessions and plugins](#messages-of-other-sessions-and-plugins).
  It ignores `fromSession`, and gives Pi the bare text.
- A host without `takesPlugins` does the same with `fromPlugin`.
- The `runs` count all runs of the chat, also those of its earlier hosts, and whoever started them.
  - The fields `finished` and `failed` count how they ended. A run that was stopped is in neither.
  - The field `questions` counts the questions that runs have asked the person. One that the next host [asks again](#questions-after-a-restart) does not count again.
  - The field `active` is true during a run, and as long as a run has left a question open.
  - If a host was killed while `active` was true, and there are no `questions`, that run has failed.
    The runner counts it at once, and the chat's next host writes it here.
  - A host from before these counts does not write them.
- If the last host ended while `phase` was `working` or `compacting`, the next one says in a notice that the run was interrupted, unless there are `questions`.

### Other files of a chat

Whoever takes a chat away for good deletes these with the registry and the claim, once its host has ended:

- `attachments/<chat>/`, the [images of the composer](#attachments)
- `images/<chat>/`, the images of the timeline
- `queue/<chat>.json`, [what the next host still has to send or give back](#the-queue-after-a-restart)
- `messages/<chat>.jsonl`, the IDs of messages and [what became of them](#what-became-of-a-message)
- `logs/<chat>.log`, the host's log
- `sockets/<chat>.<pid>.sock`, which only a host that was killed leaves behind

### One host per chat

Before it does anything else, a host claims its chat in `<state folder>/chats/<chat>.lock/` (`host/src/claim.ts`).
If another live host has the chat, the new one exits with code 3.

### One chat per session

Two Pi processes that write one session file corrupt it.
So the host takes a lock beside the file, `<session>.herdr-chat.lock` (`host/src/registry.ts`), before its Pi opens the session.
The name and the format are those of [pi-chat](https://github.com/ainvil/pi-chat), so that its chats, and a Pi in a terminal that has its lock extension, respect the lock too.

- If another live process has the lock, the host does not start Pi, and `phase` is `conflict`.
  The field `conflict` names the process, and the chat and terminal if the lock does.
  The client shows it to the person.
  The person ends the other program, and the client then sends `resume`.
- If the host cannot write the lock, `phase` is `error`.
- An extension's command can put Pi on another session.
  The host then moves the lock, sends a new snapshot, and writes the new `sessionFile` to the registry.
  If another process has that session, the host stops Pi, and `phase` is `conflict`.

## Limits

| What                                        | Limit                             |
| ------------------------------------------- | --------------------------------- |
| a record, in both directions                | 8 MiB; the host drops larger ones |
| `output` of a tool item                     | the last 16 Ki characters         |
| `args` of a tool item                       | 4 Ki characters                   |
| `detail.content` of a `write` tool item     | the first 16 Ki characters        |
| `tool_output`                               | the last 1 Mi characters          |
| `text` of an `assistant` or `thinking` item | the first 256 Ki characters       |
| the items of a snapshot or a `history` page | 6 MiB, but at least one item      |
