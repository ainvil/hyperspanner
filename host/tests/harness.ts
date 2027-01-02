// Test harness: the real host process, a real client on its socket, fake-pi or real Pi.
// It also loads our Pi extensions with a stand-in for Pi.
import assert from "node:assert/strict";
import type { ChildProcess } from "node:child_process";
import { execFileSync, spawn } from "node:child_process";
import { EventEmitter } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { after, type TestContext } from "node:test";
import { fileURLToPath } from "node:url";
import { ChatClient } from "../src/client.ts";
import { PiProcess } from "../src/providers/pi/rpc.ts";
import { readRegistry } from "../src/registry.ts";
import { jsonLines } from "./json-lines.ts";

export const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");
export const FAKE_PI = join(ROOT, "tests", "fake-pi", "fake-pi.mjs");
export const SCENARIOS = join(ROOT, "tests", "fake-pi", "scenarios");
export const FIXTURES = join(ROOT, "tests", "fixtures");
export const ARTIFACTS = join(ROOT, "tests", "artifacts");
export const HOST_ENTRY = join(ROOT, "src", "main.ts");
/** Pi-chat's extension for Pi in a terminal: it takes the same lock (herdr-chat-lock.ts). */
const LOCK_EXTENSION = join(ROOT, "tests", "herdr-chat-lock.ts");

/** The options of git in tests, which use no setting of the person. */
const GIT_OPTIONS = [
  "-c",
  "user.name=Test",
  "-c",
  "user.email=test@example.com",
  "-c",
  "commit.gpgsign=false",
  "-c",
  "init.defaultBranch=main",
];
export const git = (cwd: string, ...args: string[]) =>
  execFileSync("git", [...GIT_OPTIONS, ...args], { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();

export type HostOptions = {
  name: string;
  scenario?: string | object; // file name in scenarios/ or an inline object
  replay?: string; // fixture file name
  speed?: number;
  session?: string;
  piArgs?: string[];
  pi?: string;
  env?: Record<string, string>;
  dir?: string; // reuse a temp dir (restart on the same state)
  cwd?: string;
  chat?: string;
  runner?: string; // the runner's program
  reopened?: boolean;
};

/**
 * Stands in for the runner of a state folder, which a host with the option `runner` asks for the variables of the
 * script `start`, and for the parts of plugins for the agent. The function `answer` gets the signal that the host has
 * ended the connection. Returns what ends this runner.
 */
export async function fakeRunner(
  stateDir: string,
  answer: (gone: AbortSignal) => object | Promise<object>,
  agentParts: () => object = () => ({ ok: true, data: { parts: [], error: "" } }),
): Promise<() => void> {
  const path = join(stateDir, "sockets", "runner.sock");
  mkdirSync(dirname(path), { recursive: true });
  const sockets = new Set<Socket>();
  const server = createServer((socket) => {
    sockets.add(socket);
    const gone = new AbortController();
    socket.on("close", () => gone.abort());
    socket.on("error", () => {});
    const send = (rec: object) => socket.write(`${JSON.stringify({ rec })}\n`);
    send({ t: "welcome", v: 2 });
    send({ t: "sessions", sessions: [] });
    socket.on("data", async (d) => {
      const { rec } = JSON.parse(String(d));
      if (rec.op === "agent_parts") return send({ t: "res", id: rec.id, ...agentParts() });
      assert.deepEqual(rec, { t: "req", id: "1", op: "run_start", session: "c-test" });
      send({ t: "res", id: rec.id, ...(await answer(gone.signal)) });
    });
  });
  await new Promise<void>((done) => server.listen(path, done));
  server.unref();
  return () => {
    server.close();
    for (const s of sockets) s.destroy();
  };
}

export function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

/** This process's environment without the variables of a chat or a terminal app that the tests may run in. */
function cleanEnv(): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [k, v] of Object.entries(process.env))
    if (v !== undefined && !k.startsWith("HERDR_") && !k.startsWith("PI_CHAT_")) env[k] = v;
  return env;
}

/**
 * The folders that `tempDir()` made for this test file. They are removed when the file's process
 * exits with code 0. A failed test sets the code to 1, and then the folders stay: they hold the
 * state of each host and the commands that it sent to pi, which a look into the failure needs.
 */
