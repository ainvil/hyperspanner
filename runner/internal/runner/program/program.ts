// The module `hyperspanner/program`, which the server part and the machine part of a plugin import from.

import {
  ask,
  type Callable,
  type Caller,
  functions,
  jsonOf,
  listeners,
  MAX_UPDATE,
  MAX_VALUE,
  type Tool,
  tell,
  tools,
} from "./records.ts";

/** The entry function of the part, which its file exports as the default. It runs once after each start. */
export type Program = () => void | Promise<void>;

/**
 * Adds a function that the other parts of the plugin can call: one of the server part with `callServer`, and one of
 * the machine part with `callMachine`. Add it before the entry function returns,
 * or before its first `await`. The arguments and the answer are JSON, each with at most 1 MiB. An error goes to the
 * caller with its message, and to the log as a whole. After a minute, the caller gets an error, and the function goes on.
 */
export function addFunction(name: string, run: Callable): void {
  if (typeof name !== "string" || !name) throw new TypeError("The name of a function is not a text.");
  if (typeof run !== "function") throw new TypeError(`“${name}” is not a function.`);
  if (functions.has(name)) throw new Error(`There are two functions “${name}”.`);
  functions.set(name, run);
}

export type { Caller };

/**
 * Adds a tool that an agent can call, under a name from the `tools` in plugin.json, for this part. Add it at the same
 * time as a function. It gets the arguments, which fit the tool's JSON schema, and the session that calls it. The agent
 * reads a text as it is, and any other answer as JSON. An error goes to the agent with its message. The limits are those
 * of a function.
 */
export function addTool<Arguments = Record<string, unknown>>(
  name: string,
  run: (args: Arguments, by: Caller) => unknown,
): void {
  if (typeof name !== "string" || !name) throw new TypeError("The name of a tool is not a text.");
  if (typeof run !== "function") throw new TypeError(`“${name}” is not a function.`);
  if (tools.has(name)) throw new Error(`There are two tools “${name}”.`);
  tools.set(name, run as Tool);
}

/**
 * Sends a JSON value of at most 16 KiB to this plugin in all of the person's apps that are open. Nobody keeps it for an
 * app that is not connected. With more than a hundred in a second, it waits.
 */
export function sendUpdate(value: unknown): void {
  tell({ t: "update" }, jsonOf(value, MAX_UPDATE, "The update"));
}

/**
 * Only for the server part: calls a function of the plugin's machine part on the machine with this ID, and returns its
 * answer. It fails with the function's own error, or after a minute. A machine that sleeps refuses the call, unless
 * `wake` is true: the call then waits up to five minutes until the machine has started.
 */
export async function callMachine<T = unknown>(
  on: { machine: string; wake?: boolean },
  name: string,
  ...args: unknown[]
): Promise<T> {
  // The plugin host would never answer a record that it cannot read.
  if (typeof on?.machine !== "string" || !on.machine) throw new TypeError("The ID of the machine is missing.");
  if (typeof name !== "string" || !name) throw new TypeError("The name of a function is not a text.");
  const call = JSON.stringify({ machine: on.machine, wake: on.wake === true, function: name });
  const json = `${call.slice(0, -1)},"args":${jsonOf(args, MAX_VALUE, "The list of arguments")}}`;
  return (await ask("machine_call", undefined, json)) as T;
}

let last: Promise<unknown> = Promise.resolve();

/** Asks for one thing after the other, so that the last of two values for a key is the one that stays. */
function inTurn(op: string, key?: string, json?: string): Promise<unknown> {
  const next = last.then(() => ask(op, key, json));
  last = next.catch(() => {});
  return next;
}

function needKey(key: unknown): void {
  if (typeof key !== "string" || !key || Buffer.byteLength(key) > 1000 || key.includes("\0"))
    throw new TypeError("A key of the store is a text of 1 to 1000 bytes, without the character U+0000.");
}

/**
 * The plugin's store on the server, with a JSON value for each key. Values and keys have at most 1 MiB together.
 * Only the server part has it. A machine part can keep files in its working directory.
 * The store goes once neither the repo's `main` nor a linked folder has the plugin.
 * It is not for secrets, since the other server parts could read it.
 * All functions fail while the server cannot be reached.
 */
