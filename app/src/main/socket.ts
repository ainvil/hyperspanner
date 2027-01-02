// The requests and WebSockets of the app to the server (server/docs/protocol.md). None follows a redirect, which could
// take the app's token or the code of a sign-in to another address.

import type { IncomingMessage } from "node:http";
import WebSocket from "ws";

/** A side sends a ping this often, and gives up after hearing nothing at all for `SILENCE_MS`. */
const PING_MS = 5000;
const SILENCE_MS = 15_000;

/** The server itself answers after ten seconds if the machine's runner does not. */
const ANSWER_MS = 15_000;

/** The code of a refusal, and the reason for the end of a connection, while the machine's runner updates itself. */
export const UPDATING = "updating";

/** The codes of refusals about a machine that sleeps, that starts, or whose runner is not there. */
export const ASLEEP = "asleep";
export const WAKING = "waking";
export const NOT_CONNECTED = "not_connected";

/** More than a refusal of the server has. */
const MAX_REFUSAL = 4096;

/** An answer of the server that is not the one asked for. */
export class Refused extends Error {
  readonly code: string;
  constructor(code: string, text: string) {
    super(text);
    this.code = code;
  }
}

/** The error comes from the server as `Refused`, or from something in front of it. */
function refusal(status: number | undefined, body: string): Error {
  try {
    const { code, error } = JSON.parse(body);
    if (typeof code === "string" && typeof error === "string") return new Refused(code, error.slice(0, 500));
  } catch {
    // not the server's own answer
  }
  return new Error(`The server's address answers with status ${status}.`);
}

/** An error's text for the person. Node leaves the message empty if it has tried several addresses of a host. */
export function explain(e: Error): string {
  const cause = e instanceof AggregateError ? e.errors[0] : e.cause; // `fetch` itself says only that it failed
  return cause instanceof Error ? explain(cause) : e.message;
}

/** Sends a request and returns the JSON of its answer. An error never quotes the answer, which can hold a token. */
export async function ask(address: string, init: RequestInit, limit = ANSWER_MS): Promise<unknown> {
  const signal = AbortSignal.any([...(init.signal ? [init.signal] : []), AbortSignal.timeout(limit)]);
  const body = await fetchBytes(address, { ...init, signal });
  if (!body.length) return null;
  try {
    return JSON.parse(body.toString());
  } catch {
    throw new Error("The address does not answer like a server of Hyperspanner.");
  }
}

/** Sends a request and returns the body of its answer. */
export async function fetchBytes(address: string, init: RequestInit): Promise<Buffer> {
  let res: Response;
  let body: Buffer;
  try {
    res = await fetch(address, { ...init, redirect: "manual" });
    body = Buffer.from(await res.arrayBuffer());
  } catch (e) {
    throw new Error(explain(e as Error));
  }
  if (!res.ok) throw refusal(res.status, body.toString());
  return body;
}

export const bearer = (token: string) => ({ Authorization: `Bearer ${token}` });

type Events = {
  /** From now on, the connection takes data. */
  open?(send: (data: string) => void, ws: WebSocket): void;
  message?(data: Buffer): void;
};

/** Holds a WebSocket open until `signal` ends it. The promise never resolves, and its error says why the connection ended. */
export function holdOpen(address: string, token: string, signal: AbortSignal, events: Events): Promise<never> {
  signal.throwIfAborted(); // while the caller waited for something else
  const ws = new WebSocket(address, {
    headers: bearer(token),
    followRedirects: false,
    handshakeTimeout: ANSWER_MS,
    perMessageDeflate: false,
  });
  let ping: NodeJS.Timeout | undefined;
  let silence: NodeJS.Timeout | undefined;
  let stop = () => {};
  return new Promise<never>((_, reject) => {
    stop = () => reject(signal.reason);
    signal.addEventListener("abort", stop);
    ws.on("error", reject);
    // The server says with this reason that the machine's runner restarts for an update.
    ws.on("close", (code, reason) =>
      reject(String(reason) === UPDATING ? new Refused(UPDATING, "") : new Error(`The connection ended (${code}).`)),
    );
    ws.on("unexpected-response", (_request, res: IncomingMessage) => {
      // `handshakeTimeout` has ended with the headers.
      silence = setTimeout(() => reject(new Error("The server does not answer.")), ANSWER_MS);
      let body = "";
      const done = () => reject(refusal(res.statusCode, body));
      res.setEncoding("utf8").on("end", done).on("error", reject);
      res.on("data", (piece) => {
        body += piece;
        if (body.length > MAX_REFUSAL) done();
      });
    });
    ws.on("open", () => {
      ping = setInterval(() => ws.ping(), PING_MS);
      // While the reader of a stream is slow, `ws` does not look for signs either.
      const silent = () => (ws.isPaused ? silence?.refresh() : reject(new Error("The server does not answer.")));
      silence = setTimeout(silent, SILENCE_MS);
      events.open?.((data) => ws.send(data), ws);
    });
    for (const sign of ["message", "ping", "pong"]) ws.on(sign, () => silence?.refresh());
    ws.on("message", (data) => {
      if (!signal.aborted) events.message?.(data as Buffer); // `ws` gives a Buffer unless told otherwise
    });
  }).finally(() => {
    signal.removeEventListener("abort", stop);
    clearInterval(ping);
    clearTimeout(silence);
    ws.terminate();
  });
}