const temps: string[] = [];
process.on("exit", (code) => {
  if (code === 0) for (const dir of temps) rmSync(dir, { recursive: true, force: true });
});

/** Makes a folder in the temp directory, named `<prefix>` and six random characters. */
export function tempDir(prefix: string): string {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  temps.push(dir);
  return dir;
}

/**
 * Every host that this test file started. A test that fails before its `finally` leaves one
 * running, and the test run would wait for it forever.
 */
const started: Host[] = [];
after(() => Promise.all(started.map((h) => h.stop())));

export class Host {
  opts: HostOptions;
  dir: string;
  cwd: string;
  stateDir: string;
  chat: string;
  proc!: ChildProcess;
  /** What the host printed. */
  output = "";
  piLog: string;
  clients: ChatClient[] = [];
  client!: ChatClient;
  exitCode: number | null = null;
  exited: Promise<number | null>;
  private exitResolve!: (c: number | null) => void;

  constructor(opts: HostOptions) {
    this.opts = opts;
    this.dir = opts.dir ?? realpathSync(tempDir(`pich-${opts.name}-`));
    this.cwd = opts.cwd ?? join(this.dir, "cwd");
    this.stateDir = join(this.dir, "state");
    this.chat = opts.chat ?? "c-test";
    this.piLog = join(this.dir, "pi-commands.jsonl");
    mkdirSync(this.cwd, { recursive: true });
    this.exited = new Promise((r) => (this.exitResolve = r));
  }

  async start(): Promise<this> {
    this.spawn();
    await this.registered();
    this.client = await this.connect();
    return this;
  }

  /** Starts the host process only (no wait): for tests that start several at once. */
  spawn(): this {
    const env = cleanEnv();
    env.FAKE_PI_LOG = this.piLog;
    env.FAKE_PI_SPEED = String(this.opts.speed ?? 4);
    if (this.opts.scenario) {
      let path: string;
      if (typeof this.opts.scenario === "string") path = join(SCENARIOS, this.opts.scenario);
      else {
        path = join(this.dir, "scenario.json");
        writeFileSync(path, JSON.stringify(this.opts.scenario));
      }
      env.FAKE_PI_SCENARIO = path;
    }
    if (this.opts.replay) env.FAKE_PI_REPLAY = join(FIXTURES, this.opts.replay);
    Object.assign(env, this.opts.env ?? {});
    const args = [
      HOST_ENTRY,
      "serve",
      "--chat",
      this.chat,
      "--cwd",
      this.cwd,
      "--state-dir",
      this.stateDir,
      "--pi",
      this.opts.pi ?? FAKE_PI,
    ];
    if (this.opts.session) args.push("--session", this.opts.session);
    if (this.opts.runner) args.push("--runner", this.opts.runner);
    if (this.opts.reopened) args.push("--reopened");
    const piArgs = this.opts.piArgs ?? ["--session-dir", join(this.dir, "sessions")];
    if (piArgs.length) args.push("--", ...piArgs);
    this.proc = spawn(process.execPath, args, { cwd: this.cwd, env, stdio: ["ignore", "pipe", "pipe"] });
    started.push(this);
    this.proc.stdout!.on("data", (d) => (this.output += d.toString("utf8")));
    this.proc.stderr!.on("data", (d) => (this.output += d.toString("utf8")));
    this.proc.on("exit", (code) => {
      this.exitCode = code;
      this.exitResolve(code);
    });
    return this;
  }

  /** Waits until the registry names this process, with its socket. */
  async registered(timeoutMs = 10_000): Promise<void> {
    const t0 = Date.now();
    for (;;) {
      const reg = readRegistry(this.stateDir, this.chat);
      if (reg?.socket && reg.pid === this.proc.pid) return;
      if (this.exitCode !== null) throw new Error(`host exited early: ${this.output}`);
      if (Date.now() - t0 > timeoutMs) throw new Error(`host did not register: ${this.output}`);
      await sleep(20);
    }
  }

  async connect(o: { deltas?: boolean; view?: string } = {}): Promise<ChatClient> {
    const c = await ChatClient.connect(this.registry!.socket!, 10_000, o);
    this.clients.push(c);
    return c;
  }

  get registry() {
    return readRegistry(this.stateDir, this.chat);
  }

  /** Commands the host sent to fake-pi. */
  piCommands(): any[] {
    return jsonLines(this.piLog);
  }

