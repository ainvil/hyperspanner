// The module `hyperspanner/program`, which the server part and the machine part of a plugin import from.

import {
  ask,
  type Callable,
  type Caller,
  functions,
  jsonOf,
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