export const store = {
  /** Gives `undefined` if the store does not have the key. */
  async get<T = unknown>(key: string): Promise<T | undefined> {
    needKey(key);
    return (await inTurn("store_get", key)) as T | undefined;
  },
  async set(key: string, value: unknown): Promise<void> {
    needKey(key);
    await inTurn("store_set", key, jsonOf(value, MAX_VALUE, "The value"));
  },
  async delete(key: string): Promise<void> {
    needKey(key);
    await inTurn("store_delete", key);
  },
  async keys(): Promise<string[]> {
    return (await inTurn("store_keys")) as string[];
  },
};

/**
 * Returns a token with which another service, such as OpenBao, can check who asks.
 * For the server part, that is a server part of this person's plugins, and for a machine part, this machine.
 * The audience is the name that this service expects in a token for it, such as its address.
 * The token is valid for five minutes.
 */
export async function identity(audience: string): Promise<string> {
  // The plugin host takes only a text, and would never answer another request.
  if (typeof audience !== "string" || audience.length > 1000) {
    throw new Error("The receiver of the token has to be a text of at most 1000 characters.");
  }
  return (await ask("identity", audience)) as string;
}

/** One of the person's machines. */
export type Machine = {
  id: string;
  name: string;
  /** Its runner has a connection to the server. */
  connected: boolean;
  /** The server has stopped it, and starts it again once something needs it. */
  asleep: boolean;
  /** This machine part runs on it. */
  self: boolean;
};

/** A session that is not archived, as its machine last told the server. */
export type Session = {
  /** It names the machine too, and is the same in the app part. */
  id: string;
  machine: string;
  folder: string;
  /** The name of the folder in `~/projects` that `folder` is or lies in. */
  project?: string;
  title: string | null;
  /** Nobody has closed it. */
  open: boolean;
  /** Its chat host runs. */
  running: boolean;
  /** What its agent does, such as "idle" or "working". It is null without a chat host. */
  phase: string | null;
  /** It asks the person something. */
  asks: boolean;
  /** As in "2027-01-31T12:00:00Z". */
  created: string;
  /** The ID of the session whose agent started it. */
  startedBy: string | null;
  /** The ID of the plugin that started it. Both are null if the person did. */
  startedByPlugin: string | null;
  /**
   * How many runs have ended without and with an error, and how many questions the runs have asked the person, since the
   * session was started. The counts only grow, so a plugin that keeps them finds out what it has missed. It is null if
   * the session's chat host is from before the counts.
   */
  runs: { finished: number; failed: number; questions: number } | null;
  /** The Git worktrees that were made for the session and are there, or null if the machine's runner is too old to say. */
  worktrees: Worktree[] | null;
};

export type Worktree = {
  /** The repo's main checkout. */
  checkout: string;
  path: string;
  /** The one that it is on now, or empty if it is on none. */
  branch: string;
};

/**
 * What has happened on one of the person's machines. The session or the machine is as the server knew it right after
 * that, so a session that did several things at once is the same in each event.
 */
export type PluginEvent =
  | {
      /**
       * It was started, a run has finished or failed, a run asks the person something, or it was archived.
       * A run that somebody stopped is no event.
       */
      type: "session_started" | "session_finished" | "session_failed" | "session_asks" | "session_archived";
      session: Session;
    }
  | {
      /** It was added or created, its runner has connected, it goes to sleep, or it was removed or deleted. */
      type: "machine_created" | "machine_connected" | "machine_sleeps" | "machine_deleted";
      machine: Machine;
    }
  /** Events can be missing before this one, such as after a lost connection to the server. */
  | { type: "events_missed" };

/**
 * Only for the server part: calls a function for each event. Add it at the same time as a function that others can call.
 * It does not wait for the last event's call to end. An error goes to the log. Nothing repeats an event that came while
 * the plugin did not run, so list the sessions once after each start, and after `events_missed`.
 */
