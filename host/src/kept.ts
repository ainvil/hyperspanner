// What the chat's next host has to know if this one ends (protocol.md "The queue after a restart"): the messages that Pi
// has not taken yet, and the texts that no composer has confirmed yet.

import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import type { Returned } from "./editortext.ts";
import type { Handed } from "./providers/types.ts";
import type { Sender } from "./sender.ts";

/** `own`, `view`, `message` and `answers` are as in chat.ts. */
export type KeptMessage = Sender & {
  id: string;
  text: string;
  images: string[];
  own?: boolean;
  view?: string;
  message?: string;
  answers?: boolean;
  /** The host has given it to Pi, or was about to. */
  handed?: Handed;
  /** Pi has echoed it. It stays as long as its place in Pi's session can be mistaken for that of another message. */
  taken?: true;
};

type Saved = { messages: KeptMessage[]; returned: Returned[] };

/**
 * The file `<stateDir>/queue/<chat>.json`, which is written anew before each change counts. A message leaves it in the
 * same step in which its text gets into `returned`, so there is no moment at which a kill loses it.
 */
export class Kept {
  private path: string;
  private log: (message: string) => void;
  /** As in the file, unless the disk did not take the last change. */
  private written = "";
  private messages = new Map<string, KeptMessage>();
  private texts: Returned[] = [];

  constructor(path: string, log: (message: string) => void) {
    this.path = path;
    this.log = log;
    let text: string;
    try {
      text = readFileSync(path, "utf8");
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e;
      this.written = this.json();
      return;
    }
    try {
      const { messages, returned } = JSON.parse(text) as Saved;
      this.messages = new Map(messages.map((m) => [m.id, m]));
      this.texts = returned;
      this.written = text;
    } catch (e) {
      const aside = `${path}.${Date.now()}.unreadable`;
      renameSync(path, aside); // the next message would overwrite it
      log(`could not read the queue of the last host, which is now in ${aside}: ${e}`);
    }
  }

  /** In the order in which they came into their lane, or went to Pi. */
  get all(): KeptMessage[] {
    return [...this.messages.values()];
  }

  get returned(): Returned[] {
    return this.texts;
  }

  has(id: string): boolean {
    return this.messages.has(id);
  }

  /** Adds a message, or replaces it at the end. If the disk doesn't take it, this throws, and nothing has changed. */
  put(m: KeptMessage): void {
    const before = this.messages;
    this.messages = new Map(before);
    this.messages.delete(m.id);
    this.messages.set(m.id, m);
    try {
      this.write();
    } catch (e) {
      this.messages = before;
      throw new Error(`The chat could not write the message down: ${e instanceof Error ? e.message : String(e)}`, {
        cause: e,
      });
    }
  }

  /** Takes messages out and changes the texts for the composers, in one step. If the disk doesn't take that, the next change writes it too. */
  change({ drop = [], returned = this.texts }: { drop?: (string | undefined)[]; returned?: Returned[] }): void {
    for (const id of drop) if (id) this.messages.delete(id);
    this.texts = returned;
    this.writeOrLog();
  }

  /** Pi has echoed it. */
  take(id: string | undefined): void {
    const m = this.messages.get(id ?? "");
    if (!m) return;
    this.messages.set(m.id, { ...m, taken: true });
    this.writeOrLog();
  }

  /** The run is over: forgets the messages that Pi took, unless Pi still has another one that it hasn't echoed. */
  forgetTaken(): void {
    if (this.all.some((m) => m.handed && !m.taken)) return;
    this.change({ drop: this.all.filter((m) => m.taken).map((m) => m.id) });
  }

  private json(): string {
    const saved: Saved = { messages: this.all, returned: this.texts };
    return `${JSON.stringify(saved)}\n`;
  }

  private writeOrLog(): void {
    try {
      this.write();
    } catch (e) {
      this.log(`could not write the queue: ${e instanceof Error ? e.message : String(e)}`);
    }
  }

  private write(): void {
    const text = this.json();
    if (text === this.written) return;
    mkdirSync(dirname(this.path), { recursive: true, mode: 0o700 });
    const tmp = `${this.path}.tmp`; // a chat has one host
    writeFileSync(tmp, text, { mode: 0o600, flush: true });
    renameSync(tmp, this.path);
    this.written = text;
  }
}
