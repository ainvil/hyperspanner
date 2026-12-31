import { randomUUID } from "node:crypto";
import { chmodSync, mkdirSync, readdirSync, readFileSync, rmSync } from "node:fs";
import type { Server, Socket } from "node:net";
import { createServer } from "node:net";
import { dirname, join } from "node:path";
import type { Chat, ClientState, Patch, Sink } from "./chat.ts";
import { deltaKind, makeDelta } from "./delta.ts";
import type { ForComposer } from "./editortext.ts";
import { LineFramer, MAX_RECORD_BYTES } from "./framing.ts";
import { pidAlive } from "./registry.ts";
import type { WireItem } from "./timeline.ts";
import { PROTOCOL_VERSION } from "./version.ts";

const HELLO_TIMEOUT_MS = 5000;
const MAX_CLIENT_BUFFER = 64 * 1024 * 1024;

/** The host's version, from its package.json. */
const VERSION: string = JSON.parse(readFileSync(join(import.meta.dirname, "..", "package.json"), "utf8")).version;

/** The longest path that a Unix socket can have, in bytes: macOS takes 103, and Linux 107. */
const MAX_SOCKET_PATH = 103;

/**
 * This host's socket for the chat. Its folder is open to this user only, since whoever connects can run commands as them.
 * Each host has a path of its own, since a host that ends removes its socket: with one path for the chat, it could
 * remove the socket of the chat's next host. Throws if the path is too long for a socket.
 */
export function socketPath(stateDir: string, chat: string): string {
  const path = join(stateDir, "sockets", `${chat}.${process.pid}.sock`);
  const bytes = Buffer.byteLength(path);
  if (bytes <= MAX_SOCKET_PATH) return path;
  throw new Error(
    `the socket's path has ${bytes} bytes, and at most ${MAX_SOCKET_PATH} work: ${path}. Use a shorter --state-dir or --chat`,
  );
}

/** Removes the sockets of the chat's dead hosts: one that was killed left its own. */
function removeDeadSockets(dir: string, chat: string): void {
  for (const name of readdirSync(dir)) {
    const pid = name.startsWith(`${chat}.`) && /^(\d+)\.sock$/.exec(name.slice(chat.length + 1))?.[1];
    if (pid && (Number(pid) === process.pid || !pidAlive(Number(pid)))) rmSync(join(dir, name), { force: true });
  }
}

/** Why the host refuses a client that speaks protocol `v`, or null if it serves the client (protocol.md "Versions"). */
function refusal(v: unknown): string | null {
  if (v === PROTOCOL_VERSION) return null;
  return `This client speaks version ${v} of the chat's protocol, and the chat's host speaks version ${PROTOCOL_VERSION}.`;
}

class Client {
  socket: Socket;
  seq = 0;
  ready = false;
  /** The chat view's own id (hello `view`), the same when it reconnects. A client that isn't a chat view sends none, and gets one for this connection. */
  view: string = randomUUID();
  /** What this client has for its composer, as JSON. */
  private forComposer = "";
  /** The client asked for deltas (hello `deltas: true`). */
  deltas = false;
  /** Streaming items as this client last got them, to diff against. Cleared on every snapshot. */
  private sent = new Map<string, WireItem>();
  constructor(socket: Socket) {
    this.socket = socket;
  }
  snapshot(snap: ReturnType<Chat["snapshotData"]>, forComposer: ForComposer): void {
    this.sent.clear();
    this.forComposer = JSON.stringify(forComposer);
    const state: ClientState = { ...snap.state, ...forComposer };
    this.send({ t: "snapshot", seq: ++this.seq, ...snap, state });
  }
  patch(p: Patch, forComposer: ForComposer): void {
    const json = JSON.stringify(forComposer);
    const state: Partial<ClientState> = json === this.forComposer ? p.state : { ...p.state, ...forComposer };
    this.forComposer = json;
    // What another client has for its composer changed, and nothing else.
    if (!Object.keys(state).length && !p.upsert.length && !p.remove.length) return;
    this.send({
      t: "patch",
      seq: ++this.seq,
      state,
      upsert: this.deltas ? this.asDeltas(p.upsert) : p.upsert,
      remove: p.remove,
    });
    for (const id of p.remove) this.sent.delete(id);
  }
  /** `upsert` for a client that takes deltas: a streaming item it already has goes as what changed. */
  private asDeltas(upsert: WireItem[]): unknown[] {
    return upsert.map((it) => {
      const prev = this.sent.get(it.id);
      if (deltaKind(it)) this.sent.set(it.id, it);
      else this.sent.delete(it.id);
      return prev && prev.kind === it.kind ? makeDelta(prev, it) : it;
    });
  }
  send(rec: Record<string, unknown>): void {
    if (this.socket.destroyed) return;
    const json = JSON.stringify(rec);
    if (Buffer.byteLength(json) > MAX_RECORD_BYTES) {
      this.write({ t: "toast", level: "error", text: "A host record exceeded 8 MiB and was dropped" });
      return;
    }
    // A client that stops reading is cut off rather than buffered without bound.
    if (this.socket.writableLength > MAX_CLIENT_BUFFER) {
      this.socket.destroy();
      return;
    }
    this.socket.write(json + "\n");
  }
  private write(rec: Record<string, unknown>): void {
    this.socket.write(JSON.stringify(rec) + "\n");
  }
}