export function onEvent(run: (event: PluginEvent) => unknown): void {
  if (typeof run !== "function") throw new TypeError("What should run for an event is not a function.");
  listeners.push(run);
}

export type ConversationItem = {
  id: string;
  kind: "user" | "assistant" | "tool" | "notice";
  created: string;
  /** For a tool, the title of the call. Its output and the agent's thinking are not here. */
  text: string;
  /** Of a tool: "pending", "running", "done" or "error". */
  status?: string;
  error?: string;
  /** Who has sent a message of the kind "user", if not the person: the title of a session, or the ID of a plugin. */
  from?: string;
  fromSessionId?: string;
  fromPlugin?: string;
};

export type Conversation = {
  title: string | null;
  phase: string | null;
  /** What the session asks the person now. Only the person can answer. */
  question: string | null;
  /** The oldest first. */
  items: ConversationItem[];
  /** There are older ones, which `before` gets. */
  hasOlder: boolean;
};

function textOf(value: unknown, what: string): string {
  if (typeof value !== "string" || !value.trim()) throw new TypeError(`${what} is missing.`);
  return value;
}

/** Has the plugin host do something with sessions or machines. */
async function manage<T>(op: string, value: object = {}): Promise<T> {
  return (await ask(op, undefined, jsonOf(value, MAX_VALUE, "The request"))) as T;
}

const sessionValue = (session: string) => ({ session: textOf(session, "The ID of the session") });

/** Lists the person's machines. It wakes none. */
export async function listMachines(): Promise<Machine[]> {
  return manage("machines");
}

/**
 * Lists the sessions of all machines, or of one. It wakes none: the server answers with what each machine last told
 * it. That is at most a few seconds old for a machine with a connection, and can be days old for any other.
 * A machine part gets those of other machines only if the person lets its machine reach them, which holds for all
 * functions below too.
 */
export async function listSessions(of: { machine?: string } = {}): Promise<Session[]> {
  return manage("sessions", { machine: of.machine });
}

/**
 * Starts a session in a folder of a machine, sends its first message, and returns its ID. A machine that sleeps wakes up.
 * The model is as in "anthropic/claude-opus-4-5". Without one, pi takes its default. The app shows that this plugin has started it.
 * On each machine, a plugin can have 8 sessions of its own open. Within an hour, it can start sessions and send messages 100 times.
 */
export async function startSession(session: {
  machine: string;
  folder: string;
  message: string;
  title?: string;
  model?: string;
}): Promise<string> {
  const { title, model } = session;
  return manage("start_session", {
    machine: textOf(session.machine, "The ID of the machine"),
    folder: textOf(session.folder, "The folder"),
    message: textOf(session.message, "The message"),
    title,
    model,
  });
}

/**
 * Returns the end of a session's conversation, or what comes before an item. The session must be open.
 * A machine that sleeps refuses this, unless `wake` is true: the call then waits until the machine has started.
 */
export async function readSession(
  session: string,
  options: { before?: string; wake?: boolean } = {},
): Promise<Conversation> {
  return manage("read_session", { ...sessionValue(session), before: options.before, wake: options.wake === true });
}

/**
 * Sends a message to the agent of an open session, which sees that it is from a plugin and not from the person.
 * If the agent works, the message goes into its run, or waits for the end of the run with `afterRun`.
 * After 100 runs without a message of the person, a session takes no more. A machine that sleeps wakes up.
 */
export async function sendMessage(
  session: string,
  message: string,
  options: { afterRun?: boolean } = {},
): Promise<void> {
  await manage("send_message", {
    ...sessionValue(session),
    message: textOf(message, "The message"),
    afterRun: options.afterRun === true,
  });
}

/** Stops what the agent of a session does now. A machine that sleeps wakes up, as for the next function. */
export async function stopRun(session: string): Promise<void> {
  await manage("stop_run", sessionValue(session));
}

/** Archives a session, and returns what the person should know about its worktrees, if anything. */
export async function archiveSession(session: string): Promise<string[]> {
  return (await manage<string[] | null>("archive_session", sessionValue(session))) ?? [];
}
