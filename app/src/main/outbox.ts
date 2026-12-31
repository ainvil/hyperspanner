import { randomUUID } from "node:crypto";
import { mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import type { Message, MessageState } from "../shared/api.ts";

/** The messages without a good answer, on disk, oldest first. */
export class Outbox {
  private path: string;
  private changed: () => void;
  messages: Message[] = [];
  /** Where the messages of before are, if the app could not read them. */
  unreadable: string | null = null;

  constructor(path: string, changed: () => void) {
    this.path = path;
    this.changed = changed;
    try {
      this.messages = JSON.parse(readFileSync(path, "utf8"));
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code === "ENOENT") return;
      // The next message would overwrite the file.
      this.unreadable = `${path}.${Date.now()}.unreadable`;
      renameSync(path, this.unreadable);
    }
  }

  waiting(session: string): Message[] {
    return this.messages.filter((m) => m.session === session && m.state === "waiting");
  }

  add(session: string, text: string): Message {
    const message: Message = { id: randomUUID(), session, text, state: "waiting" };
    this.set([...this.messages, message]);
    return message;
  }

  /** The chat host has answered. An answer for a message that is gone changes nothing. */
  answered(id: string, res: { ok: boolean; data?: unknown; error?: string }): void {
    if (!res.ok) this.replace(id, { state: "failed", error: res.error ?? "" });
    else if ((res.data as { disposition?: string } | undefined)?.disposition === "unknown")
      this.replace(id, { state: "unknown" });
    else this.remove((m) => m.id === id);
  }

  /** Makes a message new, with an ID that no host has seen. */
  renew(id: string): Message | undefined {
    const old = this.messages.find((m) => m.id === id && m.state !== "waiting");
    if (!old) return;
    const id2 = randomUUID();
    this.replace(id, { id: id2, state: "waiting" });
    return this.messages.find((m) => m.id === id2);
  }

  remove(which: (m: Message) => boolean): void {
    const kept = this.messages.filter((m) => !which(m));
    if (kept.length < this.messages.length) this.set(kept);
  }

  private replace(id: string, patch: { id?: string } & MessageState): void {
    this.set(this.messages.map((m) => (m.id === id ? { id: m.id, session: m.session, text: m.text, ...patch } : m)));
  }

  private set(messages: Message[]): void {
    mkdirSync(dirname(this.path), { recursive: true });
    writeFileSync(`${this.path}.new`, JSON.stringify(messages), { mode: 0o600, flush: true });
    renameSync(`${this.path}.new`, this.path);
    this.messages = messages;
    this.changed();
  }
}