  /** The fake Pis' starts (`_start`) and exits (`_exit`), in order. They alternate if each Pi exited by itself before the next one started. */
  get piLives(): string[] {
    return this.piCommands()
      .map((x) => x.type)
      .filter((t) => t === "_start" || t === "_exit");
  }

  /** Waits until fake-pi's log has `n` records of this type. */
  async waitPi(type: string, n: number, timeoutMs = 10_000): Promise<void> {
    const t0 = Date.now();
    while (this.piCommands().filter((x) => x.type === type).length < n) {
      if (Date.now() - t0 > timeoutMs)
        throw new Error(
          `fake-pi never logged ${type} ${n}x: ${this.piCommands()
            .map((x) => x.type)
            .join(", ")}`,
        );
      await sleep(20);
    }
  }

  /** Runs `send`, and sends all its requests to the host in one packet. Otherwise, the second one can come 40 ms after the first. */
  atOnce<T>(send: () => T): T {
    this.client.socket.cork();
    try {
      return send();
    } finally {
      this.client.socket.uncork();
    }
  }

  items(kind?: string): any[] {
    return kind ? this.client.items.filter((i) => i.kind === kind) : this.client.items;
  }

  /** Writes the run's artifact (final snapshot, output, commands), then checks every client saw `seq` without gaps. */
  artifact(test: string, extra: Record<string, unknown> = {}): string {
    mkdirSync(ARTIFACTS, { recursive: true });
    const path = join(ARTIFACTS, `${test}.json`);
    writeFileSync(
      path,
      JSON.stringify(
        {
          test,
          state: this.client?.state,
          items: this.client?.items,
          hasOlder: this.client?.hasOlder,
          output: this.output.split("\n"),
          piCommands: this.piCommands().map((c) => c.type),
          records: this.client?.records.length,
          seqErrors: this.client?.seqErrors,
          ...extra,
        },
        null,
        2,
      ),
    );
    for (const c of this.clients) assert.deepEqual(c.seqErrors, [], `${test}: seq continuity`);
    return path;
  }

  /** Waits until the queue's file has `n` messages. */
  async waitKept(n: number): Promise<void> {
    const path = join(this.stateDir, "queue", `${this.chat}.json`);
    const count = () => (existsSync(path) ? JSON.parse(readFileSync(path, "utf8")).messages.length : 0);
    for (const until = Date.now() + 10_000; count() !== n; await sleep(10))
      assert.ok(Date.now() < until, `the queue's file has ${count()} messages`);
  }

  /** Kills the host, and waits until its Pis have ended too: the runner ends them before it starts the chat's next host. */
  async kill(): Promise<void> {
    this.proc.kill("SIGKILL");
    await this.exited;
    const runs = (pid: number) => {
      try {
        return process.kill(pid, 0);
      } catch {
        return false;
      }
    };
    const pis = this.piCommands().flatMap((x) => (x.type === "_start" ? [x.pid as number] : []));
    for (const until = Date.now() + 10_000; pis.some(runs); await sleep(10))
      assert.ok(Date.now() < until, "a Pi goes on without its host");
  }

  async stop(): Promise<void> {
    for (const c of this.clients) if (!c.closed) c.close();
    if (this.exitCode !== null) return;
    this.proc.kill("SIGTERM");
    const late = setTimeout(() => this.proc.kill("SIGKILL"), 5000);
    await this.exited;
    clearTimeout(late);
  }
}

export async function startHost(opts: HostOptions): Promise<Host> {
  return new Host(opts).start();
}

/** Runs `run` on a host with two clients, each a chat view of its own, as when the person has one chat open on two machines. */
export async function twoViews(
  opts: HostOptions,
  run: (h: Host, a: ChatClient, b: ChatClient) => Promise<void>,
): Promise<void> {
  const h = await startHost(opts);
  try {
    const a = await h.connect({ view: "view-a" });
    const b = await h.connect({ view: "view-b" });
    await a.waitFor(idle, 10_000);
    await run(h, a, b);
    assert.deepEqual([...a.seqErrors, ...b.seqErrors], []);
  } finally {
    await h.stop();
  }
}

const terminalPis: PiProcess[] = [];
after(() => {
  for (const pi of terminalPis) pi.killNow();
});

