import { createHash, randomBytes } from "node:crypto";
import { ask } from "./socket.ts";

/** One sign-in, as "Sign-in" in server/docs/protocol.md says. */
export class SignIn {
  private server: string;
  private verifier = randomBytes(32).toString("base64url");
  private stopped = new AbortController();

  constructor(server: string) {
    this.server = server;
  }

  /** The address for the browser. `name`: what the app is called on the server. */
  address(name: string): string {
    const challenge = createHash("sha256").update(this.verifier).digest("base64url");
    return `${this.server}/login?${new URLSearchParams({ name, code_challenge: challenge })}`;
  }

  /** Returns the server's answer to the code. */
  exchange(code: string): Promise<unknown> {
    return ask(`${this.server}/login/token`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ code, code_verifier: this.verifier }),
      signal: this.stopped.signal,
    });
  }

  stop(): void {
    this.stopped.abort();
  }
}

/** The code in an address with which the browser opens the app, or null if the address has none. */
export function codeIn(address: string): string | null {
  const url = URL.parse(address);
  return url?.protocol === "hyperspanner:" && url.host === "signin" ? url.searchParams.get("code") : null;
}
