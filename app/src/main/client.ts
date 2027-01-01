import { randomUUID } from "node:crypto";
import { MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import { PIECE_BYTES } from "../../../host/src/imagelimits.ts";
import type { SessionRef } from "../../../host/src/sender.ts";
import { PROTOCOL_VERSION as HOST_VERSION } from "../../../host/src/version.ts";
import type {
  Api,
  AppEvent,
  ArchivedSession,
  HostRecord,
  LostWork,
  MachineConnection,
  Message,
  Picture,
  SavedList,
  Session,
  SessionOp,
} from "../shared/api.ts";
import { hostId, type SessionPictureRef } from "../shared/pictures.ts";
import type { Link, LinkEvents } from "./link.ts";
import type { Outbox, PictureData } from "./outbox.ts";
import { appInstallCommand, runnerInstallCommand } from "./settings.ts";

/** `ProtocolVersion` in runner/internal/runner/client.go. */
export const RUNNER_VERSION = 2;

/** The wait before the app attaches again to a host that let it go. */
const ATTACH_AGAIN_MS = 1000;

/** The host drops a larger record, and room for the rest of the request is needed too. */
const MAX_TEXT_BYTES = MAX_RECORD_BYTES - 1024;

/**
 * A session's ID in the app is the ID of its machine, a slash and the runner's ID, which has none. Two machines can have
 * sessions with the same IDs, as after a VM was cloned.
 */
export const appSessionId = (machine: string, session: string) => `${machine}/${session}`;

/** False for an ID from before the app had sessions of several machines. */
export const namesMachine = (session: string) => session.includes("/");

/** A request got no answer, and can get one on the next connection. */
class ConnectionLost extends Error {}

/** The runner has refused a request. */
class Refused extends Error {
  readonly data: unknown;
  constructor({ error, data }: Answer) {
    super(error);
    this.data = data;
  }
}

/** What became of a request to archive a session. With `lost`, the runner has refused it, since this work would be lost. */
export type Archiving = { warnings: string[]; lost?: LostWork[] };

type Answer = { ok: boolean; data?: unknown; error?: string };
type RunnerSession = Omit<Session, "machine" | "startedBy"> & { startedBy?: SessionRef | null };
type RunnerRecord =
  | { t: "welcome"; v: number }
  | { t: "sessions"; sessions: RunnerSession[] }
  | ({ t: "res"; id: string } & Answer)
  | { t: "detached"; session: string };
type Request = { rec: Record<string, unknown>; repeat: boolean; answer: (a: Answer) => void };
type HostRequest = { session: string; rec: { op: string }; resolve(data: unknown): void; reject(e: Error): void };

/**
 * Where a session's connection to its host stands. The app waits for each answer before it asks for the next change,
 * since the runner works on several requests at once.
 * `refused`: the host speaks another version, and stays so until it has ended.
 */
type Attachment = "attaching" | "greeting" | "live" | "detaching" | "refused";

/** What the clients of all machines share. */
export type Shared = {
  outbox: Outbox;
  /** The session on screen, of whichever machine. */
  selected: string | null;
  /** The address that gives out the installers. */
  server: string;
  emit(event: AppEvent): void;
  /** The client has another `connection`, or other `sessions`. */
  connectionChanged(): void;
  sessionsChanged(): void;
};

/**
 * Speaks with the runner and the chat hosts of one machine (runner/docs/protocol.md, host/docs/protocol.md). It outlives
 * the connection: requests that can be repeated and messages without an answer go out again on the next one.
 * Only what goes to the machine and comes from it has the runner's IDs. All else here has those of `appSessionId`.
 */
export class Client {
  private machine: string;
  private link: Link;
  private shared: Shared;
  /** Under this name, a host knows the app again after a reconnect. */
  private view = randomUUID();

  connection: MachineConnection = { state: "connecting", error: null };
  /** Null until the runner has sent its list. */
  sessions: Session[] | null = null;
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

  constructor(machine: string, connect: (events: LinkEvents) => Link, shared: Shared) {
    this.machine = machine;
    this.shared = shared;
    this.link = connect({
      record: (rec) => this.receive(rec),
      down: (connection) => this.down(connection),
    });
  }

  start(): void {
    this.link.start();
  }

  /** The machine is gone, and nothing gets an answer from it any more. */
  stop(): void {
    this.link.stop();
    this.connection = { state: "connecting", error: null };
    this.attachments.clear();
    for (const timer of this.attachAgain.values()) clearTimeout(timer);
    for (const { answer } of this.requests.values()) answer({ ok: false, error: "The machine was removed." });
    this.requests.clear();
    this.failHostRequests();
  }

  owns(session: string): boolean {
    return session.startsWith(`${this.machine}/`);
  }

  /** The ID in the app of a session that this machine names. An empty `machine` is this one. */
  private idOf({ machine, session }: SessionRef): string {
    return appSessionId(machine || this.machine, session);
  }

  /** Gives the sessions that a host's items name their IDs in the app. */
  private nameSessions(items: Record<string, unknown>[]): void {
    for (const item of items)
      for (const [of, key] of [
        [item, "fromSession"],
        [item.detail, "session"],
      ] as [Record<string, unknown> | undefined, string][])
        if (of?.[key]) of[key] = this.idOf(of[key] as SessionRef);
  }

  private runnerSessionId(session: string): string {
    return session.slice(this.machine.length + 1);
  }

  // ---------------------------------------------------------------- the window

  /** A window that has just loaded gets the snapshot of what it selects again. */
  windowReady(): void {
    for (const [session, attachment] of this.attachments)
      if (attachment === "refused") this.attachments.delete(session);
      else this.resync(session);
  }

  resync(session: string): void {
    if (this.attachments.get(session) === "live") this.detach(session);
  }

  async startSession(folder: string, file?: string): Promise<string> {
    // With an ID of the app's own, a start that goes out twice makes one session.
    const session = appSessionId(this.machine, randomUUID());
    await this.ask({ op: "start", session, folder, file }, true);
    return session;
  }

  async sessionOp(op: SessionOp, session: string): Promise<string[]> {
    const data = (await this.ask({ op, session }, true)) as { warnings?: string[] } | undefined;
    if (op === "remove") this.shared.outbox.remove((m) => m.session === session);
    return data?.warnings ?? [];
  }

  /**
   * `lose`: the person has just said yes to losing what the last answer named. That yes does not hold for work from
   * later on, so the app only sends it at once. A request that goes out on a later connection is without it, and the
   * runner can refuse again.
   */
  async archive(session: string, lose: boolean): Promise<Archiving> {
    try {
      return (await this.ask({ op: "archive", session, ...(lose && this.loseNow()) }, true)) as Archiving;
    } catch (e) {
      const data = e instanceof Refused ? (e.data as Archiving | undefined) : undefined;
      if (!data?.lost) throw e;
      return data;
    }
  }

  /** Deletes an archived session for good, to which the person has just said yes, as for `archive`. */
  async deleteArchived(session: string): Promise<void> {
    await this.ask({ op: "remove", session, ...this.loseNow() }, true);
    this.shared.outbox.remove((m) => m.session === session);
  }

  private loseNow(): { lose?: true } {
    return this.connection.state === "connected" ? { lose: true } : {};
  }

  async archivedSessions(): Promise<ArchivedSession[]> {
    const { sessions } = (await this.ask({ op: "archived_sessions" }, true)) as { sessions: ArchivedSession[] };
    return sessions.map(({ id, folder, title, archived, worktrees }) => ({
      ...{ id: appSessionId(this.machine, id), machine: this.machine },
      ...{ folder, title, archived, worktrees },
    }));
  }

  async setGuard(session: string, on: boolean): Promise<void> {
    await this.ask({ op: "set_guard", session, on }, true);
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
    const waits = session === this.shared.selected && attachment !== undefined && attachment !== "refused";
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
    this.shared.outbox.add(session, message);
    void this.deliver(session);
  }

  // ---------------------------------------------------------------- the runner

  private receive(envelope: unknown): void {
    if (typeof envelope !== "object" || envelope === null || !("rec" in envelope)) return;
    const rec = envelope.rec as RunnerRecord;
    // The app keeps the connection to a runner of another version, which ends once that runner has updated itself.
    if (this.connection.state === "wrong-version" && rec.t !== "welcome") return;
    if ("session" in envelope)
      this.fromHost(appSessionId(this.machine, String(envelope.session)), envelope.rec as HostRecord);
    else this.fromRunner(rec);
  }

  private fromRunner(rec: RunnerRecord): void {
    switch (rec.t) {
      case "welcome":
        if (rec.v !== RUNNER_VERSION) {
          this.setConnection({
            state: "wrong-version",
            version: rec.v,
            app: RUNNER_VERSION,
            appInstallCommand: appInstallCommand(this.shared.server),
            runnerInstallCommand: runnerInstallCommand(this.shared.server),
          });
          return;
        }
        this.setConnection({ state: "connected" });
        for (const { rec: request } of this.requests.values()) this.link.send({ rec: request });
        return;
      case "sessions":
        this.sessions = rec.sessions.map((s) => ({
          ...s,
          id: appSessionId(this.machine, s.id),
          machine: this.machine,
          startedBy: s.startedBy && this.idOf(s.startedBy),
        }));
        this.shared.sessionsChanged();
        // Another host may speak the app's version.
        for (const [session, attachment] of this.attachments)
          if (attachment === "refused" && !this.running(session)) this.attachments.delete(session);
        this.settle();
        return;
      case "res": {
        const request = this.requests.get(rec.id);
        this.requests.delete(rec.id);
        request?.answer(rec);
        return;
      }
      case "detached": {
        // While the app attaches, this is about the connection before.
        const session = appSessionId(this.machine, rec.session);
        const attachment = this.attachments.get(session);
        if (attachment === "greeting" || attachment === "live") this.lost(session);
      }
    }
  }

  private down(connection: MachineConnection): void {
    this.setConnection(connection);
    this.attachments.clear();
    for (const [id, request] of this.requests)
      if (!request.repeat) this.requests.delete(id);
      else delete request.rec.lose; // see `archive`
    this.failHostRequests();
  }

  /** `repeat`: a request that gets no answer goes out again on the next connection. */
  private ask(request: { op: string; session?: string } & Record<string, unknown>, repeat: boolean): Promise<unknown> {
    const id = `r${++this.nextId}`;
    const { session } = request;
    const rec = { t: "req", id, ...request, ...(session && { session: this.runnerSessionId(session) }) };
    return new Promise((resolve, reject) => {
      const answer = (a: Answer) => (a.ok ? resolve(a.data) : reject(new Refused(a)));
      this.requests.set(id, { rec, repeat, answer });
      if (this.connection.state === "connected") this.link.send({ rec });
    });
  }

  // ---------------------------------------------------------------- the chat hosts

  /** Attaches to the sessions that need it, and lets the others go. */
  settle(): void {
    if (this.connection.state !== "connected") return;
    for (const { id } of this.sessions ?? []) {
      const attachment = this.attachments.get(id);
      const needed =
        id === this.shared.selected || this.shared.outbox.waiting(id).length > 0 || this.requestsTo(id).length > 0;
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
        this.shared.emit({ type: "unreachable", session, error: e.message });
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
    this.link.send({ session: this.runnerSessionId(session), rec });
  }

  private fromHost(session: string, rec: HostRecord | ({ t: "res"; id: string } & Answer)): void {
    const attachment = this.attachments.get(session);
    if (attachment !== "greeting" && attachment !== "live") return;
    if (rec.t === "res") {
      const request = this.hostRequests.get(rec.id);
      this.hostRequests.delete(rec.id);
      if (!request) {
        this.shared.outbox.answered(rec.id, rec);
        void this.deliver(session); // the next message may have waited for this one
      } else if (rec.ok) {
        if (request.rec.op === "history") this.nameSessions((rec.data as { items: Record<string, unknown>[] }).items);
        request.resolve(rec.data);
      } else request.reject(new Error(rec.error));
      this.settle();
      return;
    }
    if (rec.t === "refused") {
      this.attachments.set(session, "refused");
      this.failHostRequests(session);
    }
    // The other program that has the session open can be another of the machine's sessions.
    const conflict = rec.t === "snapshot" || rec.t === "patch" ? rec.state.conflict : null;
    if (conflict?.chat) conflict.chat = appSessionId(this.machine, conflict.chat);
    if (rec.t === "snapshot") this.nameSessions(rec.items);
    if (rec.t === "patch") this.nameSessions(rec.upsert);
    this.shared.emit({ type: "host", session, rec });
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
   * answers a message that it has seen without a second look at it. Then the app lets go of the session if nothing needs it.
   */
  async deliver(session: string): Promise<void> {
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
        if (this.attachments.get(session) !== "live" || !this.shared.outbox.messages.includes(message)) continue;
        this.sent.get(session)?.add(id);
        const mode = followUp ? { mode: "followUp" } : {};
        this.toHost(session, { t: "req", id, op: "send", message: id, text, ...mode, images });
      } catch (e) {
        if (!(e instanceof ConnectionLost)) this.shared.outbox.answered(id, { ok: false, error: (e as Error).message });
      }
    }
    this.delivering.delete(session);
    this.settle();
  }

  /** While the host reads the pictures of a message, one behind it could overtake it. So that one waits for the answer. */
  private nextMessage(session: string): Message | undefined {
    const sent = this.sent.get(session);
    for (const message of this.shared.outbox.waiting(session)) {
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
    const { bytes: all } = this.shared.outbox.picture(image);
    let offset = 0;
    for (;;) {
      const data = all.toString("base64", offset, offset + PIECE_BYTES);
      const args = { image, bytes: all.length, offset, data };
      const { received, path } = await this.piece<{ received: number; path?: string }>(session, "upload_image", args);
      if (path) return path;
      offset = received;
    }
  }

  /** Fails if the app is not connected to the host that has the picture. */
  async readPicture(ref: SessionPictureRef): Promise<PictureData> {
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

  private setConnection(connection: MachineConnection): void {
    this.connection = connection;
    this.shared.connectionChanged();
  }
}
