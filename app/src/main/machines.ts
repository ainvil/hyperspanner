import type {
  Api,
  AppEvent,
  ArchivedSession,
  Conversation,
  NewSession,
  SavedList,
  Session,
  SessionOp,
  Setup,
  TerminalInput,
  TerminalPlace,
} from "../shared/api.ts";
import type { PictureRef } from "../shared/pictures.ts";
import { type Archiving, appSessionId, Client, namesMachine, type ServerList, type Shared } from "./client.ts";
import type { Link, LinkEvents } from "./link.ts";
import { Outbox, type PictureData } from "./outbox.ts";
import type { NamedMachine } from "./server.ts";

/** The bytes of the pictures that the app keeps, so that one that the person scrolls back to is there at once. */
const MAX_KEPT_BYTES = 100 * 1024 * 1024;

/**
 * All of the person's machines, with one client for each. The window gets their sessions in one list, and what it asks
 * about a session goes to the client of that session's machine.
 */
export class Machines {
  private linkTo: (machine: string, events: LinkEvents) => Link;
  private emit: (event: AppEvent) => void;
  private shared: Shared;
  /** By the machine's ID, in the order of the server's list. */
  private machines = new Map<
    string,
    { name: string; asks: boolean; web?: string; setup: Setup | null; client: Client }
  >();
  /** Whether the server has sent its list. */
  private known = false;
  /** The pictures read last, by their reference, the newest at the end. */
  private pictures = new Map<string, Promise<PictureData>>();

  /** `server`: the address that gives out the installers. `readList`: reads the server's list of a machine's sessions. */
  constructor(
    outboxFile: string,
    linkTo: (machine: string, events: LinkEvents) => Link,
    emit: (event: AppEvent) => void,
    server: string,
    readList: (machine: string) => Promise<ServerList>,
  ) {
    this.linkTo = linkTo;
    this.emit = emit;
    this.shared = {
      outbox: new Outbox(outboxFile, () => this.emitMessages()),
      selected: null,
      opened: null,
      shownTerminals: new Set(),
      readList,
      server,
      emit,
      connectionChanged: () => this.emitMachines(),
      sessionsChanged: () => this.emitSessions(),
      terminalsChanged: () => this.emitTerminals(),
    };
  }

  get outbox(): Outbox {
    return this.shared.outbox;
  }

  /** Takes up the server's list. */
  update(list: NamedMachine[]): void {
    // Until it had sessions of several machines, the app used the first one, and its messages do not name a machine.
    const [first] = list;
    if (first) this.outbox.renameSessions((id) => (namesMachine(id) ? id : appSessionId(first.id, id)));
    const before = this.machines;
    const added: Client[] = [];
    this.machines = new Map(
      list.map(({ id, name, asks = false, setup = null, web }) => {
        let client = before.get(id)?.client;
        if (!client) {
          client = new Client(id, (events) => this.linkTo(id, events), this.shared);
          added.push(client);
        }
        return [id, { name, asks, setup, web, client }];
      }),
    );
    this.known = true;
    const gone = [...before].filter(([id]) => !this.machines.has(id));
    // The messages to a machine that is gone stay in the outbox, and no other machine gets them.
    for (const [, { client }] of gone) client.stop();
    if (gone.length) {
      this.emitSessions();
      this.emitTerminals();
    }
    this.emitMachines();
    for (const client of added) client.start();
  }

  // ---------------------------------------------------------------- the window

  /**
   * A window that has just loaded knows nothing: it gets the machines, their sessions, the messages, and the snapshot of
   * what it selects.
   */
  windowReady(): void {
    if (this.known) this.emitMachines();
    if (this.clients().some((client) => client.sessions)) this.emitSessions();
    this.emitMessages();
    this.emitTerminals();
    this.shared.selected = null;
    this.shared.shownTerminals.clear();
    for (const client of this.clients()) client.windowReady();
  }

  /** `open`: the person opens it, which wakes its machine. */
  select(session: string | null, open = false): void {
    this.shared.selected = session;
    this.shared.opened = open ? session : null;
    if (session && open) this.find(session)?.personOpens(session);
    for (const client of this.clients()) client.settle();
  }

  /**
   * Where a link leads that the person clicks. One to a port of `localhost` is for the machine of the `terminal`
   * with the link, or else of the session that the window shows, so it leads to the web address there. Throws if the
   * server has no web addresses.
   */
  addressOf(link: string, terminal?: string): string {
    const { hostname, port, pathname, search, hash } = new URL(link);
    const from = terminal ?? this.shared.selected;
    const machine = [...this.machines.values()].find(({ client }) => from !== null && client.owns(from));
    if (!machine || !port || !["localhost", "127.0.0.1", "[::1]"].includes(hostname)) return link;
    if (!machine.web)
      throw new Error(
        `It leads to port ${port} of the machine “${machine.name}”. Your server has no web addresses, with which your browser could reach it.`,
      );
    return machine.web.replace("{port}", port) + pathname + search + hash;
  }

  resync(session: string): void {
    this.find(session)?.resync(session);
  }

  use(session: string): void {
    this.find(session)?.use(session);
  }

  /** The server has a new list of the machine's sessions. */
  sessionsChanged(machine: string): void {
    void this.machines.get(machine)?.client.readList();
  }

  /** The person has the machine start. */
  wake(machine: string): void {
    this.machines.get(machine)?.client.wake();
  }

  /** The person stops the machine. */
  stopWaking(machine: string): void {
    this.machines.get(machine)?.client.stopWaking("You have shut down the machine.");
  }

  async startSession(machine: string, folder: string, file?: string): Promise<string> {
    return this.clientOf(machine).startSession(folder, file);
  }