/** The person's own Pi in a terminal: fake-pi stands in for it, driven over RPC. */
export type TerminalPi = {
  pi: PiProcess;
  /** Sends a message and waits for the end of its run. */
  prompt: (message: string) => Promise<void>;
  quit: () => Promise<unknown>;
};

/** Runs `argv` (fake-pi with its arguments), by default with the lock extension, and waits until it has opened its session. */
export async function startTerminalPi(
  at: { dir: string; cwd: string },
  argv: string[],
  opts: { extension?: boolean } = {},
): Promise<TerminalPi> {
  const [command, ...args] = argv;
  if (opts.extension !== false) args.push("-e", LOCK_EXTENSION);
  const pi = new PiProcess({
    command: command!,
    args: ["--mode", "rpc", ...args, "--session-dir", join(at.dir, "sessions")],
    cwd: at.cwd,
    env: { ...cleanEnv(), FAKE_PI_SPEED: "4", FAKE_PI_MODE: "tui" },
  });
  terminalPis.push(pi);
  let settled = () => {};
  pi.onEvent = (rec) => void (rec.type === "agent_settled" && settled());
  await pi.request("get_state");
  return {
    pi,
    prompt: async (message) => {
      const end = new Promise<void>((r) => (settled = r));
      await pi.request("prompt", { message });
      await end;
    },
    quit: () => {
      pi.child.stdin!.end();
      return pi.waitExit();
    },
  };
}

/** The phases that the client saw, in order. */
export const phases = (c: ChatClient): string[] =>
  c.records.map((r) => r.state?.phase).filter((p, i, all) => p && p !== all.slice(0, i).findLast(Boolean));

export const idle = (c: ChatClient) => c.state.phase === "idle";
/** A tool of the run is running. */
export const running = (c: ChatClient) => c.items.some((i) => i.kind === "tool" && i.status === "running");
/** The messages that the host sent to fake-pi. */
export const prompts = (h: Host) =>
  h
    .piCommands()
    .filter((x) => x.type === "prompt")
    .map((x) => x.message);

/** The file of what became of each message. */
export const messageLines = (h: Host): Record<string, any>[] =>
  jsonLines(join(h.stateDir, "messages", `${h.chat}.jsonl`));
/** What the file says became of a message, without the lines for its ID and its answer. */
export const became = (h: Host, id: string) =>
  messageLines(h)
    .filter((l) => l.id === id)
    .flatMap((l) => (l.taken ? ["taken"] : l.question !== undefined ? [`? ${l.question}`] : l.end ? [l.end] : []));
export const ended = (h: Host, id: string) => () => messageLines(h).some((l) => l.id === id && l.end);

export { piSession, text } from "./pi-session.ts";
export { jsonLines };

/** The variables that our Pi extensions read. */
export type ExtensionEnv = {
  HERDR_CHAT_HOST?: string;
  PI_CHAT_ID?: string;
  PI_CHAT_STATE_DIR?: string;
};
type Handler = (event: unknown, ctx: unknown) => unknown;

/**
 * Loads one of our Pi extensions with a stand-in for Pi's ExtensionAPI.
 * Returns the extension's handlers and the stand-in's event bus.
 * The environment stays set until the test ends.
 */
export async function loadExtension(
  t: TestContext,
  file: string,
  env: ExtensionEnv = {},
): Promise<{ handlers: Record<string, Handler>; events: EventEmitter }> {
  for (const k of ["HERDR_CHAT_HOST", "PI_CHAT_ID", "PI_CHAT_STATE_DIR"] as const) {
    const was = process.env[k];
    const set = (v: string | undefined) => void (v === undefined ? delete process.env[k] : (process.env[k] = v));
    set(env[k]);
    t.after(() => set(was));
  }
  const handlers: Record<string, Handler> = {};
  const events = new EventEmitter();
  // A variable path: tsc doesn't resolve the extension's Pi type imports (Pi isn't a dependency here).
  const mod = await import(join(ROOT, "extension", file));
  mod.default({
    on: (name: string, fn: Handler) => (handlers[name] = fn),
    events,
  });
  return { handlers, events };
}

/** Random whole numbers below n, the same ones in each run. */
export function dice(seed: number): (n: number) => number {
  let x = seed * 7919;
  return (n) => (x = (x * 48_271) % 2_147_483_647) % n;
}
