import { createHash, randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createServer, type IncomingMessage, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Duplex } from "node:stream";
import { text } from "node:stream/consumers";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { type WebSocket, WebSocketServer } from "ws";
import type { Link } from "../../src/main/link.ts";
import { type NamedMachine, ServerLink } from "../../src/main/server.ts";
import type { AppUpdate, Connection } from "../../src/shared/api.ts";
import { random } from "./random.ts";

const TOKEN = "the-secret-token";

let dir: string;
let fake: FakeServer;
let link: ServerLink;
/** The links to the machines, as the rest of the app opens them from the list. */
let links: Map<string, Link>;
let machines: NamedMachine[];
/** All that the link tells the rest of the app. */
let events: unknown[];
/** Whether the app wants to wake its machines. */
let wakes = false;
/** The commands for an update of the app that the link has told it. */
let appUpdates: (AppUpdate | null)[];
/** The address that the app opened in the browser. */
let opened: URL | null;
/** The hash in each list of plugins that came. */
let hashes: (string | null | undefined)[];

/** Speaks as server/docs/protocol.md says, and sends the app what the test wants. */
class FakeServer {
  version = 1;
  build = "one";
  machines = [{ id: "m1", name: "devbox" }];
  /** An answer to all requests and WebSockets, or to those at one path, in place of the usual one. */
  refusal: { status: number; body: string; headers?: Record<string, string>; only?: string } | null = null;
  requests: { url: string; token: string | undefined }[] = [];
  /** The app's open connections to a machine. */
  toApp: WebSocket[] = [];
  fromApp = "";
  control: WebSocket | undefined;
  /** The hash of the one plugin, whose code is `code of <hash>`. */
  hash = "aa";
  challenge = "";
  private http: Server;

  constructor() {
    this.http = createServer(async (req, res) => {
      this.note(req);
      const answer = (status: number, body: object) => res.writeHead(status).end(JSON.stringify(body));
      const refusal = this.refusalOf(req);
      if (refusal) res.writeHead(refusal.status, refusal.headers).end(refusal.body);
      else if (req.url === `/api/plugins/c1/${this.hash}`) res.end(`code of ${this.hash}`);
      else if (req.url?.startsWith("/api/plugins/"))
        answer(404, { code: "no_plugin", error: "There is no such plugin." });
      else if (req.url === "/login/token") {
        const { code, code_verifier } = JSON.parse(await text(req));
        const challenge = createHash("sha256").update(code_verifier).digest("base64url");
        if (code === "good" && challenge === this.challenge) answer(200, { token: TOKEN });
        else if (code === "odd") answer(200, { token: `${TOKEN}\n` });
        else if (code === "broken") res.end(`{"token": "${TOKEN}`);
        else answer(403, { code: "bad_code", error: "This sign-in has ended." });
      }
    });
    const sockets = new WebSocketServer({ noServer: true });
    this.http.on("upgrade", (req, socket, head) => {
      this.note(req);
      const refusal = this.refusalOf(req);
      if (refusal) {
        const { status, body, headers } = refusal;
        const length = headers?.["X-Endless"] ? 1e9 : Buffer.byteLength(body);
        const lines = Object.entries({ ...headers, "Content-Length": length });
        socket.write(`HTTP/1.1 ${status} No\r\n${lines.map((h) => `${h.join(": ")}\r\n`).join("")}\r\n${body}`);
        return;
      }
      sockets.handleUpgrade(req, socket, head, (ws) => {
        if (req.url === "/api/app/control") {
          ws.send(JSON.stringify({ t: "welcome", v: this.version, version: this.build }));
          this.control = ws;
          this.sendMachines();
          return this.sendPlugins();
        }
        this.toApp.push(ws);
        ws.on("message", (data) => {
          this.fromApp += data;
        });
      });
    });
  }

  sendMachines(): void {
    this.control?.send(JSON.stringify({ t: "machines", machines: this.machines }));
  }

  /** How often the app has tried to reach this machine. */
  tries(machine: string): number {
    return this.requests.filter((r) => r.url === `/api/machines/${machine}/connect`).length;
  }

  sendPlugins(): void {
    this.control?.send(JSON.stringify({ t: "plugins", plugins: [{ id: "c1", hash: this.hash }] }));
  }

