import { randomUUID } from "node:crypto";
import { MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import { PIECE_BYTES } from "../../../host/src/imagelimits.ts";
import { PROTOCOL_VERSION as HOST_VERSION } from "../../../host/src/version.ts";
import type {
  Api,
  AppEvent,
  AppUpdate,
  Connection,
  HostRecord,
  Message,
  Mod,
  Picture,
  SavedList,
  Session,
  SessionOp,
} from "../shared/api.ts";
import { hostId, type PictureRef } from "../shared/pictures.ts";
import type { Link, LinkEvents } from "./link.ts";
import { Outbox, type PictureData } from "./outbox.ts";
import { appInstallCommand, runnerInstallCommand } from "./settings.ts";

/** `ProtocolVersion` in runner/internal/runner/client.go. */
export const RUNNER_VERSION = 1;

/** The wait before the app attaches again to a host that let it go. */
const ATTACH_AGAIN_MS = 1000;

/** The host drops a larger record, and room for the rest of the request is needed too. */
const MAX_TEXT_BYTES = MAX_RECORD_BYTES - 1024;

/** The bytes of the pictures that the app keeps, so that one that the person scrolls back to is there at once. */
const MAX_KEPT_BYTES = 100 * 1024 * 1024;

/** A request got no answer, and can get one on the next connection. */
class ConnectionLost extends Error {}

type Answer = { ok: boolean; data?: unknown; error?: string };
type RunnerRecord =
  | { t: "welcome"; v: number }
  | { t: "sessions"; sessions: Session[] }
  | { t: "mods"; mods: Mod[] }
  | ({ t: "res"; id: string } & Answer)
  | { t: "detached"; session: string };
type Request = { rec: object; repeat: boolean; answer: (a: Answer) => void };
type HostRequest = { session: string; rec: object; resolve(data: unknown): void; reject(e: Error): void };

/**
 * Where a session's connection to its host stands. The app waits for each answer before it asks for the next change,
 * since the runner works on several requests at once.
 * `refused`: the host speaks another version, and stays so until it has ended.
 */
type Attachment = "attaching" | "greeting" | "live" | "detaching" | "refused";

/**
 * Speaks with the runner and the chat hosts (runner/docs/protocol.md, host/docs/protocol.md). It outlives the
 * connection: requests that can be repeated and messages without an answer go out again on the next one.
 */
export class Client {
  private link: Link;
  private emit: (event: AppEvent) => void;
  readonly outbox: Outbox;
  /** Under this name, a host knows the app again after a reconnect. */
  private view = randomUUID();

  private connection: Connection = { state: "connecting", error: null };
  /** Null until the runner has sent its list. */
  private sessions: Session[] | null = null;
  /** The same for the mods. */
  private mods: Mod[] | null = null;
  /** The last `app-update`. */
  private appUpdate: AppUpdate | null = null;
  private selected: string | null = null;
  private attachments = new Map<string, Attachment>();
  private attachAgain = new Map<string, NodeJS.Timeout>();
  private nextId = 0;
  private requests = new Map<string, Request>();
  /** They go out once the session is attached, and keep it attached until they have their answers. */
  private hostRequests = new Map<string, HostRequest>();
  /** The host of each session, by `hostId`. */
  private hosts = new Map<string, string>();
  /** The messages that went out on the session's current connection. */
  private sent = new Map<string, Set<string>>();
  private delivering = new Set<string>();
  /** Ends when the last piece of a picture has its answer. */
  private lastPiece: Promise<unknown> = Promise.resolve();
  /** The pictures read last, by their reference, the newest at the end. */
  private pictures = new Map<string, Promise<PictureData>>();

  private server: string;

  /** `server`: the address that gives out the installers. */
  constructor(
    outboxFile: string,
    connect: (events: LinkEvents) => Link,
    emit: (event: AppEvent) => void,
    server: string,
  ) {
    this.emit = emit;
    this.server = server;
    this.outbox = new Outbox(outboxFile, () => this.emitMessages());
    this.link = connect({
      record: (rec) => this.receive(rec),
      down: (connection) => this.down(connection),
      appUpdate: (update) => {
        this.appUpdate = update;
        this.emit({ type: "app-update", update });
      },
    });
    this.link.start();
  }

  // ---------------------------------------------------------------- the window

  /** A window that has just loaded knows nothing: it gets all of the state, and the snapshot of what it selects. */
  windowReady(): void {
    this.emit({ type: "connection", connection: this.connection });
    this.emit({ type: "app-update", update: this.appUpdate });
    if (this.sessions) this.emit({ type: "sessions", sessions: this.sessions });
    if (this.mods) this.emit({ type: "mods", mods: this.mods });
    this.emitMessages();
    this.selected = null;
    for (const [session, attachment] of this.attachments)
      if (attachment === "refused") this.attachments.delete(session);
      else this.resync(session);
  }

  select(session: string | null): void {
    this.selected = session;
    this.settle();
  }

  resync(session: string): void {
    if (this.attachments.get(session) === "live") this.detach(session);
  }

  async sessionOp(op: SessionOp, session: string, folder?: string, file?: string): Promise<void> {
    await this.ask({ op, session, folder, file }, true);
    if (op === "remove") this.outbox.remove((m) => m.session === session);
  }

  savedSessions(query: string, refresh: boolean): Promise<SavedList> {
    return this.ask({ op: "saved_sessions", query, refresh }, true) as Promise<SavedList>;
  }

  async closeSavedSessions(): Promise<void> {
    await this.ask({ op: "close_saved_sessions" }, true);
  }

  hostOp(session: string, op: string, args: Record<string, unknown> = {}): Promise<unknown> {
    if (op === "send") throw new Error("A message goes through the outbox");
    const attachment = this.attachments.get(session);
    // The app attaches to the selected session again, also if it is still letting go of it.
    const waits = session === this.selected && attachment !== undefined && attachment !== "refused";
    if (attachment !== "live" && !waits) throw new ConnectionLost("This session is not connected");
    const id = `h${++this.nextId}`;
    const rec = { ...args, t: "req", id, op };
    return new Promise((resolve, reject) => {
      this.hostRequests.set(id, { session, rec, resolve, reject });
      if (attachment === "live") this.toHost(session, rec);
    });
  }

  send(session: string, message: Parameters<Api["send"]>[1]): void {
    if (Buffer.byteLength(JSON.stringify(message.text)) > MAX_TEXT_BYTES)
      throw new Error("This message is too large to send.");
    this.outbox.add(session, message);
    void this.deliver(session);
    this.settle();
  }

  sendAgain(id: string): void {
    const message = this.outbox.renew(id);
    if (message) void this.deliver(message.session);
    this.settle();
  }

  discard(id: string): void {
    this.outbox.remove((m) => m.id === id);
    this.settle();
  }

  /** The code of a mod's build. It fails if the runner has another build by now. */
  async modCode(mod: string, hash: string): Promise<Buffer> {
    const pieces: Buffer[] = [];
    for (let offset = 0; ; ) {
      const data = await this.ask({ op: "mod_code", mod, hash, offset }, true);
      const { code, bytes } = data as { code: string; bytes: number };
      const piece = Buffer.from(code, "base64");
      pieces.push(piece);
      offset += piece.length;
      if (offset >= bytes || !piece.length) return Buffer.concat(pieces);
    }
  }

  stop(): void {
    this.link.stop();
  }

  // ---------------------------------------------------------------- the runner

  private receive(envelope: unknown): void {
    if (typeof envelope !== "object" || envelope === null || !("rec" in envelope)) return;
    if ("session" in envelope) this.fromHost(String(envelope.session), envelope.rec as HostRecord);
    else this.fromRunner(envelope.rec as RunnerRecord);
  }

  private fromRunner(rec: RunnerRecord): void {
    switch (rec.t) {
      case "welcome":
        if (rec.v !== RUNNER_VERSION) {
          this.link.stop();
          this.setConnection({
            state: "wrong-version",
            part: "runner",
            version: rec.v,
            app: RUNNER_VERSION,
            appInstallCommand: appInstallCommand(this.server),
            runnerInstallCommand: runnerInstallCommand(this.server),
          });
          return;
        }
        this.setConnection({ state: "connected" });
        for (const { rec: request } of this.requests.values()) this.link.send({ rec: request });
        return;
      case "sessions":
        this.sessions = rec.sessions;
        this.emit({ type: "sessions", sessions: rec.sessions });
        // Another host may speak the app's version.
        for (const [session, attachment] of this.attachments)
          if (attachment === "refused" && !this.running(session)) this.attachments.delete(session);
        this.settle();
        return;
      case "mods":
        this.mods = rec.mods;
        this.emit({ type: "mods", mods: rec.mods });
        return;
      case "res": {
        const request = this.requests.get(rec.id);
        this.requests.delete(rec.id);
        request?.answer(rec);
        return;
      }
      case "detached": {
        // While the app attaches, this is about the connection before.
        const attachment = this.attachments.get(rec.session);
        if (attachment === "greeting" || attachment === "live") this.lost(rec.session);
      }
    }
  }

  private down(connection: Connection): void {
    this.setConnection(connection);
    this.attachments.clear();
    for (const [id, request] of this.requests) if (!request.repeat) this.requests.delete(id);
    this.failHostRequests();
  }

  /** `repeat`: a request that gets no answer goes out again on the next connection. */
  private ask(request: Record<string, unknown>, repeat: boolean): Promise<unknown> {
    const id = `r${++this.nextId}`;
    const rec = { t: "req", id, ...request };
    return new Promise((resolve, reject) => {
      const answer = (a: Answer) => (a.ok ? resolve(a.data) : reject(new Error(a.error)));
      this.requests.set(id, { rec, repeat, answer });
      if (this.connection.state === "connected") this.link.send({ rec });
    });
  }

  // ---------------------------------------------------------------- the chat hosts

  /** Attaches to the sessions that need it, and lets the others go. */
  private settle(): void {
    if (this.connection.state !== "connected") return;
    for (const { id } of this.sessions ?? []) {
      const attachment = this.attachments.get(id);
      const needed = id === this.selected || this.outbox.waiting(id).length > 0 || this.requestsTo(id).length > 0;
      if (needed && !attachment && this.running(id) && !this.attachAgain.has(id)) this.attach(id);
      if (!needed && attachment === "live") this.detach(id);
    }
  }

  private running(session: string): boolean {
    return !!this.sessions?.some((s) => s.id === session && s.running);
  }

  private attach(session: string): void {
    this.attachments.set(session, "attaching");
    this.ask({ op: "attach", session }, false).then(
      () => {
        this.attachments.set(session, "greeting");
        this.toHost(session, { t: "hello", v: HOST_VERSION, deltas: true, view: this.view });
      },
      (e: Error) => {
        this.emit({ type: "unreachable", session, error: e.message });
        this.lost(session);
      },
    );
  }

  private detach(session: string): void {
    this.attachments.set(session, "detaching");
    this.failHostRequests(session);
    const done = () => {
      this.attachments.delete(session);
      this.settle();
      if (!this.attachments.has(session)) this.failHostRequests(session); // its host has ended meanwhile
    };
    this.ask({ op: "detach", session }, false).then(done, done);
  }

  /** The host has let the app go, or could not be reached. */
  private lost(session: string): void {
    this.attachments.delete(session);
    this.failHostRequests(session);
    const again = () => {
      this.attachAgain.delete(session);
      this.settle();
    };
    clearTimeout(this.attachAgain.get(session));
    this.attachAgain.set(session, setTimeout(again, ATTACH_AGAIN_MS));
  }

  private toHost(session: string, rec: object): void {
    this.link.send({ session, rec });
  }

  private fromHost(session: string, rec: HostRecord | ({ t: "res"; id: string } & Answer)): void {
    const attachment = this.attachments.get(session);
    if (attachment !== "greeting" && attachment !== "live") return;
    if (rec.t === "res") {
      const request = this.hostRequests.get(rec.id);
      this.hostRequests.delete(rec.id);
      if (!request) {
        this.outbox.answered(rec.id, rec);
        void this.deliver(session); // the next message may have waited for this one
      } else if (rec.ok) request.resolve(rec.data);
      else request.reject(new Error(rec.error));
      this.settle();
      return;
    }
    if (rec.t === "refused") {
      this.attachments.set(session, "refused");
      this.failHostRequests(session);
    }
    this.emit({ type: "host", session, rec });
    if (rec.t !== "welcome") return;
    this.attachments.set(session, "live");
    this.hosts.set(session, hostId(rec.host));
    this.sent.set(session, new Set());
    for (const { rec: request } of this.requestsTo(session)) this.toHost(session, request);
    void this.deliver(session);
    this.settle(); // the person may have selected another session meanwhile
  }

  /**
   * Sends the session's messages in their order, each after its pictures. The host's answer has the message's ID. It
   * answers a message that it has seen without a second look at it.
   */
  private async deliver(session: string): Promise<void> {
    if (this.delivering.has(session)) return;
    this.delivering.add(session);
    while (this.attachments.get(session) === "live") {
      const message = this.nextMessage(session);
      if (!message) break;
      const { id, text, followUp, pictures } = message;
      try {
        const images: string[] = [];
        for (const picture of pictures ?? []) images.push(await this.upload(session, picture));
        // Meanwhile, the connection may have ended, or the person may have discarded the message.
        if (this.attachments.get(session) !== "live" || !this.outbox.messages.includes(message)) continue;
        this.sent.get(session)?.add(id);
        const mode = followUp ? { mode: "followUp" } : {};
        this.toHost(session, { t: "req", id, op: "send", message: id, text, ...mode, images });
      } catch (e) {
        if (!(e instanceof ConnectionLost)) this.outbox.answered(id, { ok: false, error: (e as Error).message });
      }
    }
    this.delivering.delete(session);
    this.settle();
  }

  /** While the host reads the pictures of a message, one behind it could overtake it. So that one waits for the answer. */
  private nextMessage(session: string): Message | undefined {
    const sent = this.sent.get(session);
    for (const message of this.outbox.waiting(session)) {
      if (!sent?.has(message.id)) return message;
      if (message.pictures?.length) return;
    }
  }

  // ---------------------------------------------------------------- pictures

  /**
   * One piece of a picture is on its way at a time, over all sessions, so that the records of a run fit in between. Only
   * the piece of a session that the app has just left can still come beside the next one.
   */
  private async piece<T>(session: string, op: string, args: Record<string, unknown>): Promise<T> {
    const piece = this.lastPiece.then(() => this.hostOp(session, op, args));
    this.lastPiece = piece.catch(() => {});
    return (await piece) as T;
  }

  /** Returns the path that the picture has on the host's machine. */
  private async upload(session: string, picture: Picture): Promise<string> {
    if ("path" in picture) return picture.path;
    const image = picture.file;
    const { bytes: all } = this.outbox.picture(image);
    let offset = 0;
    for (;;) {
      const data = all.toString("base64", offset, offset + PIECE_BYTES);
      const args = { image, bytes: all.length, offset, data };
      const { received, path } = await this.piece<{ received: number; path?: string }>(session, "upload_image", args);
      if (path) return path;
      offset = received;
    }
  }

  /** Fails if the app has not kept the picture, and is not connected to the host that has it. */
  picture(ref: PictureRef): Promise<PictureData> {
    const key = JSON.stringify(ref);
    const known = this.pictures.get(key);
    const data = known ?? this.readPicture(ref);
    this.pictures.delete(key);
    this.pictures.set(key, data);
    if (!known)
      data.then(
        () => this.forgetPictures(),
        () => this.pictures.delete(key),
      );
    return data;
  }

  private async forgetPictures(): Promise<void> {
    let bytes = 0;
    for (const [key, data] of [...this.pictures].reverse()) {
      bytes += (await data.catch(() => null))?.bytes.length ?? 0;
      if (bytes > MAX_KEPT_BYTES) this.pictures.delete(key);
    }
  }

  private async readPicture(ref: PictureRef): Promise<PictureData> {
    if ("file" in ref) return this.outbox.picture(ref.file);
    const which = "item" in ref ? { item: ref.item, index: Number(ref.index) } : { attachment: ref.attachment };
    const parts: Buffer[] = [];
    let offset = 0;
    for (;;) {
      type Piece = { data: string; bytes: number; type: string };
      const piece = await this.piece<Piece>(ref.session, "read_image", { ...which, offset });
      if ("host" in ref && this.hosts.get(ref.session) !== ref.host)
        throw new Error("The host of this picture has ended");
      const part = Buffer.from(piece.data, "base64");
      parts.push(part);
      offset += part.length;
      if (offset >= piece.bytes || !part.length) return { type: piece.type, bytes: Buffer.concat(parts) };
    }
  }

  private requestsTo(session: string): HostRequest[] {
    return [...this.hostRequests.values()].filter((r) => r.session === session);
  }

  private failHostRequests(session?: string): void {
    for (const [id, request] of this.hostRequests) {
      if (session !== undefined && request.session !== session) continue;
      this.hostRequests.delete(id);
      request.reject(new ConnectionLost("The connection to the session ended"));
    }
  }

  private emitMessages(): void {
    this.emit({ type: "messages", messages: this.outbox.messages });
  }

  private setConnection(connection: Connection): void {
    this.connection = connection;
    this.emit({ type: "connection", connection });
  }
}
