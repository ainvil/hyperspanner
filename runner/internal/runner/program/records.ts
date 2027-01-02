// The records between this process and the plugin host or the runner (../programcalls.go), which are lines of JSON.
// What is said of the plugin host here holds for the runner too, which runs the machine parts.
//
// From the plugin host, on file 3:
//
// - {"t":"call","id":"…","function":"…","args":[…]}: another part of the plugin calls a function.
//   With a "by":{"machine":"…","session":"…"}, the agent of this session calls a tool, and "args" has one value.
// - {"t":"answer","id":"…","value":…}, or with an "error" in place of the value: the answer to an `ask`.
// - {"t":"event","event":{"type":"session_finished","session":{…}}}: only for a server part.
//
// From this process, on file 4:
//
// - {"t":"running"}: the entry function has returned. Only then does the plugin host send calls.
// - {"t":"error","error":"…"}: an error that nobody has caught, which ends the process.
// - {"t":"answer","id":"…","value":…}, or with an "error": the answer to a `call`. Without both, it is `undefined`.
// - {"t":"update","value":…}: for all apps that listen.
// - {"t":"ask","id":"…","op":"store_get","key":"…"}: the other ones are "store_set", with a value, "store_delete",
//   "store_keys", which has no key, "identity", whose key is the audience of the token, and "machine_call", whose value
//   is {"machine":"…","wake":false,"function":"…","args":[…]}. Those about sessions and machines have at most a value:
//   "machines", "sessions", "start_session", "read_session", "send_message", "stop_run" and
//   "archive_session" (../pluginsessions.go).
//
// A program that the plugin starts gets neither file, so it cannot take a record or write between two.

import { writeSync } from "node:fs";
import { Socket } from "node:net";
import { inspect } from "node:util";

const FROM_HOST = 3;
const TO_HOST = 4;

/** The `maxLine` in ../program.go leaves room for the rest of a record. */
export const MAX_VALUE = 1024 * 1024;
/** The same as `maxUpdate` in ../programcalls.go. */
export const MAX_UPDATE = 16 * 1024;
const MAX_ERROR = 5000;

/** Sends a record, with `json` as its value, if it has one. The plugin host reads at once, so this waits only if it is busy. */
export function tell(record: object, json?: string): void {
  const head = JSON.stringify(record);
  let rest = Buffer.from(json === undefined ? `${head}\n` : `${head.slice(0, -1)},"value":${json}}\n`);
  while (rest.length) rest = rest.subarray(writeSync(TO_HOST, rest));
}

/** The value as JSON. The error names it as `what` says, if JSON cannot hold it or if it is too long. */
export function jsonOf(value: unknown, most: number, what: string): string {
  const json = JSON.stringify(value);
  if (json === undefined) throw new TypeError(`${what} is not a JSON value.`);
  if (Buffer.byteLength(json) > most) throw new RangeError(`${what} has more than ${most / 1024} KiB.`);
  return json;
}

export type Callable = (...args: never[]) => unknown;

/** The functions that the other parts can call, by their names. */
export const functions = new Map<string, Callable>();

/** The session whose agent calls a tool, and the ID of its machine. */
export type Caller = { machine: string; session: string };
export type Tool = (args: never, by: Caller) => unknown;

/** The tools for agents, by their names. */
export const tools = new Map<string, Tool>();

/** What the plugin has added with `onEvent`. */
export const listeners: ((event: never) => unknown)[] = [];

type Waiting = { resolve(value: unknown): void; reject(error: Error): void };
const waiting = new Map<string, Waiting>();
let asked = 0;

/** Has the plugin host do something for the plugin. */
export function ask(op: string, key?: string, json?: string): Promise<unknown> {
  const id = String(++asked);
  return new Promise((resolve, reject) => {
    waiting.set(id, { resolve, reject });
    tell({ t: "ask", id, op, key }, json);
  });
}

type FromHost =
  | { t: "call"; id: string; function: string; args: never[]; by?: Caller }
  | { t: "answer"; id: string; value?: unknown; error?: string }
  | { t: "event"; event: never };

async function call(id: string, name: string, args: never[], by?: Caller): Promise<void> {
  const kind = by ? "tool" : "function";
  try {
    const run = by ? tools.get(name) : functions.get(name);
    if (!run) throw new Error(`This part of the plugin has no ${kind} “${name}”.`);
    const value = await (by ? (run as Tool)(args[0] as never, by) : (run as Callable)(...args));
    tell({ t: "answer", id }, value === undefined ? undefined : jsonOf(value, MAX_VALUE, "The answer"));
  } catch (error) {
    console.error(`The ${kind} “${name}” has failed:`, error);
    const text = (error instanceof Error && error.message) || inspect(error);
    tell({ t: "answer", id, error: text.slice(0, MAX_ERROR) });
  }
}

async function hear(listener: (event: never) => unknown, event: never): Promise<void> {
  try {
    await listener(event);
  } catch (error) {
    console.error("A function for events has failed:", error);
  }
}

function take(record: FromHost): void {
  if (record.t === "event") for (const listener of listeners) void hear(listener, record.event);
  if (record.t === "call") void call(record.id, record.function, record.args, record.by);
  if (record.t !== "answer") return;
  const one = waiting.get(record.id);
  waiting.delete(record.id);
  if (record.error === undefined) one?.resolve(record.value);
  else one?.reject(new Error(record.error));
}

/** Takes the records of the plugin host, and ends this process with it. */
export function listen(): void {
  let rest = "";
  const host = new Socket({ fd: FROM_HOST, readable: true, writable: false });
  host.setEncoding("utf8").on("data", (piece) => {
    const lines = (rest + piece).split("\n");
    rest = lines.pop() ?? "";
    for (const line of lines) take(JSON.parse(line));
  });
  host.on("end", () => process.exit());
}

/** Tells of the error that ends this process. */
export const fail = (error: unknown): void => tell({ t: "error", error: inspect(error).slice(0, MAX_ERROR) });