  private refusalOf = (req: IncomingMessage) => (this.refusal?.only ?? req.url) === req.url && this.refusal;

  private note(req: IncomingMessage): void {
    this.requests.push({ url: req.url ?? "", token: req.headers.authorization });
  }

  async listen(): Promise<string> {
    await new Promise<void>((r) => this.http.listen(0, "127.0.0.1", r));
    return `http://127.0.0.1:${(this.http.address() as AddressInfo).port}`;
  }

  close(): void {
    for (const ws of this.toApp) ws.terminate();
    this.control?.terminate();
    this.http.closeAllConnections();
    this.http.close();
  }
}

const tokenFile = () => join(dir, "token.json");
const save = (server: string) => writeFileSync(tokenFile(), JSON.stringify({ server, token: TOKEN }));
/** An event about the connection to the server, or to one machine. */
const server = (connection: object) => ({ server: expect.objectContaining(connection) });
const down = (connection: object, machine = "m1") => ({ machine, down: expect.objectContaining(connection) });
const lastOf = (kind: "server" | "down") => events.findLast((e) => kind in (e as object));

function open(server: string): void {
  links = new Map();
  link = new ServerLink(
    {
      server,
      tokenFile: tokenFile(),
      name: "Ada's Mac",
      version: "one",
      openBrowser: async (address) => {
        opened = new URL(address);
        fake.challenge = opened.searchParams.get("code_challenge") ?? "";
      },
    },
    {
      connection: (server: Connection) => events.push({ server }),
      appUpdate: (update) => appUpdates.push(update),
      sessionsChanged: (changed) => events.push({ changed }),
      plugins: (plugins) => hashes.push(plugins[0]?.hash),
      pluginRequests: (requests) => events.push({ requests }),
      projectRequests: (projectRequests) => events.push({ projectRequests }),
      projects: () => {},
      pluginUpdate: (plugin, value) => events.push({ plugin, value }),
      machines: (list) => {
        machines = list;
        for (const { id: machine } of list) {
          if (links.has(machine)) continue;
          const to = link.linkTo(machine, {
            record: (record) => events.push({ machine, record }),
            down: (down, notStarted) => events.push({ machine, down, ...(notStarted && { notStarted }) }),
            wakes: () => wakes,
          });
          links.set(machine, to);
          to.start();
        }
      },
    },
  );
  link.start();
}

/** The browser opens the app with this code. */
const comeBack = (code: string) => link.opened(`hyperspanner://signin?code=${code}`);

let address: string;
beforeEach(async () => {
  dir = mkdtempSync(join(tmpdir(), "hs-server-"));
  fake = new FakeServer();
  events = [];
  wakes = false;
  hashes = [];
  appUpdates = [];
  opened = null;
  address = await fake.listen();
});
afterEach(() => {
  link.stop();
  fake.close();
  // No test may find the token in what the window could get.
  expect(JSON.stringify(events)).not.toContain(TOKEN);
  rmSync(dir, { recursive: true });
});

test("the app signs in with its own verifier, and only a good code ends the waiting", async () => {
  open(address);
  expect(lastOf("server")).toEqual(server({ state: "signed-out", signingIn: false, problem: null }));
  await link.signIn();
  expect(lastOf("server")).toEqual(server({ state: "signed-out", signingIn: true, problem: null }));
  expect(opened?.pathname).toBe("/login");
  expect(Object.fromEntries(opened?.searchParams ?? [])).toEqual({
    name: "Ada's Mac",
    code_challenge: expect.any(String),
  });

  const noCodes = ["", "/app", "--code=good", "hyperspanner:", "hyperspanner://signin", "hyperspanner://signin?code="];
  for (const other of [...noCodes, "hyperspanner://other?code=good", "https://signin/?code=good"])
    await link.opened(other);
  expect(fake.requests).toEqual([]);

  await comeBack("bad");
  expect(lastOf("server")).toEqual(server({ signingIn: true, problem: "This sign-in has ended." }));
  // An error about an answer that is cut off must not quote it.
  for (const code of ["broken", "odd"]) {
    await comeBack(code);
    expect(lastOf("server")).toEqual(
      server({ signingIn: true, problem: expect.stringContaining("does not answer like") }),
    );
  }

  await comeBack("good");
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1));
  expect(statSync(tokenFile()).mode & 0o777).toBe(0o600);
  expect(JSON.parse(readFileSync(tokenFile(), "utf8"))).toEqual({ server: address, token: TOKEN });
  for (const { url } of fake.requests) expect(url).not.toContain(TOKEN);
});

