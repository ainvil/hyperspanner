import { createHash, randomBytes } from "node:crypto";
import { createServer, type Server, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { ask } from "./socket.ts";

type Events = {
  /** Takes the server's answer to the code. Throws a text for the person if the app cannot use it. */
  done(answer: unknown): void;
  /** A code did not work. The app goes on listening, since any page in the browser can send one. */
  problem(text: string): void;
};

/** One sign-in, as "Sign-in" in server/docs/protocol.md says. It listens on 127.0.0.1 until `stop`. */
export class SignIn {
  private server: string;
  private events: Events;
  private verifier = randomBytes(32).toString("base64url");
  private listener: Server;
  private stopped = new AbortController();

  constructor(server: string, events: Events) {
    this.server = server;
    this.events = events;
    this.listener = createServer((req, res) => {
      const url = URL.parse(req.url ?? "", "http://127.0.0.1"); // null for what is no address
      const code = url?.searchParams.get("code");
      if (req.method !== "GET" || url?.pathname !== "/" || !code) res.writeHead(404).end();
      else void this.exchange(code, res);
    });
  }

  /** Returns the address for the browser. `name`: what the app is called on the server. */
  async listen(name: string): Promise<string> {
    await new Promise<void>((resolve, reject) => {
      this.listener.once("error", reject);
      this.listener.listen(0, "127.0.0.1", resolve);
    });
    const port = String((this.listener.address() as AddressInfo).port);
    const challenge = createHash("sha256").update(this.verifier).digest("base64url");
    return `${this.server}/login?${new URLSearchParams({ port, name, code_challenge: challenge })}`;
  }

  stop(): void {
    this.stopped.abort();
    this.listener.close();
  }

  private async exchange(code: string, res: ServerResponse): Promise<void> {
    const { signal } = this.stopped;
    try {
      const answer = await ask(`${this.server}/login/token`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ code, code_verifier: this.verifier }),
        signal,
      });
      if (signal.aborted) throw new Error("The sign-in has ended.");
      this.events.done(answer);
      showPage(res, "You are signed in", "You can close this page, and go on in the app.");
    } catch (e) {
      showPage(res, "The sign-in did not work", "Go back to the app, and start the sign-in again.");
      if (!signal.aborted) this.events.problem((e as Error).message);
    }
  }
}

function showPage(res: ServerResponse, title: string, text: string): void {
  res.writeHead(200, {
    "Content-Type": "text/html; charset=utf-8",
    "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'",
    "Cache-Control": "no-store",
    "Referrer-Policy": "no-referrer", // the address has the code
    Connection: "close",
  });
  res.end(`<!doctype html><html lang="en"><meta charset="utf-8"><title>${title} – Hyperspanner</title>
<style>:root { color-scheme: light dark; font: 16px/1.5 system-ui, sans-serif } main { max-width: 32rem; margin: 15vh auto 0; padding: 0 1.5rem } h1 { font-size: 1.5rem }</style>
<main><h1>${title}</h1><p>${text}</p></main></html>`);
}
