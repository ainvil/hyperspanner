import { randomUUID } from "node:crypto";
import { mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { IMAGE_TYPES } from "../../../host/src/imagelimits.ts";
import type { Content, Message, MessageState, NewPicture, Picture } from "../shared/api.ts";
import { writePrivate } from "./files.ts";

/**
 * Moves an outbox aside that the app does not use any more, unless it is empty. Returns where it is now. The pictures
 * of its messages stay in their folder.
 */
export function setAside(path: string): string | null {
  let text: string;
  try {
    text = readFileSync(path, "utf8");
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw e;
  }
  if (text === "[]") return null;
  const aside = `${path}.${Date.now()}.not-sent`;
  renameSync(path, aside);
  return aside;
}

export type PictureData = { type: string; bytes: Buffer };

const filesOf = (messages: Message[]) =>
  messages.flatMap((m) => m.pictures ?? []).flatMap((p) => ("file" in p ? [p.file] : []));

/** The messages without a good answer, on disk, oldest first. Their pictures are files in a folder beside it. */
export class Outbox {
  private path: string;
  private pictures: string;
  private changed: () => void;
  messages: Message[] = [];
  /** Where the messages of before are, if the app could not read them. */
  unreadable: string | null = null;

  constructor(path: string, changed: () => void) {
    this.path = path;
    this.pictures = join(dirname(path), "outbox-pictures");
    this.changed = changed;
    try {
      this.messages = JSON.parse(readFileSync(path, "utf8"));
      this.removePictures(readdirSync(this.pictures)); // of a message that did not get into the outbox
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code === "ENOENT") return; // no messages yet, or no pictures
      // The next message would overwrite the file.
      this.unreadable = `${path}.${Date.now()}.unreadable`;
      renameSync(path, this.unreadable);
    }
  }

  waiting(session: string): Message[] {
    return this.messages.filter((m) => m.session === session && m.state === "waiting");
  }

  add(session: string, { pictures, ...content }: Omit<Content, "pictures"> & { pictures?: NewPicture[] }): void {
    const kept = pictures?.length ? { pictures: pictures.map((p) => this.keep(p)) } : {};
    this.set([...this.messages, { id: randomUUID(), session, ...content, ...kept, state: "waiting" }]);
  }

  private keep(picture: NewPicture): Picture {
    if ("path" in picture) return { path: picture.path };
    const ending = IMAGE_TYPES[picture.type];
    if (!ending) throw new Error("Pi takes PNG, JPEG, GIF and WebP pictures only.");
    const file = `${randomUUID()}.${ending}`;
    mkdirSync(this.pictures, { recursive: true, mode: 0o700 });
    writeFileSync(join(this.pictures, file), picture.bytes, { mode: 0o600, flush: true });
    return { file };
  }

  /** Throws if the message of the picture is gone. */
  picture(file: string): PictureData {
    const type = Object.keys(IMAGE_TYPES).find((t) => file.endsWith(`.${IMAGE_TYPES[t]}`)) ?? "";
    return { type, bytes: readFileSync(join(this.pictures, basename(file))) };
  }

  /** Removes those that no message has. */
  private removePictures(files: string[]): void {
    const used = new Set(filesOf(this.messages));
    for (const file of files) if (!used.has(file)) rmSync(join(this.pictures, file), { force: true });
  }

  /** The chat host has answered. An answer for a message that is gone changes nothing. */
  answered(id: string, res: { ok: boolean; data?: unknown; error?: string }): void {
    if (!res.ok) this.replace(id, { state: "failed", error: res.error ?? "" });
    else if ((res.data as { disposition?: string } | undefined)?.disposition === "unknown")
      this.replace(id, { state: "unknown" });
    else this.remove((m) => m.id === id);
  }

  /** Gives the messages other IDs of their sessions. */
  renameSessions(rename: (session: string) => string): void {
    const messages = this.messages.map((m) => ({ ...m, session: rename(m.session) }));
    if (messages.some((m, i) => m.session !== this.messages[i]?.session)) this.set(messages);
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
    const change = ({ id, session, text, followUp, pictures }: Message): Message => {
      return { id, session, text, followUp, pictures, ...patch };
    };
    this.set(this.messages.map((m) => (m.id === id ? change(m) : m)));
  }

  private set(messages: Message[]): void {
    writePrivate(this.path, JSON.stringify(messages));
    const before = filesOf(this.messages);
    this.messages = messages;
    this.removePictures(before);
    this.changed();
  }
}
