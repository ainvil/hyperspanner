// The messages that came with an ID (protocol.md "Repeated messages"): a client sends one again if it got no answer.

import { appendFileSync, mkdirSync, readFileSync } from "node:fs";
import { dirname } from "node:path";

/** What a client gets for a message that Pi may have or not: Pi or the host ended before it answered. */
export const UNKNOWN = { disposition: "unknown" };

type Line = { id: string; data?: unknown; error?: string };

/**
 * Runs each message once, and gives a repeat the first one's answer. The file has a line for each ID, written before the
 * message goes to Pi, and one for its answer. It stays when the host ends, for the chat's next host.
 */
export class Messages {
  private path: string;
  private answers = new Map<string, Promise<unknown>>();

  constructor(path: string) {
    this.path = path;
    mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
    let text = "";
    try {
      text = readFileSync(path, "utf8");
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
    }
    for (const json of text.split("\n")) {
      let line: Line;
      try {
        line = JSON.parse(json);
      } catch {
        continue; // an empty line, or one that was cut off
      }
      const failed = line.error !== undefined;
      const answer = failed ? Promise.reject(new Error(line.error)) : Promise.resolve(line.data ?? UNKNOWN);
      answer.catch(() => {}); // most are never asked for
      this.answers.set(line.id, answer);
    }
  }

  /** Fails without a call of `send` if the ID can't be written down: a repeat could then reach Pi twice. */
  async once(id: string, send: () => Promise<unknown>): Promise<unknown> {
    const known = this.answers.get(id);
    if (known) return known;
    this.write({ id });
    const answer = send();
    this.answers.set(id, answer);
    let line: Line;
    try {
      line = { id, data: await answer };
    } catch (e) {
      line = { id, error: e instanceof Error ? e.message : String(e) };
    }
    try {
      this.write(line);
    } catch {} // the next host then answers "unknown"
    return answer;
  }

  private write(line: Line): void {
    // The line break comes first, since the line before may have been cut off.
    appendFileSync(this.path, `\n${JSON.stringify(line)}`, { mode: 0o600, flush: true });
  }
}
