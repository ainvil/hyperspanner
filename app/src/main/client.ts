import { randomUUID } from "node:crypto";
import { MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import { PROTOCOL_VERSION as HOST_VERSION } from "../../../host/src/version.ts";
import type { AppEvent, Connection, HostRecord, Mod, Session, SessionOp } from "../shared/api.ts";
import type { Link, LinkEvents } from "./link.ts";
import { Outbox } from "./outbox.ts";

/** `ProtocolVersion` in runner/internal/runner/client.go. */
export const RUNNER_VERSION = 1;

/** The wait before the app attaches again to a host that let it go. */
const ATTACH_AGAIN_MS = 1000;

/** The host drops a larger record, and room for the rest of the request is needed too. */
const MAX_TEXT_BYTES = MAX_RECORD_BYTES - 1024;

type Answer = { ok: boolean; data?: unknown; error?: string };
type RunnerRecord =
  | { t: "welcome"; v: number }
  | { t: "sessions"; sessions: Session[] }
  | { t: "mods"; mods: Mod[] }
  | ({ t: "res"; id: string } & Answer)
  | { t: "detached"; session: string };
type Request = { rec: object; repeat: boolean; answer: (a: Answer) => void };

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
  private selected: string | null = null;
  private attachments = new Map<string, Attachment>();
  private attachAgain = new Map<string, NodeJS.Timeout>();
  private nextId = 0;
  private requests = new Map<string, Request>();
  private hostRequests = new Map<string, { session: string; answer: (a: Answer) => void }>();

  private install: string;

  /** `install`: the command that installs the newest version of the app and the runner. */
  constructor(
    outboxFile: string,
    connect: (events: LinkEvents) => Link,
    emit: (event: AppEvent) => void,
    install: string,
  ) {
    this.emit = emit;
    this.install = install;
    this.outbox = new Outbox(outboxFile, () => this.emitMessages());
    this.link = connect({ record: (rec) => this.receive(rec), down: (error) => this.down(error) });
    this.link.start();
  }

  // ---------------------------------------------------------------- the window

  /** A window that has just loaded knows nothing: it gets all of the state, and the snapshot of what it selects. */
  windowReady(): void {
    this.emit({ type: "connection", connection: this.connection });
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

  async sessionOp(op: SessionOp, session: string, folder?: string): Promise<void> {
    await this.ask({ op, session, ...(folder === undefined ? {} : { folder }) }, true);
    if (op === "remove") this.outbox.remove((m) => m.session === session);
  }

  hostOp(session: string, op: string, args: Record<string, unknown> = {}): Promise<unknown> {
    if (op === "send") throw new Error("A message goes through the outbox");
    if (this.attachments.get(session) !== "live") throw new Error("This session is not connected");
    const id = `h${++this.nextId}`;
    return new Promise((resolve, reject) => {
      const answer = (a: Answer) => (a.ok ? resolve(a.data) : reject(new Error(a.error)));
      this.hostRequests.set(id, { session, answer });
      this.toHost(session, { ...args, t: "req", id, op });
    });
  }

  send(session: string, text: string): void {
    if (Buffer.byteLength(JSON.stringify(text)) > MAX_TEXT_BYTES) throw new Error("This message is too large to send.");
    const message = this.outbox.add(session, text);
    if (this.attachments.get(session) === "live") this.deliver(session, message);
    else this.settle();
  }

  sendAgain(id: string): void {
    const message = this.outbox.renew(id);
    if (message && this.attachments.get(message.session) === "live") this.deliver(message.session, message);
    else this.settle();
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
          this.setConnection({ state: "wrong-version", runner: rec.v, app: RUNNER_VERSION, install: this.install });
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

  private down(error: string): void {
    this.setConnection({ state: "connecting", error });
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
      const needed = id === this.selected || this.outbox.waiting(id).length > 0;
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
      if (request) request.answer(rec);
      else this.outbox.answered(rec.id, rec);
      this.settle();
      return;
    }
    if (rec.t === "refused") this.attachments.set(session, "refused");
    this.emit({ type: "host", session, rec });
    if (rec.t !== "welcome") return;
    this.attachments.set(session, "live");
    for (const message of this.outbox.waiting(session)) this.deliver(session, message);
    this.settle(); // the person may have selected another session meanwhile
  }

  /** The host's answer has the message's ID. It answers a message that it has seen without a second look at it. */
  private deliver(session: string, { id, text }: { id: string; text: string }): void {
    this.toHost(session, { t: "req", id, op: "send", message: id, text });
  }

  private failHostRequests(session?: string): void {
    for (const [id, request] of this.hostRequests) {
      if (session !== undefined && request.session !== session) continue;
      this.hostRequests.delete(id);
      request.answer({ ok: false, error: "The connection to the session ended" });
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
