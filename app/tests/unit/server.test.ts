import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createServer, type IncomingMessage, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { text } from "node:stream/consumers";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { type WebSocket, WebSocketServer } from "ws";
import { ServerLink } from "../../src/main/server.ts";
import type { AppUpdate } from "../../src/shared/api.ts";
import { random } from "./random.ts";

const TOKEN = "the-secret-token";

let dir: string;
let fake: FakeServer;
let link: ServerLink;
/** All that the link tells the rest of the app. */
let events: unknown[];
/** The commands for an update of the app that the link has told it. */
let appUpdates: (AppUpdate | null)[];
/** The address that the app opened in the browser. */
let opened: URL | null;
/** The hash in each list of mods that came. */
let hashes: (string | null | undefined)[];

/** Speaks as server/docs/protocol.md says, and sends the app what the test wants. */
class FakeServer {
  version = 1;
  build = "one";
  machines = [{ id: "m1" }, { id: "m2" }];
  /** An answer to all requests and WebSockets, or to those at one path, in place of the usual one. */
  refusal: { status: number; body: string; headers?: Record<string, string>; only?: string } | null = null;
  requests: { url: string; token: string | undefined }[] = [];
  /** The app's open connections to a machine. */
  toApp: WebSocket[] = [];
  fromApp = "";
  control: WebSocket | undefined;
  /** The hash of the one mod, whose code is `code of <hash>`. */
  hash = "aa";
  challenge = "";
  private http: Server;

  constructor() {
    this.http = createServer(async (req, res) => {
      this.note(req);
      const answer = (status: number, body: object) => res.writeHead(status).end(JSON.stringify(body));
      const refusal = this.refusalOf(req);
      if (refusal) res.writeHead(refusal.status, refusal.headers).end(refusal.body);
      else if (req.url === "/api/machines") answer(200, { machines: this.machines });
      else if (req.url === `/api/mods/c1/${this.hash}`) res.end(`code of ${this.hash}`);
      else if (req.url?.startsWith("/api/mods/")) answer(404, { code: "no_mod", error: "There is no such mod." });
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
          return this.sendMods();
        }
        this.toApp.push(ws);
        ws.on("message", (data) => {
          this.fromApp += data;
        });
      });
    });
  }

  sendMods(): void {
    this.control?.send(JSON.stringify({ t: "mods", mods: [{ id: "c1", hash: this.hash }] }));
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
const down = (connection: object) => ({ down: expect.objectContaining(connection) });
const lastEvent = () => events.at(-1);

function open(server: string): void {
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
      modsChanged: (mods) => hashes.push(mods[0]?.hash),
    },
    {
      record: (record) => events.push({ record }),
      down: (connection) => events.push({ down: connection }),
      appUpdate: (update) => appUpdates.push(update),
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
  expect(lastEvent()).toEqual(down({ state: "signed-out", signingIn: false, problem: null }));
  await link.signIn();
  expect(lastEvent()).toEqual(down({ state: "signed-out", signingIn: true, problem: null }));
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
  expect(lastEvent()).toEqual(down({ signingIn: true, problem: "This sign-in has ended." }));
  // An error about an answer that is cut off must not quote it.
  for (const code of ["broken", "odd"]) {
    await comeBack(code);
    expect(lastEvent()).toEqual(down({ signingIn: true, problem: expect.stringContaining("does not answer like") }));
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
  expect(lastEvent()).toEqual(down({ state: "signed-out", signingIn: false, problem: null }));
  expect(() => statSync(tokenFile())).toThrow();
});

test("the token goes only to the server that gave it out", async () => {
  save("https://other.example");
  open(address);
  expect(lastEvent()).toEqual(down({ state: "signed-out" }));
  expect(fake.requests).toEqual([]);
});

test.each(["/api/app/control", "/api/machines"])("the token does not follow a redirect of %s", async (path) => {
  const other = new FakeServer();
  const location = (await other.listen()) + path;
  fake.refusal = { status: 307, body: "", headers: { Location: location }, only: path };
  save(address);
  open(address);
  await vi.waitFor(() => expect(lastEvent()).toEqual(down({ error: expect.stringContaining("status 307") })));
  expect(other.requests).toEqual([]);
  other.close();
});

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
  await vi.waitFor(() => expect(lastEvent()).toEqual(down(state)));
  if (dead) expect(() => statSync(tokenFile())).toThrow();
  else {
    fake.refusal = null;
    await vi.waitFor(() => expect(fake.toApp).toHaveLength(1), 3000);
  }
});

