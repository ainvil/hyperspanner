// The messages that came with an ID (protocol.md "Repeated messages" and "What became of a message"): a client sends one
// again if it got no answer, and the runner reads what became of it.

import { appendFileSync, mkdirSync, readFileSync } from "node:fs";
import { dirname } from "node:path";

/** What a client gets for a message that Pi may have or not: Pi or the host ended before it answered. */
export const UNKNOWN = { disposition: "unknown" };

/** How the run with a message ended. "lost": Pi never took the message. */
export type End = "done" | "failed" | "stopped" | "lost";

/** A line has one of the fields next to its `id`. An older host's lines have no `open`, `kept`, `taken`, `question` or `end`. */
type Line = {
  id: string;
  open?: true;
  kept?: true;
  data?: unknown;
  error?: string;
  taken?: true;
  question?: string;
  end?: End;
};

/**
 * Runs each message once, and gives a repeat the first one's answer. The file has a line for each ID, written before the
 * message goes to Pi, one for its answer, and those that say what became of it. It stays when the host ends, for the
 * chat's next host.
 */
export class Messages {
  private path: string;
  private answers = new Map<string, Promise<unknown>>();
  /** The messages without an `end`, and whether Pi has taken each. */
  private open = new Map<string, { taken: boolean }>();

  /** The lines of `note` that couldn't be written. */
  private unwritten: Line[] = [];
  private log: (message: string) => void;

  /** The messages that the host has answered for: their clients don't have them any more. */
  private accepted = new Set<string>();

  /**
   * `asked`: a run of the last host left a question open, so the messages that Pi has taken don't end yet. `kept`: the
   * messages that the last host still had, which don't end yet either.
   */
  constructor(path: string, log: (message: string) => void, asked = false, kept = new Set<string | undefined>()) {
    this.path = path;
    this.log = log;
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
      if (line.open) this.open.set(line.id, { taken: false });
      if (line.taken) this.open.set(line.id, { taken: true });
      if (line.end) this.open.delete(line.id);
      if (line.kept || line.taken || line.question !== undefined || line.end) continue;
      const failed = line.error !== undefined;
      this.noteAnswer(line);
      const answer = failed ? Promise.reject(new Error(line.error)) : Promise.resolve(line.data ?? UNKNOWN);
      answer.catch(() => {}); // most are never asked for
      this.answers.set(line.id, answer);
    }
    // The last host left these open, and its Pi has ended with it.
    for (const [id, { taken }] of [...this.open])
      if (taken ? !asked : !kept.has(id)) this.end(id, taken ? "failed" : "lost");
  }

  /** The message came before, so `once` gives its first answer. */
  has(id: string): boolean {
    return this.answers.has(id);
  }

  /** The client has an answer that says that the message is the host's now. After any other, or none, it keeps the message itself. */
  hasAccepted(id: string): boolean {
    return this.accepted.has(id);
  }

  isOpen(id: string): boolean {
    return this.open.has(id);
  }

  private noteAnswer({ id, data }: Line): void {
    const { disposition } = (data ?? UNKNOWN) as typeof UNKNOWN;
    if (disposition !== UNKNOWN.disposition) this.accepted.add(id);
  }

  /** Fails without a call of `send` if the ID can't be written down: a repeat could then reach Pi twice. */
  async once(id: string, send: () => Promise<unknown>): Promise<unknown> {
    const known = this.answers.get(id);
    if (known) return known;
    this.write([{ id, open: true }], true);
    this.open.set(id, { taken: false });
    const answer = send();
    this.answers.set(id, answer);
    let line: Line;
    try {
      line = { id, data: await answer };
    } catch (e) {
      line = { id, error: e instanceof Error ? e.message : String(e) };
    }
    try {
      this.write([line], true);
    } catch {} // the next host then answers "unknown"
    this.noteAnswer(line);
    return answer;
  }

  /** The chat's next host gets the message too, if this one ends first. So nobody may end it meanwhile. */
  keep(id: string | undefined): void {
    if (id !== undefined && this.open.has(id)) this.note({ id, kept: true });
  }

  /** Pi has taken the message into a run. This and the next two ignore a message that has ended or has no ID. */
  take(id: string | undefined): void {
    const m = id === undefined ? undefined : this.open.get(id);
    if (!m || m.taken) return;
    m.taken = true;
    this.note({ id: id!, taken: true });
  }

  /** The run with the message asks the person something. */
  ask(id: string, question: string): void {
    if (this.open.has(id)) this.note({ id, question });
  }

  end(id: string | undefined, end: End): void {
    if (id !== undefined && this.open.delete(id)) this.note({ id, end });
  }

  /** The run asks the person something: for each message that Pi has taken into it. */
  askRun(question: string): void {
    for (const id of this.ofRun()) this.ask(id, question);
  }

  /** The run has ended, and with it each message that Pi had taken into it. */
  endRun(end: End): void {
    for (const id of this.ofRun()) this.end(id, end);
  }

  private ofRun(): string[] {
    return [...this.open].flatMap(([id, { taken }]) => (taken ? [id] : []));
  }

  /** If the disk is full, say, the chat goes on without the line, and writes it before the next one. */
  private note(line: Line): void {
    this.unwritten.push(line);
    try {
      this.write([], false);
    } catch (e) {
      this.log(`what became of a message isn't written yet: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  /** `flush`: the lines outlast a power cut, which takes the host a moment. Every line outlasts the host's end. */
  private write(lines: Line[], flush: boolean): void {
    // The line break comes first, since the line before may have been cut off.
    const text = [...this.unwritten, ...lines].map((line) => `\n${JSON.stringify(line)}`).join("");
    appendFileSync(this.path, text, { mode: 0o600, flush });
    this.unwritten = [];
  }
}
