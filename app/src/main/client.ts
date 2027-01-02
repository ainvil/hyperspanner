import { randomUUID } from "node:crypto";
import { MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import { PIECE_BYTES } from "../../../host/src/imagelimits.ts";
import type { SessionRef } from "../../../host/src/sender.ts";
import { PROTOCOL_VERSION as HOST_VERSION } from "../../../host/src/version.ts";
import type {
  Api,
  AppEvent,
  ArchivedSession,
  Conversation,
  ConversationItem,
  HostRecord,
  LostWork,
  MachineConnection,
  Message,
  NewSession,
  Picture,
  SavedList,
  Session,
  SessionOp,
  Terminal,
  TerminalInput,
  TerminalPlace,
  TerminalRecord,
} from "../shared/api.ts";
import { hostId, type SessionPictureRef } from "../shared/pictures.ts";
import type { Link, LinkEvents } from "./link.ts";
import type { Outbox, PictureData } from "./outbox.ts";
import { appInstallCommand, runnerInstallCommand } from "./settings.ts";
import { Refused as ServerRefused } from "./socket.ts";

/** `ProtocolVersion` in runner/internal/runner/client.go. */
export const RUNNER_VERSION = 2;

const ASLEEP = "The machine is asleep.";

/** The wait before the app attaches again to a host that let it go. */
const ATTACH_AGAIN_MS = 1000;

/** The wait after the server did not give its list. */
const READ_AGAIN_MS = 5000;

/** The app tells the runner at most this often that the person uses a session, which counts for 90 seconds. */
const USE_MS = 60_000;

/** How much of what the person pastes goes to a terminal in one record. */
const MAX_INPUT = 32 * 1024;

/** The host drops a larger record, and room for the rest of the request is needed too. */
const MAX_TEXT_BYTES = MAX_RECORD_BYTES - 1024;

function checkSize(text: string): void {
  if (Buffer.byteLength(JSON.stringify(text)) > MAX_TEXT_BYTES) throw new Error("This message is too large to send.");
}

/**
 * A session's ID in the app is the ID of its machine, a slash and the runner's ID, which has none. Two machines can have
 * sessions with the same IDs, as after a VM was cloned. The ID of a terminal is made in the same way.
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
type RunnerSession = Omit<Session, "machine" | "startedBy" | "startedByPlugin"> & {
  startedBy?: (SessionRef & { plugin?: string }) | null;
};
type RunnerConversation = Omit<Conversation, "items"> & {
  items: (ConversationItem & { fromSession?: SessionRef })[];
};
type RunnerRecord =
  | { t: "welcome"; v: number }
  | { t: "sessions"; sessions: RunnerSession[] }
  | ({ t: "res"; id: string } & Answer)
  | { t: "terminals"; terminals: Omit<Terminal, "machine">[] }
  | { t: "detached"; session: string; terminal?: undefined }
  | { t: "detached"; terminal: string };
/** As the runner passes it on, with the data in Base64. */
type RunnerTerminalRecord =
  Extract<TerminalRecord, { t: "size" }> | (Omit<Extract<TerminalRecord, { t: "output" }>, "data"> & { data: string });
type Kind = {
  /** A request that gets no answer goes out again on the next connection. */
  repeat: boolean;
  /** The person waits for it, so a machine that sleeps starts for it. */
  wakes: boolean;
  /** It fails once the machine turns out to sleep, and does not wait until something else wakes it. */
  awakeOnly?: boolean;
};
const WAKE: Kind = { repeat: true, wakes: true };
const KEEP: Kind = { repeat: true, wakes: false };
const AWAKE: Kind = { repeat: true, wakes: false, awakeOnly: true };
const ONCE: Kind = { repeat: false, wakes: false };
type Request = Kind & {
  rec: Record<string, unknown>;
  /** The person has given it up, for this reason. It still gets an answer if the connection lasts until then. */
  givenUp?: string;
  answer: (a: Answer) => void;
};
/** The server's list of a machine's sessions (server/docs/protocol.md). */
export type ServerList = { sessions: RunnerSession[]; archived: ArchivedOnRunner[] };
type ArchivedOnRunner = Omit<ArchivedSession, "machine">;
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
  /** The session that the person has just opened. If its machine sleeps, this wakes it, once. */
  opened: string | null;
  /** The terminals that the window shows, of whichever machine. */
  shownTerminals: Set<string>;
  /** Reads the server's list of a machine's sessions. */
  readList(machine: string): Promise<ServerList>;
  /** The address that gives out the installers. */
  server: string;
  emit(event: AppEvent): void;
  /** The client has another `connection`, or other `sessions` or `terminals`. */
  connectionChanged(): void;
  sessionsChanged(): void;
  terminalsChanged(): void;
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
  /** Null until the runner has sent its list, which one from before the terminals never does. */
  terminals: Terminal[] | null = null;
  /** The list has come from the runner, and not only from the server. */
  private fromRunnerOnce = false;
  /** The archived sessions in the server's list, or null if the app has not read one. */
  private archivedOnServer: ArchivedOnRunner[] | null = null;
  /** The app reads the server's list, and has to do so again if it is `"again"`. */
  private reading: boolean | "again" = false;
  private readAgain: NodeJS.Timeout | undefined;
  /** The machine was asleep or started since the last connection. Its hosts have then ended. */
  private slept = false;
  /** The person wants the machine awake, without a session. */
  private wakeWanted = false;
  /** The sessions whose host the app has asked for. */
  private opening = new Map<string, Promise<unknown>>();
  /** Those that could not be opened. Their messages wait for the person, and do not wake the machine each time. */
  private stuck = new Set<string>();
  /** When the app has last said that the person uses a session. */
  private used = new Map<string, number>();
  private attachments = new Map<string, Attachment>();
  private attachAgain = new Map<string, NodeJS.Timeout>();
  /** The same for the terminals. */
  private terminalAttachments = new Map<string, "attaching" | "live" | "detaching">();
  /** Something else in the window shows the terminal now, and needs its output from the beginning. */
  private shownAnew = new Set<string>();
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
  private stopped = false;

  constructor(machine: string, connect: (events: LinkEvents) => Link, shared: Shared) {
    this.machine = machine;
    this.shared = shared;
    this.link = connect({
      record: (rec) => this.receive(rec),
      down: (connection, notStarted) => this.down(connection, notStarted),
      wakes: () => this.wakeWanted || [...this.requests.values()].some((r) => r.wakes),
    });
  }

  start(): void {
    this.link.start();
  }

  /** The machine is gone, and nothing gets an answer from it any more. */
  stop(): void {
    this.stopped = true;
    this.link.stop();
    this.connection = { state: "connecting", error: null };
    this.attachments.clear();
    this.terminalAttachments.clear();
    clearTimeout(this.readAgain);
    for (const timer of this.attachAgain.values()) clearTimeout(timer);
    for (const { answer } of this.requests.values()) answer({ ok: false, error: "The machine was removed." });
    this.requests.clear();
    this.failHostRequests();
  }

  /** `id`: that of a session or of a terminal. */
  owns(id: string): boolean {
    return id.startsWith(`${this.machine}/`);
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

  /** `id`: that of a session or of a terminal. */
  private runnerId(id: string): string {
    return id.slice(this.machine.length + 1);
  }

  // ---------------------------------------------------------------- the window

  /** A window that has just loaded gets the snapshot of what it selects again. */
  windowReady(): void {
    for (const [session, attachment] of this.attachments)
      if (attachment === "refused") this.attachments.delete(session);
      else this.resync(session);
    this.settleTerminals(); // the window shows none yet
  }

  resync(session: string): void {
    if (this.attachments.get(session) === "live") this.detach(session);
  }

  async startSession(folder: string, file?: string): Promise<string> {
    // With an ID of the app's own, a start that goes out twice makes one session.
    const session = appSessionId(this.machine, randomUUID());
    await this.ask({ op: "start", session, folder, file }, WAKE);
    return session;
  }

  async sessionOp(op: SessionOp, session: string): Promise<string[]> {
    const asked = op === "open" ? this.open(session) : this.ask({ op, session }, WAKE);
    const data = (await asked) as { warnings?: string[] } | undefined;
    if (op === "remove") this.shared.outbox.remove((m) => m.session === session);
    return data?.warnings ?? [];
  }

  /**
   * `lose`: the person has just said yes to losing what the last answer named. That yes does not hold for work from
   * later on, so the app only sends it at once. A request that goes out on a later connection is without it, and the
   * runner can refuse again.
   */
  async archive(session: string, lose: boolean): Promise<Archiving> {
    const now = lose && this.connection.state === "connected";
    try {
      return (await this.ask({ op: "archive", session, ...(now && { lose: true }) }, WAKE)) as Archiving;
    } catch (e) {
      const data = e instanceof Refused ? (e.data as Archiving | undefined) : undefined;
      if (!data?.lost) throw e;
      return data;
    }
  }

  /** Deletes an archived session for good. The runner refuses if the session was restored since `archived`. */
  async deleteArchived({ id, archived }: ArchivedSession): Promise<void> {
    await this.ask({ op: "remove", session: id, archived }, WAKE);
    this.shared.outbox.remove((m) => m.session === id);
  }

  async archivedSessions(): Promise<ArchivedSession[]> {
    const sessions =
      this.connection.state !== "connected" && this.archivedOnServer
        ? this.archivedOnServer
        : ((await this.ask({ op: "archived_sessions" }, KEEP)) as { sessions: ArchivedOnRunner[] }).sessions;
    return sessions.map(({ id, folder, title, archived, worktrees }) => ({
      ...{ id: appSessionId(this.machine, id), machine: this.machine },
      ...{ folder, title, archived, worktrees },
    }));
  }

  async setGuard(session: string, on: boolean): Promise<void> {
    await this.ask({ op: "set_guard", session, on }, WAKE);
  }

  savedSessions(query: string, refresh: boolean): Promise<SavedList> {
    return this.ask({ op: "saved_sessions", query, refresh }, KEEP) as Promise<SavedList>;
  }

  async closeSavedSessions(): Promise<void> {
    // Without a connection, the runner has none open.
    if (this.connection.state === "connected") await this.ask({ op: "close_saved_sessions" }, KEEP);
  }

  // For a plugin. With IDs of the app's own, a repeat neither starts a second session nor sends a message twice.

  async pluginStartsSession(plugin: string, { folder, message, title = "", model = "" }: NewSession): Promise<string> {
    checkSize(message);
    const session = appSessionId(this.machine, randomUUID());
    await this.ask({ op: "start_session", session, folder, text: message, title, model, by: { plugin } }, WAKE);
    return session;
  }

  async pluginReadsSession(
    plugin: string,
    session: string,
    { before = "", wake = false }: { before?: string; wake?: boolean },
  ): Promise<Conversation> {
    if (!wake && this.slept) throw new Error(ASLEEP);
    const request = { op: "read_session", session, before, by: { plugin } };
    const answer = (await this.ask(request, wake ? WAKE : AWAKE)) as RunnerConversation;
    const items = answer.items.map(({ fromSession, ...item }) =>
      fromSession ? { ...item, fromSessionId: this.idOf(fromSession) } : item,
    );
    return { ...answer, items };
  }

  async pluginSendsMessage(plugin: string, session: string, text: string, afterRun: boolean): Promise<void> {
    checkSize(text);
    const mode = afterRun ? { mode: "followUp" } : {};
    await this.ask({ op: "send_message", session, message: randomUUID(), text, ...mode, by: { plugin } }, WAKE);
  }

  async pluginEndsSession(plugin: string, op: "stop_run" | "archive", session: string): Promise<string[]> {
    const data = (await this.ask({ op, session, by: { plugin } }, WAKE)) as { warnings?: string[] } | undefined;
    return data?.warnings ?? [];
  }

  hostOp(session: string, op: string, args: Record<string, unknown> = {}): Promise<unknown> {
    if (op === "send") throw new Error("A message goes through the outbox");
    const attachment = this.attachments.get(session);
    // The app attaches to the selected session again, also if it is still letting go of it.
    const waits = session === this.shared.selected && attachment !== undefined && attachment !== "refused";
    const wakes = op === "dialog_answer" && (this.slept || this.opening.has(session));
    if (attachment !== "live" && !waits && !wakes) throw new ConnectionLost("This session is not connected");
    const id = `h${++this.nextId}`;
    const rec = { ...args, t: "req", id, op };
    if (wakes) this.stuck.delete(session);
    return new Promise((resolve, reject) => {
      this.hostRequests.set(id, { session, rec, resolve, reject });
      if (attachment === "live") this.toHost(session, rec);
      else if (wakes) this.reopen();
    });
  }

  send(session: string, message: Parameters<Api["send"]>[1]): void {
    checkSize(message.text);
    this.shared.outbox.add(session, message);
    this.stuck.delete(session);
    if (this.slept) this.reopen();
    void this.deliver(session);
  }

  // ---------------------------------------------------------------- the terminals

  async openTerminal(place: TerminalPlace): Promise<string> {
    const terminal = appSessionId(this.machine, randomUUID()); // see `startSession`
    const where = "session" in place ? { session: place.session } : { folder: place.folder };
    try {
      await this.ask({ op: "open_terminal", terminal, ...where }, WAKE);
    } catch (e) {
      // It says only that it does not find the session.
      if (e instanceof Refused && this.connection.state === "connected" && !this.terminals)
        throw new Error("The runner on this machine has no terminals yet. It gets them with its next update.");
      throw e;
    }
    return terminal;
  }

  async closeTerminal(terminal: string): Promise<void> {
    await this.ask({ op: "close_terminal", terminal }, KEEP);
  }

  /** The window has begun to show the terminal, or has stopped. */
  showTerminal(terminal: string): void {
    if (this.terminalAttachments.has(terminal)) this.shownAnew.add(terminal);
    this.settleTerminals();
  }

  toTerminal(terminal: string, rec: TerminalInput): void {
    if (this.terminalAttachments.get(terminal) !== "live") return;
    const send = (rec: TerminalInput) => this.link.send({ terminal: this.runnerId(terminal), rec });
    if (rec.t !== "input") {
      send(rec);
      return;
    }
    for (let at = 0; at < rec.text.length; ) {
      let end = at + MAX_INPUT;
      if (/[\uD800-\uDBFF]/.test(rec.text[end - 1] ?? "")) end--; // the two halves of a character stay together
      send({ t: "input", text: rec.text.slice(at, end) });
      at = end;
    }
  }

  /** Attaches to the terminals that the window shows, and lets the others go. */
  private settleTerminals(): void {
    if (this.connection.state !== "connected") return;
    for (const terminal of new Set([...(this.terminals ?? []).map((t) => t.id), ...this.terminalAttachments.keys()])) {
      const attachment = this.terminalAttachments.get(terminal);
      const needed = this.shared.shownTerminals.has(terminal) && this.terminals?.some((t) => t.id === terminal);
      if (needed && !attachment && !this.attachAgain.has(terminal)) this.attachTerminal(terminal);
      if (attachment === "live" && (!needed || this.shownAnew.has(terminal))) this.detachTerminal(terminal);
    }
  }

  private attachTerminal(terminal: string): void {
    this.terminalAttachments.set(terminal, "attaching");
    this.shownAnew.delete(terminal);
    this.ask({ op: "attach_terminal", terminal }, ONCE).then(
      () => this.attachedTo(terminal),
      () => this.lostTerminal(terminal), // it has ended, and the next list says so
    );
  }

  private attachedTo(terminal: string): void {
    if (this.terminalAttachments.get(terminal) !== "attaching") return;
    this.terminalAttachments.set(terminal, "live");
    this.settleTerminals(); // the window may show something else by now
  }

  private detachTerminal(terminal: string): void {
    this.terminalAttachments.set(terminal, "detaching");
    const done = () => {
      this.terminalAttachments.delete(terminal);
      this.settleTerminals();
    };
    this.ask({ op: "detach_terminal", terminal }, ONCE).then(done, done);
  }

  private lostTerminal(terminal: string): void {
    this.terminalAttachments.delete(terminal);
    this.attachLater(terminal, () => this.settleTerminals());
  }

  private fromTerminal(terminal: string, rec: RunnerTerminalRecord): void {
    this.attachedTo(terminal); // its first record can come before the runner's answer
    if (this.terminalAttachments.get(terminal) !== "live") return;
    const shown = rec.t === "output" ? { ...rec, data: new Uint8Array(Buffer.from(rec.data, "base64")) } : rec;
    this.shared.emit({ type: "terminal", terminal, rec: shown });
  }

  // ---------------------------------------------------------------- the runner

  private receive(envelope: unknown): void {
    if (typeof envelope !== "object" || envelope === null || !("rec" in envelope)) return;
    const rec = envelope.rec as RunnerRecord;
    // The app keeps the connection to a runner of another version, which ends once that runner has updated itself.
    if (this.connection.state === "wrong-version" && rec.t !== "welcome") return;
    if ("session" in envelope)
      this.fromHost(appSessionId(this.machine, String(envelope.session)), envelope.rec as HostRecord);
    else if ("terminal" in envelope)
      this.fromTerminal(appSessionId(this.machine, String(envelope.terminal)), envelope.rec as RunnerTerminalRecord);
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
        this.wakeWanted = false;
        this.setConnection({ state: "connected" });
        for (const { rec: request } of this.requests.values()) this.link.send({ rec: request });
        return;
      case "sessions":
        this.fromRunnerOnce = true;
        this.takeSessions(rec.sessions);
        if (this.slept) {
          this.slept = false;
          this.reopen();
        }
        if (this.owns(this.shared.opened ?? "")) this.shared.opened = null;
        for (const { session } of this.hostRequests.values())
          if (!this.running(session) && !this.opening.has(session)) this.failHostRequests(session);
        // Another host may speak the app's version.
        for (const [session, attachment] of this.attachments)
          if (attachment === "refused" && !this.running(session)) this.attachments.delete(session);
        this.settle();
        return;
      case "terminals":
        this.terminals = rec.terminals.map(({ id, folder, session, created }) => ({
          ...{ id: appSessionId(this.machine, id), machine: this.machine, folder, created },
          ...(session && { session: appSessionId(this.machine, session) }),
        }));
        this.shared.terminalsChanged();
        this.settleTerminals();
        return;
      case "res": {
        const request = this.requests.get(rec.id);
        this.requests.delete(rec.id);
        request?.answer(rec);
        return;
      }
      case "detached": {
        if (rec.terminal !== undefined) {
          const terminal = appSessionId(this.machine, rec.terminal);
          if (this.terminalAttachments.get(terminal) === "live") this.lostTerminal(terminal);
          return;
        }
        // While the app attaches, this is about the connection before.
        const session = appSessionId(this.machine, rec.session);
        const attachment = this.attachments.get(session);
        // The runner also says so if the machine is about to sleep. An answer of the person then goes out again.
        if (attachment === "greeting" || attachment === "live") this.lost(session, this.running(session));
      }
    }
  }

  private down(connection: MachineConnection, notStarted = false): void {
    const before = this.connection.state;
    const sleeps = connection.state === "asleep" || connection.state === "waking";
    this.setConnection(connection);
    this.attachments.clear();
    this.terminalAttachments.clear();
    if (sleeps) {
      this.slept = true;
      this.endAll();
      if (this.terminals?.length) {
        this.terminals = []; // they have ended with the machine
        this.shared.terminalsChanged();
      }
    }
    if (notStarted && this.slept && connection.state === "connecting")
      this.stopWaking(connection.error ?? "The machine did not start.");
    for (const [id, request] of this.requests)
      if (request.givenUp !== undefined) {
        this.requests.delete(id);
        request.answer({ ok: false, error: request.givenUp });
      } else if (sleeps && request.awakeOnly) {
        this.requests.delete(id);
        request.answer({ ok: false, error: ASLEEP });
      } else if (!request.repeat) this.requests.delete(id);
      else delete request.rec.lose; // see `archive`
    // The runner ends the connection if the machine goes to sleep, which the next try shows.
    this.failHostRequests(undefined, before === "connected" || sleeps);
    if (sleeps) {
      for (const session of this.stuck) this.failHostRequests(session);
      this.reopen();
    }
    if (connection.state === "asleep" && before !== "asleep") void this.readList();
  }

  // ---------------------------------------------------------------- a machine that sleeps

  /** Has the machine start, as the person wants. */
  wake(): void {
    if (this.connection.state === "connected") return;
    this.wakeWanted = true;
    this.link.hurry();
  }

  /** Gives up what would wake the machine, since it did not start, or since the person stops it. */
  stopWaking(why: string): void {
    this.wakeWanted = false;
    for (const { id } of this.sessions ?? []) if (this.waitsFor(id)) this.stuck.add(id);
    for (const [id, request] of this.requests) {
      if (!request.wakes) continue;
      request.wakes = false;
      request.givenUp = why;
      if (this.connection.state === "connected") continue;
      this.requests.delete(id);
      request.answer({ ok: false, error: why });
    }
  }

  /** Whether a message or an answer of the person waits for the session's host. */
  private waitsFor(session: string): boolean {
    return this.shared.outbox.waiting(session).length > 0 || this.requestsTo(session).length > 0;
  }

  /** Nothing runs on a machine that sleeps, whatever its last list says. */
  private endAll(): void {
    if (!this.sessions?.some((s) => s.running)) return;
    this.sessions = this.sessions.map((s) => ({ ...s, running: false }));
    this.shared.sessionsChanged();
  }

  /** The person opens the session, as `Shared.opened` says. Its host may also have ended while the machine slept before. */
  personOpens(session: string): void {
    this.stuck.delete(session);
    if (this.slept) this.reopen();
    else if (this.connection.state === "connected") {
      this.reopen(session);
      if (!this.running(session) || this.attachments.get(session) === "live") this.shared.opened = null;
    }
  }

  /** Starts the hosts that have ended and for which something waits, or that of one session. This wakes the machine. */
  private reopen(only?: string): void {
    const connected = this.connection.state === "connected";
    for (const { id, open, running, title } of this.sessions ?? []) {
      const waits = id === this.shared.opened || this.waitsFor(id);
      if (only !== undefined && id !== only) continue;
      if (!open || !waits || (connected && running) || this.opening.has(id) || this.stuck.has(id)) continue;
      this.open(id).catch((e: Error) => {
        this.stuck.add(id);
        const text = `The session “${title ?? "New session"}” did not open: ${e.message}`;
        const rec = { t: "toast" as const, level: "error" as const, text };
        this.shared.emit({ type: "host", session: id, rec });
      });
    }
  }

  /** Starts the session's host. */
  private open(session: string): Promise<unknown> {
    const asked = this.opening.get(session);
    if (asked) return asked;
    this.stuck.delete(session);
    const answer = this.ask({ op: "open", session }, WAKE).finally(() => {
      this.opening.delete(session);
      if (!this.running(session)) this.failHostRequests(session);
      this.takeOpening();
    });
    this.opening.set(session, answer);
    this.takeOpening();
    return answer;
  }

  private takeSessions(sessions: RunnerSession[]): void {
    this.sessions = sessions.map((s) => ({
      ...s,
      id: appSessionId(this.machine, s.id),
      machine: this.machine,
      startedBy: s.startedBy && !s.startedBy.plugin ? this.idOf(s.startedBy) : null,
      startedByPlugin: s.startedBy?.plugin ?? null,
    }));
    this.takeOpening();
  }

  private takeOpening(): void {
    this.sessions = this.sessions?.map((s) => ({ ...s, opening: this.opening.has(s.id) })) ?? null;
    this.shared.sessionsChanged();
  }

  /** Reads the server's list. While the machine is only cut off, the runner's last one can be newer, and stays. */
  async readList(): Promise<void> {
    if (this.connection.state === "connected") return;
    if (this.reading) {
      this.reading = "again";
      return;
    }
    do {
      this.reading = true;
      const list = await this.shared.readList(this.machine).catch((e: unknown) => {
        // Without a list on the server, its first one is a change that the app hears of. Any other error can pass.
        const none = e instanceof ServerRefused && e.code === "no_sessions";
        clearTimeout(this.readAgain);
        if (!none && !this.stopped) this.readAgain = setTimeout(() => void this.readList(), READ_AGAIN_MS);
      });
      if (!list || this.stopped || (this.connection.state as string) === "connected") continue;
      this.archivedOnServer = list.archived;
      if (this.slept || !this.fromRunnerOnce) this.takeSessions(list.sessions);
      if (this.slept) {
        this.endAll();
        this.reopen();
      }
    } while ((this.reading as string | boolean) === "again");
    this.reading = false;
  }

  /** The person uses the session, so the machine stays awake. */
  use(session: string): void {
    const now = Date.now();
    if (this.connection.state !== "connected" || !this.running(session)) return;
    if (now - (this.used.get(session) ?? Number.NEGATIVE_INFINITY) < USE_MS) return;
    this.used.set(session, now);
    this.ask({ op: "use", session }, ONCE).catch(() => {}); // an older runner does not know it
  }

  private ask(
    request: { op: string; session?: string; terminal?: string } & Record<string, unknown>,
    kind: Kind,
  ): Promise<unknown> {
    const id = `r${++this.nextId}`;
    const { session, terminal } = request;
    const ids = {
      ...(session && { session: this.runnerId(session) }),
      ...(terminal && { terminal: this.runnerId(terminal) }),
    };
    const rec = { t: "req", id, ...request, ...ids };
    return new Promise((resolve, reject) => {
      const answer = (a: Answer) => (a.ok ? resolve(a.data) : reject(new Refused(a)));
      this.requests.set(id, { ...kind, rec, answer });
      if (this.connection.state === "connected") this.link.send({ rec });
      else if (kind.wakes && this.connection.state === "asleep") this.link.hurry();
    });
  }

  // ---------------------------------------------------------------- the chat hosts

  /** Attaches to the sessions that need it, and lets the others go. */
  settle(): void {
    if (this.connection.state !== "connected") return;
    for (const { id } of this.sessions ?? []) {
      const attachment = this.attachments.get(id);
      const needed = id === this.shared.selected || this.waitsFor(id);
      if (needed && !attachment && this.running(id) && !this.attachAgain.has(id)) this.attach(id);
      if (!needed && attachment === "live") this.detach(id);
    }
  }

  private running(session: string): boolean {
    return !!this.sessions?.some((s) => s.id === session && s.running);
  }

  private attach(session: string): void {
    this.attachments.set(session, "attaching");
    this.ask({ op: "attach", session }, ONCE).then(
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
    this.failHostRequests(session, true);
    const done = () => {
      this.attachments.delete(session);
      this.settle();
      if (!this.attachments.has(session)) this.failHostRequests(session); // its host has ended meanwhile
    };
    this.ask({ op: "detach", session }, ONCE).then(done, done);
  }

  /** The host has let the app go, or could not be reached. */
  private lost(session: string, keepAnswers = false): void {
    this.attachments.delete(session);
    this.failHostRequests(session, keepAnswers);
    this.attachLater(session, () => this.settle());
  }

  /** `id`: that of a session or of a terminal. */
  private attachLater(id: string, settle: () => void): void {
    const again = () => {
      this.attachAgain.delete(id);
      settle();
    };
    clearTimeout(this.attachAgain.get(id));
    this.attachAgain.set(id, setTimeout(again, ATTACH_AGAIN_MS));
  }

  private toHost(session: string, rec: object): void {
    this.link.send({ session: this.runnerId(session), rec });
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
    // It is open now, so this click does not wake the machine again once that goes to sleep later.
    if (session === this.shared.opened) this.shared.opened = null;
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

  /** `keepAnswers`: the person's answers to questions wait, and go out once the app is attached again. */
  private failHostRequests(session?: string, keepAnswers = false): void {
    for (const [id, request] of this.hostRequests) {
      if (keepAnswers && request.rec.op === "dialog_answer") continue;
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