test("the app goes to the first machine, and looks again until there is one", async () => {
  const machines = fake.machines;
  fake.machines = [];
  save(address);
  open(address);
  await vi.waitFor(() =>
    expect(lastEvent()).toEqual(down({ error: expect.stringContaining("The server has no machine yet.") })),
  );
  fake.machines = machines;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1), 3000);
  expect(fake.requests.at(-1)).toEqual({ url: "/api/machines/m1/connect", token: `Bearer ${TOKEN}` });
});

test("after its machine was removed, the app does not go on with another one until it opens again", async () => {
  save(address);
  open(address);
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1));
  fake.machines = fake.machines.slice(1);
  fake.toApp[0]?.close(4004);
  await vi.waitFor(() => expect(lastEvent()).toEqual(down({ error: expect.stringContaining("was removed") })), 3000);
  expect(fake.toApp).toHaveLength(1);
  link.stop();
  open(address);
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(2));
  expect(fake.requests.at(-1)?.url).toBe("/api/machines/m2/connect");
});

test("a refusal that does not end does not hold up the next try", async () => {
  fake.refusal = { status: 503, body: "x".repeat(5000), headers: { "X-Endless": "1" }, only: "/api/app/control" };
  save(address);
  open(address);
  await vi.waitFor(() => expect(lastEvent()).toEqual(down({ error: expect.stringContaining("status 503") })));
  fake.refusal = null;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(1), 3000);
});

test("a server of another version is not used", async () => {
  fake.version = 2;
  save(address);
  open(address);
  await vi.waitFor(() =>
    expect(lastEvent()).toEqual(down({ state: "wrong-version", part: "server", version: 2, app: 1 })),
  );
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
  const updating = { down: { state: "updating" } };
  await vi.waitFor(() => expect(events).toEqual([updating, updating]), 3000);
  fake.refusal = null;
  await vi.waitFor(() => expect(fake.toApp).toHaveLength(2), 3000);
  fake.toApp[1]?.close(1001, "the other side has ended");
  await vi.waitFor(() => expect(lastEvent()).toEqual(down({ error: expect.stringContaining("1001") })), 3000);
});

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
  expect(events.slice(-sent.length)).toEqual(sent.map((record) => ({ record })));
  link.send({ t: "grün" });
  await vi.waitFor(() => expect(fake.fromApp).toBe('{"t":"grün"}\n'));
});

test("the code of a mod comes after a failure too, unless the mod has another build by then", async () => {
  save(address);
  open(address);
  await vi.waitFor(() => expect(hashes).toEqual(["aa"]));
  expect(String(await link.modCode("c1", "aa"))).toBe("code of aa");
  expect(fake.requests.at(-1)?.token).toBe(`Bearer ${TOKEN}`);

  // As while the server starts again: the connection ends, and requests fail.
  fake.refusal = { status: 502, body: "no" };
  fake.control?.terminate();
  const late = link.modCode("c1", "aa");
  await new Promise((r) => setTimeout(r, 700));
  fake.refusal = null;
  expect(String(await late)).toBe("code of aa");

  fake.refusal = { status: 502, body: "no", only: "/api/mods/c1/aa" };
  const old = link.modCode("c1", "aa");
  fake.hash = "bb";
  fake.sendMods();
  await expect(old).rejects.toThrow("has changed");
  expect(hashes.at(-1)).toBe("bb");
  expect(String(await link.modCode("c1", "bb"))).toBe("code of bb");
});
