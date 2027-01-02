// Has the runner run the person's script `start` (runner/docs/scripts.md), which sets variables for Pi.
import { connect } from "node:net";
import { join } from "node:path";
import { setTimeout as wait } from "node:timers/promises";
import { LineFramer, MAX_REPLY_BYTES } from "./framing.ts";

export type Variables = Record<string, string>;

/** A runner that is starting again, as after an update, listens again within this time. */
const REACH_MS = 10_000;
/** The runner gives the script a minute, and then needs some time to end it. */
const LIMIT_MS = 120_000;

/** One request. It is null if the runner can't be reached or ended before its answer, and throws the error that the runner answers. */
function ask(path: string, session: string, signal: AbortSignal, reached: () => void): Promise<Variables | null> {
  return new Promise((done, fail) => {
    const socket = connect({ path, signal });
    const framer = new LineFramer(MAX_REPLY_BYTES); // the runner first sends its list of sessions
    framer.onLine = (line) => {
      const { rec } = JSON.parse(line);
      if (rec?.t === "welcome") reached();
      if (rec?.t !== "res") return;
      if (rec.ok) done(rec.data.variables);
      else fail(new Error(rec.error));
      socket.destroy();
    };
    socket.on("connect", () =>
      socket.write(`${JSON.stringify({ rec: { t: "req", id: "1", op: "run_start", session } })}\n`),
    );
    socket.on("data", (d) => framer.push(d));
    socket.on("error", () => {}); // `close` follows
    socket.on("close", () => done(null));
  });
}

/**
 * The variables that the script sets, none without a script. It throws if the script fails, or if the runner does not answer.
 * When `signal` aborts, the connection ends, and the script ends with it.
 */
export async function runStartScript(stateDir: string, session: string, signal: AbortSignal): Promise<Variables> {
  const path = join(stateDir, "sockets", "runner.sock");
  const limit = AbortSignal.timeout(LIMIT_MS);
  const either = AbortSignal.any([signal, limit]);
  let reachedAt = Date.now();
  for (;;) {
    let reached = false;
    const variables = await ask(path, session, either, () => (reached = true));
    if (variables) return variables;
    if (reached) reachedAt = Date.now(); // the runner was there until this connection ended
    signal.throwIfAborted();
    if (limit.aborted) throw new Error(`the runner did not answer within ${LIMIT_MS / 1000} s`);
    if (Date.now() - reachedAt > REACH_MS)
      throw new Error("the host could not reach the runner, which runs the script");
    await wait(200);
  }
}