test("a code that comes while the app does not wait for one is used up, and does nothing else", async () => {
  open(address);
  await link.signIn();
  const coming = comeBack("good");
  link.endSignIn();
  await coming;
  const before = events.length;
  fake.requests = [];
  await comeBack("good");
  expect(fake.requests.map((r) => r.url)).toEqual(["/login/token"]);
  expect(events).toHaveLength(before);
  expect(lastOf("server")).toEqual(server({ state: "signed-out", signingIn: false, problem: null }));
  expect(() => statSync(tokenFile())).toThrow();
});

test("the token goes only to the server that gave it out", async () => {
  save("https://other.example");
  open(address);
  expect(lastOf("server")).toEqual(server({ state: "signed-out" }));
  expect(fake.requests).toEqual([]);
});

test.each(["/api/app/control", "/api/machines/m1/connect"])(
  "the token does not follow a redirect of %s",
  async (path) => {
    const other = new FakeServer();
    const location = (await other.listen()) + path;
    fake.refusal = { status: 307, body: "", headers: { Location: location }, only: path };
    save(address);
    open(address);
    const last = () => lastOf(path === "/api/app/control" ? "server" : "down");
    const error = expect.stringContaining("status 307");
    await vi.waitFor(() => expect(last()).toEqual(path === "/api/app/control" ? server({ error }) : down({ error })));
    expect(other.requests).toEqual([]);
    other.close();
  },
);

test.each([
  ["unknown_token", true],
  ["removed", true],
  ["expired", true],
  ["not_allowed", false],
  ["stopping", false],
  ["no_token", false],
])("after the refusal %s, the app asks for a new sign-in: %s", async (code, dead) => {
  fake.refusal = { status: 401, body: JSON.stringify({ code, error: "The reason." }) };
  save(address);
  open(address);
  const state = dead ? { state: "signed-out", problem: "The reason." } : { state: "connecting", error: "The reason." };
  await vi.waitFor(() => expect(lastOf("server")).toEqual(server(state)));
  if (dead) expect(() => statSync(tokenFile())).toThrow();
  else {
    fake.refusal = null;
    await vi.waitFor(() => expect(fake.toApp).toHaveLength(1), 3000);
  }
});

test("each machine has a connection of its own, and the app hears of a new one while it runs", async () => {
  fake.machines = [];
  save(address);
  open(address);
  await vi.waitFor(() => expect(machines).toEqual([]));
  expect(lastOf("server")).toEqual(server({ state: "connected" }));
  const off = JSON.stringify({ code: "not_connected", error: "The machine is not connected." });
  fake.refusal = { status: 503, body: off, only: "/api/machines/m1/connect" };
  fake.machines = [
    { id: "m1", name: "devbox" },
    { id: "m2", name: "second" },
  ];
  fake.sendMachines();
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1));
  await vi.waitFor(() => expect(lastOf("down")).toEqual(down({ error: "The machine is not connected." })));
  expect(events).not.toContainEqual(down({ error: expect.any(String) }, "m2"));
  expect(fake.requests.at(-1)?.token).toBe(`Bearer ${TOKEN}`);
  fake.refusal = null;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(2), 3000);

  // A link that the app has stopped does not come back, and the other one stays.
  links.get("m2")?.stop();
  await vi.waitFor(() => expect(fake.toApp[0]?.readyState).toBe(3));
  await new Promise((r) => setTimeout(r, 1200));
  expect([fake.tries("m2"), fake.toApp.length, fake.toApp[1]?.readyState]).toEqual([1, 2, 1]);
});

