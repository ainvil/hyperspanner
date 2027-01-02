// What the host asks the runner for before it starts Pi: the variables that the person's script `start` sets
// (runner/docs/scripts.md), and the parts of plugins for the agent (runner/docs/protocol.md, "Parts for the agent").
import { connect } from "node:net";
import { join } from "node:path";
import { setTimeout as wait } from "node:timers/promises";
import { LineFramer, MAX_REPLY_BYTES } from "./framing.ts";
import type { AgentPart } from "./providers/types.ts";

export type Variables = Record<string, string>;

/** A runner that is starting again, as after an update, listens again within this time. */
const REACH_MS = 10_000;
/** The runner gives the script a minute, and then needs some time to end it. */
const SCRIPT_MS = 120_000;
/** The runner gives up after 20 s. */
const PARTS_MS = 30_000;

/** One request. It is null if the runner can't be reached or ended before its answer, and throws the error that the runner answers. */
function ask<T>(
  path: string,
  op: string,
  session: string,
  signal: AbortSignal,
  reached: () => void,
): Promise<T | null> {
  return new Promise((done, fail) => {
    const socket = connect({ path, signal });
    const framer = new LineFramer(MAX_REPLY_BYTES); // the runner first sends its list of sessions
    framer.onLine = (line) => {
      const { rec } = JSON.parse(line);
      if (rec?.t === "welcome") reached();
      if (rec?.t !== "res") return;
      if (rec.ok) done(rec.data);
      else fail(new Error(rec.error));
      socket.destroy();
    };
    socket.on("connect", () => socket.write(`${JSON.stringify({ rec: { t: "req", id: "1", op, session } })}\n`));
    socket.on("data", (d) => framer.push(d));
    socket.on("error", () => {}); // `close` follows
    socket.on("close", () => done(null));
  });
}

/** Asks until the runner answers. It throws if the runner says no, or if it does not answer within the limit. */
async function askRunner<T>(
  stateDir: string,
  op: string,
  session: string,
  limitMs: number,
  signal: AbortSignal,
): Promise<T> {
  const path = join(stateDir, "sockets", "runner.sock");
  const limit = AbortSignal.timeout(limitMs);
  const either = AbortSignal.any([signal, limit]);
  let reachedAt = Date.now();
  for (;;) {
    let reached = false;
    const data = await ask<T>(path, op, session, either, () => (reached = true));
    if (data) return data;
    if (reached) reachedAt = Date.now(); // the runner was there until this connection ended
    signal.throwIfAborted();
    if (limit.aborted) throw new Error(`the runner did not answer within ${limitMs / 1000} s`);
    if (Date.now() - reachedAt > REACH_MS) throw new Error("the host could not reach the runner");
    await wait(200);
  }
}

/**
 * The variables that the script sets, none without a script. It throws if the script fails, or if the runner does not answer.
 * When `signal` aborts, the connection ends, and the script ends with it.
 */
export async function runStartScript(stateDir: string, session: string, signal: AbortSignal): Promise<Variables> {
  return (await askRunner<{ variables: Variables }>(stateDir, "run_start", session, SCRIPT_MS, signal)).variables;
}

/** The parts of plugins that the agent loads. With an `error`, they are those that the session had before. */
export type AgentParts = { parts: AgentPart[]; error: string };

export const getAgentParts = (stateDir: string, session: string, signal: AbortSignal): Promise<AgentParts> =>
  askRunner(stateDir, "agent_parts", session, PARTS_MS, signal);