  async sessionOp(op: SessionOp, session: string): Promise<string[]> {
    return this.need(session).sessionOp(op, session);
  }

  async archive(session: string, lose: boolean): Promise<Archiving> {
    return this.need(session).archive(session, lose);
  }

  async archivedSessions(machine: string): Promise<ArchivedSession[]> {
    return this.clientOf(machine).archivedSessions();
  }

  /** It asks the machine, since the lists of sessions do not have it. */
  async archivedSession(id: string): Promise<ArchivedSession | undefined> {
    return (await this.need(id).archivedSessions()).find((s) => s.id === id);
  }

  async deleteArchived(session: ArchivedSession): Promise<void> {
    await this.need(session.id).deleteArchived(session);
  }

  machineName(machine: string): string {
    return this.machines.get(machine)?.name ?? "";
  }

  async setGuard(session: string, on: boolean): Promise<void> {
    await this.need(session).setGuard(session, on);
  }

  /** The session as the last list has it. */
  session(id: string): Session | undefined {
    return this.find(id)?.sessions?.find((s) => s.id === id);
  }

  async savedSessions(machine: string, query: string, refresh: boolean): Promise<SavedList> {
    return this.clientOf(machine).savedSessions(query, refresh);
  }

  async closeSavedSessions(machine: string): Promise<void> {
    await this.machines.get(machine)?.client.closeSavedSessions();
  }

  async openTerminal(place: TerminalPlace): Promise<string> {
    return ("session" in place ? this.need(place.session) : this.clientOf(place.machine)).openTerminal(place);
  }

  async closeTerminal(terminal: string): Promise<void> {
    await this.find(terminal)?.closeTerminal(terminal);
  }

  /** The window can ask for a terminal before the app knows its machine, as after a start of the app. */
  showTerminal(terminal: string, shows: boolean): void {
    if (shows) this.shared.shownTerminals.add(terminal);
    else this.shared.shownTerminals.delete(terminal);
    this.find(terminal)?.showTerminal(terminal);
  }

  toTerminal(terminal: string, rec: TerminalInput): void {
    this.find(terminal)?.toTerminal(terminal, rec);
  }

  async hostOp(session: string, op: string, args?: Record<string, unknown>): Promise<unknown> {
    return this.need(session).hostOp(session, op, args);
  }

  async pluginStartsSession(plugin: string, session: NewSession): Promise<string> {
    return this.clientOf(session.machine).pluginStartsSession(plugin, session);
  }

  async pluginReadsSession(
    plugin: string,
    session: string,
    options: { before?: string; wake?: boolean },
  ): Promise<Conversation> {
    return this.need(session).pluginReadsSession(plugin, session, options);
  }

  async pluginSendsMessage(plugin: string, session: string, text: string, afterRun: boolean): Promise<void> {
    await this.need(session).pluginSendsMessage(plugin, session, text, afterRun);
  }

  async pluginEndsSession(plugin: string, op: "stop_run" | "archive", session: string): Promise<string[]> {
    return this.need(session).pluginEndsSession(plugin, op, session);
  }

  send(session: string, message: Parameters<Api["send"]>[1]): void {
    this.need(session).send(session, message);
  }

  sendAgain(id: string): void {
    const message = this.outbox.renew(id);
    if (message) void this.find(message.session)?.deliver(message.session);
  }

  discard(id: string): void {
    const message = this.outbox.messages.find((m) => m.id === id);
    this.outbox.remove((m) => m.id === id);
    if (message) void this.find(message.session)?.deliver(message.session);
  }

  private clients(): Client[] {
    return [...this.machines.values()].map(({ client }) => client);
  }

  /** `id`: that of a session or of a terminal. */
  private find(id: string): Client | undefined {
    return this.clients().find((client) => client.owns(id));
  }

  private need(session: string): Client {
    const client = this.find(session);
    if (!client) throw new Error("This session is not on one of your machines.");
    return client;
  }

  private clientOf(machine: string): Client {
    const found = this.machines.get(machine);
    if (!found) throw new Error("This machine is not in your list of machines.");
    return found.client;
  }

  private emitMachines(): void {
    const machines = [...this.machines].map(([id, { name, asks, setup, web = null, client }]) => ({
      id,
      name,
      asks,
      setup,
      web,
      connection: client.connection,
    }));
    this.emit({ type: "machines", machines });
  }

  private emitSessions(): void {
    const made = (s: Session) => Date.parse(s.created ?? "") || 0;
    // Each list is in its order already, and stays in it if the runner does not send the time yet.
    const sessions = this.clients().flatMap((client) => client.sessions ?? []);
    this.emit({ type: "sessions", sessions: sessions.sort((a, b) => made(a) - made(b)) });
  }

  private emitTerminals(): void {
    const known = [...this.machines].flatMap(([id, { client }]) => (client.terminals ? [[id, client.terminals]] : []));
    this.emit({ type: "terminals", terminals: Object.fromEntries(known) });
  }

  private emitMessages(): void {
    this.emit({ type: "messages", messages: this.outbox.messages });
  }

  // ---------------------------------------------------------------- pictures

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

  private async readPicture(ref: PictureRef): Promise<PictureData> {
    return "file" in ref ? this.outbox.picture(ref.file) : this.need(ref.session).readPicture(ref);
  }

  private async forgetPictures(): Promise<void> {
    let bytes = 0;
    for (const [key, data] of [...this.pictures].reverse()) {
      bytes += (await data.catch(() => null))?.bytes.length ?? 0;
      if (bytes > MAX_KEPT_BYTES) this.pictures.delete(key);
    }
  }
}