test("the machines are reached again after a new sign-in, and not while the app is signed out", async () => {
  save(address);
  open(address);
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1));
  const removed = JSON.stringify({ code: "removed", error: "This app was removed." });
  fake.refusal = { status: 401, body: removed };
  fake.toApp[0]?.close(4001, "removed");
  fake.control?.close(4001, "removed");
  await vi.waitFor(() => expect(lastOf("server")).toEqual(server({ problem: "This app was removed." })), 3000);
  await vi.waitFor(() => expect(lastOf("down")).toEqual(down({ state: "connecting", error: null })));
  fake.refusal = null;
  fake.requests = [];
  await new Promise((r) => setTimeout(r, 1200));
  expect(fake.requests).toEqual([]);
  await link.signIn();
  await comeBack("good");
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(2));
  expect(fake.tries("m1")).toBe(1);
});

test("a refusal that does not end does not hold up the next try", async () => {
  fake.refusal = { status: 503, body: "x".repeat(5000), headers: { "X-Endless": "1" }, only: "/api/app/control" };
  save(address);
  open(address);
  await vi.waitFor(() => expect(lastOf("server")).toEqual(server({ error: expect.stringContaining("status 503") })));
  fake.refusal = null;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1), 3000);
});

test("a server of another version is not used", async () => {
  fake.version = 2;
  save(address);
  open(address);
  await vi.waitFor(() => expect(lastOf("server")).toEqual(server({ state: "wrong-version", version: 2, app: 1 })));
  expect(fake.toApp).toEqual([]);
});

test("the app gets the command for its update while the server has another build", async () => {
  fake.build = "two";
  save(address);
  open(address);
  await vi.waitFor(() =>
    expect(appUpdates).toEqual([{ version: "two", command: `curl -fsSL '${address}/install.sh' | sh` }]),
  );
  link.stop();
  fake.build = "one";
  open(address);
  await vi.waitFor(() => expect(appUpdates.at(-1)).toBeNull());
});

test("a machine whose runner updates itself is no error", async () => {
  save(address);
  open(address);
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1));
  const body = JSON.stringify({ code: "updating", error: "The machine is updating its runner." });
  fake.refusal = { status: 503, body, only: "/api/machines/m1/connect" };
  events = [];
  fake.toApp[0]?.close(1001, "updating");
  const updating = { machine: "m1", down: { state: "updating" } };
  await vi.waitFor(() => expect(events).toEqual([updating, updating]), 3000);
  fake.refusal = null;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(2), 3000);
  fake.toApp[1]?.close(1001, "the other side has ended");
  await vi.waitFor(() => expect(lastOf("down")).toEqual(down({ error: expect.stringContaining("1001") })), 3000);
});

test("only a try that wakes says so, and the app tries again soon while the machine starts", async () => {
  save(address);
  const only = "/api/machines/m1/connect";
  const refuse = (code: string, only: string) => {
    fake.refusal = { status: 503, body: JSON.stringify({ code, error: `It is ${code}.` }), only };
  };
  refuse("asleep", only);
  open(address);
  await vi.waitFor(() => expect(events.filter((e) => JSON.stringify(e).includes("asleep"))).toHaveLength(3), 5000);
  expect(fake.requests.some((r) => r.url.includes("wake"))).toBe(false);
  // The app does not wait for its next try.
  refuse("waking", `${only}?wake=true`);
  wakes = true;
  links.get("m1")?.hurry();
  await vi.waitFor(() => expect(events.at(-1)).toEqual({ machine: "m1", down: { state: "waking" } }), 500);
  const count = () => fake.requests.filter((r) => r.url === `${only}?wake=true`).length;
  await vi.waitFor(() => expect(count()).toBe(4), 4000);
  refuse("not_connected", `${only}?wake=true`);
  const failed = { machine: "m1", down: { state: "connecting", error: "It is not_connected." }, notStarted: true };
  await vi.waitFor(() => expect(events.at(-1)).toEqual(failed), 2000);
  fake.refusal = null;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1), 6000);

  fake.control?.send(JSON.stringify({ t: "sessions_changed", machine: "m1" }));
  await vi.waitFor(() => expect(events.at(-1)).toEqual({ changed: "m1" }));
}, 20_000);