export class ChatServer implements Sink {
  chat: Chat;
  /** The Unix socket that the host listens on. */
  path: string;
  server: Server;
  clients = new Set<Client>();
  log: (msg: string) => void;
  private host = { pid: process.pid, version: VERSION, startedAt: Math.round(performance.timeOrigin) };

  constructor(chat: Chat, path: string, log: (msg: string) => void) {
    this.chat = chat;
    this.path = path;
    this.log = log;
    this.server = createServer((s) => this.accept(s));
    chat.sinks.push(this);
  }

  async listen(): Promise<void> {
    const dir = dirname(this.path);
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    chmodSync(dir, 0o700); // also if the folder was there already
    removeDeadSockets(dir, this.chat.opts.chat);
    await new Promise<void>((resolve, reject) => {
      this.server.once("error", reject);
      this.server.listen(this.path, () => resolve());
    });
  }

  /** Stops listening, which removes the socket file, and ends every client. One that doesn't close its side in 500 ms is cut, so a shutdown never waits on a client. */
  close(): Promise<void> {
    for (const c of this.clients) c.socket.end();
    const cut = setTimeout(() => {
      for (const c of this.clients) c.socket.destroy();
    }, 500);
    return new Promise<void>((r) => this.server.close(() => r())).then(() => clearTimeout(cut));
  }

  private accept(socket: Socket): void {
    const client = new Client(socket);
    const timer = setTimeout(() => {
      if (!client.ready) socket.destroy();
    }, HELLO_TIMEOUT_MS);
    let refused = false;
    const receive = (json: string): void => {
      if (refused) return;
      let rec: Record<string, unknown>;
      try {
        rec = JSON.parse(json);
      } catch {
        if (!client.ready) socket.destroy();
        return;
      }
      if (!client.ready) {
        if (rec.t !== "hello") {
          socket.destroy();
          return;
        }
        clearTimeout(timer);
        const reason = refusal(rec.v);
        if (reason) {
          refused = true;
          client.send({ t: "refused", v: PROTOCOL_VERSION, reason });
          socket.end();
          return;
        }
        client.ready = true;
        client.deltas = rec.deltas === true;
        if (typeof rec.view === "string" && rec.view) client.view = rec.view;
        // Flush pending changes to the others first: this client starts from the snapshot.
        this.chat.flush();
        this.clients.add(client);
        this.chat.viewConnected(client.view);
        client.send({ t: "welcome", v: PROTOCOL_VERSION, chat: this.chat.opts.chat, host: this.host });
        this.sendSnapshot(client);
        return;
      }
      if (rec.t === "req") void this.request(client, rec);
    };
    const framer = new LineFramer();
    framer.onOversized = (o) => this.log(`dropped an oversized client record (${o.size} bytes)`);
    framer.onLine = receive;
    socket.on("data", (d) => framer.push(d));
    socket.on("error", () => {});
    socket.on("close", () => {
      clearTimeout(timer);
      if (this.clients.delete(client)) this.chat.viewDisconnected(client.view);
    });
  }

  private async request(client: Client, rec: Record<string, unknown>): Promise<void> {
    const id = rec.id;
    const op = String(rec.op ?? "");
    try {
      const data = await this.chat.op(op, rec, client.view);
      // An op's effects reach every client before its result.
      this.chat.flush();
      client.send({ t: "res", id, ok: true, data: data ?? {} });
    } catch (e) {
      this.chat.flush();
      client.send({ t: "res", id, ok: false, error: e instanceof Error ? e.message : String(e) });
    }
  }

  private sendSnapshot(client: Client): void {
    client.snapshot(this.chat.snapshotData(), this.chat.forComposer(client.view));
  }

  // Sink
  patch(p: Patch): void {
    for (const c of this.clients) c.patch(p, this.chat.forComposer(c.view));
  }
  snapshot(): void {
    const snap = this.chat.snapshotData();
    for (const c of this.clients) c.snapshot(snap, this.chat.forComposer(c.view));
  }
  toast(level: "info" | "warning" | "error", text: string): void {
    for (const c of this.clients) c.send({ t: "toast", level, text });
  }
  bye(reason: string): void {
    for (const c of this.clients) {
      c.send({ t: "bye", reason });
      c.socket.end();
    }
  }
}