test("records arrive whole, wherever the messages split them", async () => {
  save(address);
  open(address);
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1));
  const below = random(1);
  const sent = Array.from({ length: 300 }, (_, i) => ({ i, text: "grün 🔧 \u2028 ".repeat(below(20)) }));
  const stream = Buffer.from(sent.map((rec) => `${JSON.stringify(rec)}\n`).join(""));
  for (let at = 0; at < stream.length; ) {
    const size = 1 + below(below(2) ? 8 : 2000);
    fake.toApp[0]?.send(stream.subarray(at, at + size));
    at += size;
  }
  await vi.waitFor(() => expect(events.filter((e) => "record" in (e as object))).toHaveLength(sent.length));
  expect(events.slice(-sent.length)).toEqual(sent.map((record) => ({ machine: "m1", record })));
  links.get("m1")?.send({ t: "grün" });
  await vi.waitFor(() => expect(fake.fromApp).toBe('{"t":"grün"}\n'));
});

test("the code of a plugin comes after a failure too, unless the plugin has another build by then", async () => {
  save(address);
  open(address);
  await vi.waitFor(() => expect(hashes).toEqual(["aa"]));
  expect(String(await link.pluginCode("c1", "aa"))).toBe("code of aa");
  expect(fake.requests.at(-1)?.token).toBe(`Bearer ${TOKEN}`);

  // As while the server starts again: the connection ends, and requests fail.
  fake.refusal = { status: 502, body: "no" };
  fake.control?.terminate();
  const late = link.pluginCode("c1", "aa");
  await new Promise((r) => setTimeout(r, 700));
  fake.refusal = null;
  expect(String(await late)).toBe("code of aa");

  fake.refusal = { status: 502, body: "no", only: "/api/plugins/c1/aa" };
  const old = link.pluginCode("c1", "aa");
  fake.hash = "bb";
  fake.sendPlugins();
  await expect(old).rejects.toThrow("has changed");
  expect(hashes.at(-1)).toBe("bb");
  expect(String(await link.pluginCode("c1", "bb"))).toBe("code of bb");
});

test("a connection for SSH waits for its machine, and ends with the sign-in", async () => {
  save(address);
  const path = "/api/machines/m1/ssh?key=ssh-ed25519+AA%2BA&wake=true";
  const refuse = (code: string) => {
    fake.refusal = { status: 503, body: JSON.stringify({ code, error: `It is ${code}.` }), only: path };
  };
  const gone = new AbortController();
  const streams: Duplex[] = [];
  const openSSH = () => link.openSSH("m1", "ssh-ed25519 AA+A", gone.signal, (stream) => streams.push(stream));
  open(address);
  await vi.waitFor(() => expect(lastOf("server")).toEqual(server({ state: "connected" })));
  const tries = () => fake.requests.filter((r) => r.url === path).length;

  refuse("no_connection");
  await expect(openSSH()).rejects.toThrow("It is no_connection.");
  refuse("waking");
  const before = fake.toApp.length;
  const ended = openSSH();
  await vi.waitFor(() => expect(tries()).toBe(3), { timeout: 5000 });
  fake.refusal = null;
  await vi.waitFor(() => expect(streams).toHaveLength(1), { timeout: 5000 });

  // All bytes arrive, also if the reader is slow.
  const sent = randomBytes(3_000_000);
  for (let at = 0; at < sent.length; at += 30_000) fake.toApp[before]?.send(sent.subarray(at, at + 30_000));
  const got: Buffer[] = [];
  const [stream] = streams;
  stream?.on("data", (piece: Buffer) => {
    got.push(piece);
    stream.pause();
    setTimeout(() => stream.resume(), 1);
  });
  await vi.waitFor(() => expect(Buffer.concat(got).equals(sent)).toBe(true), { timeout: 10_000 });
  link.stop();
  await ended;
  await vi.waitFor(() => expect(stream?.readableEnded).toBe(true));
  await expect(openSSH()).rejects.toThrow("The app is not signed in.");

  // The server now speaks another version.
  fake.version = 2;
  link.start();
  await vi.waitFor(() => expect(lastOf("server")).toEqual(server({ state: "wrong-version" })));
  await expect(openSSH()).rejects.toThrow("needs another version of the app");
  fake.version = 1;

  // Nobody waits any more for a machine that still starts.
  link.start();
  refuse("waking");
  const waits = openSSH();
  gone.abort();
  await expect(waits).rejects.toThrow("aborted");
}, 20_000);
