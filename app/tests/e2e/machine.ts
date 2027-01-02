// The machine that the app connects to: a real runner as a systemd user service, with the real chat host and the fake
// pi of the host's tests. Each test has one with a home folder of its own, and never sees the user's sessions.

import { execFile, execFileSync, spawn } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { once } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { connect } from "node:net";
import { tmpdir } from "node:os";
import { basename, dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { setTimeout as wait } from "node:timers/promises";
import { promisify } from "node:util";
import { test as base, type ElectronApplication, _electron as electron, expect, type Page } from "@playwright/test";
import { jsonLines } from "../../../host/tests/json-lines.ts";
import { piSession, text } from "../../../host/tests/pi-session.ts";
import type { BranchChanges } from "../../src/shared/api.ts";
import { startShell } from "./program.ts";
import type { Network } from "./proxy.ts";
import { TestServer } from "./server.ts";

const APP = join(import.meta.dirname, "../..");
const HOST = join(APP, "../host");
/** Outside Electron, its package is the path of the program. */
const electronProgram = createRequire(import.meta.url)("electron") as string;
const runnerProgram = () => join(process.env.PROGRAMS ?? "", "hyperspanner-runner");

/**
 * Ends what does not end with this process: systemd runs the runner and its hosts, and Playwright starts the app in a
 * process group of its own. After a test that ended normally, the app has closed already.
 */
const END_ONCE_INPUT_CLOSES = `cat >/dev/null
pkill -KILL -f -- "--user-data-dir=$3"
systemctl --user stop "$1" "$2"
systemctl --user revert "$2" # the runner has set a limit for it`;

process.env.XDG_RUNTIME_DIR ||= `/run/user/${process.getuid?.()}`;

/** A session on the same machine, as the runner names it. */
const here = (session: string) => ({ machine: "", session });

type JoinAnswer = { machine: { id: string }; token: string };

export class Machine {
  /** Not in Playwright's folder, whose path is too long for a socket. */
  readonly home = mkdtempSync(join(tmpdir(), "hs-"));
  readonly state = join(this.home, "state");
  private unit = `hyperspanner-test-${basename(this.home)}`;
  private processes: { stop(): Promise<unknown> };
  private apps: ElectronApplication[] = [];
  /** The machine's ID on the server, after `join`. */
  id = "";
  /** The folder of the fake backend, if the test's server creates machines. */
  readonly backend = join(this.home, "backend");
  private ended = false;
  private played: Promise<void> = Promise.resolve();
  /** The fixture `server` sets one, and then the test signs in and joins. Otherwise `open` does all of that. */
  server: TestServer | null = null;

  /** `scenario`: what the fake pi does (host/tests/fake-pi/README.md). */
  constructor(scenario: object) {
    mkdirSync(join(this.home, "project"));
    writeFileSync(join(this.home, "scenario.json"), JSON.stringify(scenario));
    writeFileSync(
      join(this.home, ".profile"),
      `export PATH="${dirname(process.execPath)}:$PATH" PI_CODING_AGENT_DIR="$HOME/pi"
export FAKE_PI_SCENARIO="$HOME/scenario.json" FAKE_PI_LOG="$HOME/pi.jsonl"
`,
    );
    const args = [this.unit, this.slice, this.appFolder];
    // A unit that has stopped is gone, and systemctl then fails.
    this.processes = startShell(END_ONCE_INPUT_CLOSES, args, { stderr: "ignore" });
    this.startRunner();
  }

  private startRunner(): void {
    const serve = ["serve", "--state-dir", this.state, "--node", process.execPath];
    const programs = ["--host", join(HOST, "src/main.ts"), "--pi", join(HOST, "tests/fake-pi/fake-pi.mjs")];
    const service = ["--user", "--collect", "--quiet", `--unit=${this.unit}`];
    const env = [`--setenv=HOME=${this.home}`, "--setenv=SHELL=/bin/bash"];
    execFileSync("systemd-run", [...service, ...env, "--", runnerProgram(), ...serve, ...programs]);
  }

  /** Writes a session file as pi does, last changed at `time`, and returns its path. The texts are the person's and pi's in turn. */
  savedSession(name: string, folder: string, time: string, texts: string[], title?: string): string {
    const dir = join(this.home, "pi/sessions", `--${folder.slice(1).replaceAll("/", "-")}--`);
    mkdirSync(dir, { recursive: true });
    const file = join(dir, `${name}.jsonl`);
    const messages = texts.map((t, i) => text(i % 2 ? "assistant" : "user", t));
    piSession(file, folder, time, messages, title);
    return file;
  }

  /** Runs git in a folder of the home folder, as a person without settings. */
  git(folder: string, ...args: string[]): string {
    const person = ["-c", "user.name=a", "-c", "user.email=a@example.com"];
    const env = { ...process.env, HOME: this.home, GIT_CONFIG_NOSYSTEM: "1" };
    return execFileSync("git", ["-C", join(this.home, folder), ...person, ...args], { encoding: "utf8", env }).trim();
  }

  /** Makes the folder `~/project` a repo with one commit, which its remote has too. */
  makeRepo(): void {
    mkdirSync(join(this.home, "remote.git"));
    this.git("remote.git", "init", "--quiet", "--bare", "--initial-branch=main");
    this.git("project", "init", "--quiet", "--initial-branch=main");
    this.git("project", "remote", "add", "origin", join(this.home, "remote.git"));
    this.git("project", "commit", "--quiet", "--allow-empty", "--message=first");
    this.git("project", "push", "--quiet", "origin", "main");
  }

  /** Writes one of the person's scripts for worktrees and archiving, for all of the home folder. */
  writeScript(name: string, text: string): void {
    const folder = join(this.home, ".hyperspanner");
    mkdirSync(folder, { recursive: true });
    writeFileSync(join(folder, name), `#!/bin/sh\nset -eu\n${text}\n`, { mode: 0o700 });
  }

  /** Makes a worktree of `~/project` for the session, as the tool create_worktree does, and returns its path. */
  async makeWorktree(session: string, branch: string): Promise<string> {
    await this.askRunner({ op: "create_worktree", session, repo: "~/project", branch });
    return join(this.home, ".sessions", session, "worktrees/project");
  }

  /** Saves files of the plugin in this folder of `~/plugins`. */
  writePlugin(folder: string, files: Record<string, string>): void {
    const dir = join(this.home, "plugins", folder);
    for (const [name, text] of Object.entries(files)) {
      const file = join(dir, name);
      mkdirSync(dirname(file), { recursive: true });
      writeFileSync(file, text);
    }
  }

  /** Saves the files too, and links the folder without a question to the person. */
  async linkPlugin(folder: string, files: Record<string, string>): Promise<void> {
    this.writePlugin(folder, files);
    const { server } = this;
    if (!server) throw new Error("The machine has no server");
    // The runner may not have connected yet.
    await expect(async () => {
      const place = { machine: this.id, folder: `~/plugins/${folder}` };
      await server.ask(this.token(), "POST", "/api/plugins", place);
    }).toPass();
  }

  /** Pushes a branch with these files of a folder to the person's repo on the server, and says yes to it. */
  async accept(folder: string, files: Record<string, string>): Promise<void> {
    const inRepo = Object.entries(files).map(([name, text]) => [`${folder}/${name}`, text]);
    const commit = await this.pushBranch("change", Object.fromEntries(inRepo));
    const { server } = this;
    if (!server) throw new Error("The machine has no server");
    const { main } = (await server.ask(this.token(), "GET", "/api/repo/changes?branch=change")) as BranchChanges;
    await server.ask(this.token(), "POST", "/api/repo/main", { branch: "change", commit, main });
  }

  /** Commits these files of the person's repo on top of the last ones, pushes them as `docs/plugins.md` says, and returns the commit. */
  async pushBranch(branch: string, files: Record<string, string>): Promise<string> {
    const { address } = JSON.parse(readFileSync(join(this.state, "server.json"), "utf8")) as { address: string };
    const helper = `credential.helper=!'${runnerProgram()}' credential --state-dir '${this.state}'`;
    // Not with `git`, which would hold up the proxy before the server, since that runs in this process.
    const online = (...args: string[]) =>
      promisify(execFile)("git", ["-c", "credential.helper=", "-c", helper, ...args], {
        cwd: this.home,
        env: { ...process.env, HOME: this.home, GIT_CONFIG_NOSYSTEM: "1" },
      });
    if (!existsSync(join(this.home, "repo"))) await online("clone", "--quiet", `${address}/repo.git`, "repo");
    for (const [name, text] of Object.entries(files)) {
      const file = join(this.home, "repo", name);
      mkdirSync(dirname(file), { recursive: true });
      writeFileSync(file, text, { mode: text.startsWith("#!") ? 0o700 : 0o600 });
    }
    this.git("repo", "add", ".");
    this.git("repo", "commit", "--quiet", "--message=A change");
    await online("-C", "repo", "push", "--quiet", "origin", `HEAD:${branch}`);
    return this.git("repo", "rev-parse", "HEAD");
  }

  async removePlugin(folder: string): Promise<void> {
    await this.server?.ask(this.token(), "DELETE", `/api/plugins/${folder}`);
  }

  private get appFolder(): string {
    return join(this.home, "app");
  }

  private get appArgs(): string[] {
    return [APP, "--no-sandbox", "--disable-gpu", `--user-data-dir=${this.appFolder}`];
  }

  /** Opens the app, on the same settings each time. */
  async open(): Promise<Page> {
    if (!this.server) {
      this.server = await TestServer.create();
      const token = await this.server.signInApp();
      mkdirSync(join(this.home, "app"));
      writeFileSync(join(this.home, "app/token.json"), JSON.stringify({ server: this.server.address, token }));
      await this.join();
    }
    const app = await electron.launch({
      args: ["-r", join(import.meta.dirname, "stand-ins.cjs"), ...this.appArgs],
      env: {
        ...(process.env as Record<string, string>),
        HOME: this.home,
        HYPERSPANNER_SERVER: this.server.address,
      },
    });
    this.apps.push(app);
    return app.firstWindow();
  }

  /** The addresses that the app would have opened in the browser. */
  links(): string[] {
    return this.noted("links.jsonl");
  }

  /** The error boxes that the app would have shown. */
  dialogs(): { title: string; text: string }[] {
    return this.noted("dialogs.jsonl");
  }

  /** The questions that the app would have asked in a dialog of the system. */
  questions(): { message: string; detail: string }[] {
    return this.noted("questions.jsonl");
  }

  /** Answers the app's questions from now on with this button. Without an answer, the person says no. */
  answer(button: string): void {
    writeFileSync(join(this.home, "answer"), button);
  }

  /** Puts a text or a PNG on the clipboard, as another program would. */
  async copy(what: string | Buffer): Promise<void> {
    await this.apps.at(-1)?.evaluate(
      async ({ clipboard, ClipboardItem }, { type, data }) => {
        const blob = new Blob([Buffer.from(data, "base64")], { type });
        await clipboard.write([new ClipboardItem({ [type]: blob })]);
      },
      { type: typeof what === "string" ? "text/plain" : "image/png", data: Buffer.from(what).toString("base64") },
    );
  }

  /** The text on the clipboard. */
  async clipboard(): Promise<string> {
    return (await this.apps.at(-1)?.evaluate(({ clipboard }) => clipboard.readText())) ?? "";
  }

  /** How many MiB the processes of the app use together. */
  async appMemory(): Promise<number> {
    const metrics = await this.apps.at(-1)?.evaluate(({ app }) => app.getAppMetrics());
    return (metrics ?? []).reduce((sum, { memory }) => sum + memory.workingSetSize, 0) / 1024;
  }

  /** The key with which the machine's runner connects to the server. */
  key(): string {
    return JSON.parse(readFileSync(join(this.state, "server.json"), "utf8")).key;
  }

  /** The PID of the fake pi that started last. */
  piPid(): number {
    const pid = this.noted<{ type: string; pid: number }>("pi.jsonl").findLast((r) => r.type === "_start")?.pid;
    if (!pid) throw new Error("No pi has started");
    return pid;
  }

  /** What stand-ins.cjs or the fake pi has written to this file. */
  private noted<T>(name: string): T[] {
    return jsonLines(join(this.home, name)) as T[];
  }

  /** Signs the app in, from its button to the last page in the browser. */
  async signIn(page: Page): Promise<void> {
    const before = this.links().length;
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page.getByText("Go on in your browser")).toBeVisible();
    await expect.poll(() => this.links()).toHaveLength(before + 1);
    await this.openInApp((await this.server?.signIn(this.links()[before] ?? "")) ?? "");
    await expect(page.getByText("Go on in your browser")).toBeHidden();
  }

  /** Opens this address in the running app, as Linux does for the browser: with a second start of the program. */
  async openInApp(address: string): Promise<void> {
    expect(address).toMatch(/^hyperspanner:/);
    const env = { ...process.env, HOME: this.home };
    const second = spawn(electronProgram, [...this.appArgs, address], { env, stdio: "ignore" });
    expect(await once(second, "exit")).toEqual([0, null]);
  }

  /** What the app has saved after the sign-in. */
  token(): string {
    return JSON.parse(readFileSync(join(this.home, "app", "token.json"), "utf8")).token;
  }

  /** Adds the machine on the server, and has its runner join. */
  async join(name = "devbox"): Promise<void> {
    if (!this.server) throw new Error("The machine has no server");
    const body = { name };
    const added = (await this.server.ask(this.token(), "POST", "/api/machines", body)) as JoinAnswer;
    this.id = added.machine.id;
    await this.joinWith(added.token);
  }

  /** Adds this machine to the app of `first`, over a network of its own, which it returns. */
  async joinBeside(first: Machine, name: string): Promise<Network> {
    if (!first.server) throw new Error("The first machine has no server");
    const added = (await first.server.ask(first.token(), "POST", "/api/machines", { name })) as JoinAnswer;
    this.id = added.machine.id;
    const { network, address } = await first.server.newNetwork();
    await this.joinWith(added.token, address);
    return network;
  }

  /** Makes a session with an ID that the test chooses. `by`: the session that starts it. */
  async makeSession(id: string, by?: string): Promise<void> {
    await this.askRunner({ op: "start", session: id, folder: "~/project", ...(by && { by: here(by) }) });
  }

  /** Sends a message of the session `by` to another one, as an agent does. */
  async tell(by: string, session: string, text: string, more: { mode?: string; report?: boolean } = {}): Promise<void> {
    const message = randomUUID();
    await this.askRunner({ op: "send_message", session, by: here(by), message, text, report: false, ...more });
  }

  /** Sends a request through the runner's own socket. */
  async askRunner(request: object): Promise<void> {
    const socket = connect(join(this.state, "sockets/runner.sock"));
    const rec = { t: "req", id: "1", ...request };
    socket.write(`${JSON.stringify({ rec })}\n`);
    for await (const line of createInterface({ input: socket })) {
      const answer = JSON.parse(line).rec;
      if (answer.t !== "res") continue;
      if (!answer.ok) throw new Error(answer.error);
      return;
    }
  }

  /** Calls a tool as the agent of this session does, and returns its answer. Fails if the tool does. */
  async callTool(session: string, name: string, args: object): Promise<string> {
    const mcp = spawn(runnerProgram(), ["mcp", "--session", session, "--state-dir", this.state], {
      stdio: ["pipe", "pipe", "ignore"],
    });
    const tell = (message: object) => mcp.stdin.write(`${JSON.stringify({ jsonrpc: "2.0", ...message })}\n`);
    const clientInfo = { name: "test", version: "1" };
    tell({ id: 1, method: "initialize", params: { protocolVersion: "2025-06-18", capabilities: {}, clientInfo } });
    try {
      for await (const line of createInterface({ input: mcp.stdout })) {
        const { id, error, result } = JSON.parse(line);
        if (error) throw new Error(error.message);
        if (id === 1) {
          tell({ method: "notifications/initialized" });
          tell({ id: 2, method: "tools/call", params: { name, arguments: args } });
        } else if (id === 2) {
          const text = result.content[0].text;
          if (result.isError) throw new Error(text);
          return text;
        }
      }
      throw new Error("The runner's MCP server has ended");
    } finally {
      mcp.kill();
    }
  }

  /** Joins the machine that this token is for. An installer would do so too, but it would replace the user's own runner. */
  async joinWith(token: string, server = this.server?.runnerAddress ?? ""): Promise<void> {
    // Not with execFileSync, since the network between the runner and the server is in this process.
    const args = ["join", server, "--state-dir", this.state];
    const command = spawn(runnerProgram(), args, { stdio: ["pipe", "ignore", "inherit"] });
    command.stdin.end(token);
    expect(await once(command, "exit")).toEqual([0, null]);
  }

  stopRunner(): void {
    execFileSync("systemctl", ["--user", "stop", this.unit]);
  }

  /** The slice of this runner's hosts (`slice` in runner/internal/runner/memory.go). */
  private get slice(): string {
    return `hyperspanner-${createHash("sha256").update(this.state).digest("hex").slice(0, 8)}.slice`;
  }

  /** From now on, this is the machine that the fake backend creates: it joins, and runs while the backend says so. */
  playCreated(): void {
    this.played = this.play();
  }

  private async play(): Promise<void> {
    let runs = true;
    for (; !this.ended; await wait(100)) {
      const file = readdirSync(this.backend).find((name) => name.endsWith(".json"));
      if (!file) continue;
      this.id = file.replace(".json", "");
      const should = this.backendState() === "running";
      if (runs && !should) {
        // Not with execFileSync, since the network between the runner and the server is in this process.
        await once(spawn("systemctl", ["--user", "stop", this.unit, this.slice], { stdio: "ignore" }), "exit");
      } else if (!runs && should) this.startRunner();
      runs = should;
      const token = join(this.backend, `${this.id}.token`);
      if (!runs || !existsSync(token)) continue;
      const [, secret = ""] = readFileSync(token, "utf8").split("\n");
      rmSync(token);
      await this.joinWith(secret);
    }
  }

  /** What the fake backend says about the machine that it has created. */
  backendState(): string | undefined {
    const file = join(this.backend, `${this.id}.json`);
    return existsSync(file) ? JSON.parse(readFileSync(file, "utf8")).state : undefined;
  }

  /** How often the server has called this action of the backend. */
  calls(action: string): number {
    const lines = readFileSync(join(this.backend, "calls"), "utf8").split("\n");
    return lines.filter((line) => line.startsWith(`${action} `)).length;
  }

  /** Has a step of the backend go wrong, as the fake backend describes, or none any more. */
  fault(fault: string | null): void {
    const file = join(this.backend, "fault");
    if (fault) writeFileSync(file, fault);
    else rmSync(file, { force: true });
  }

  async quit(): Promise<void> {
    await this.apps.pop()?.close();
  }

  /** The network between the app and the server. */
  get network(): Network {
    if (!this.server) throw new Error("The machine has no server");
    return this.server.toApp;
  }

  /** Makes the app and the hosts speak different versions, or the same again. */
  otherVersion(other: boolean): void {
    this.server?.toRunner.replace(other ? [/("t":"hello","v":)\d/, "$10"] : null);
  }

  /** The messages that pi got. */
  prompts(): string[] {
    return this.promptRecords().map((x) => x.message);
  }

  /** The same with their pictures, and with `streamingBehavior: "steer"` if they steer a run. */
  promptRecords() {
    type Prompt = { message: string; images?: { data: string; mimeType: string }[]; streamingBehavior?: string };
    return this.noted<Prompt & { type: string }>("pi.jsonl").filter((x) => x.type === "prompt");
  }

  /** The ID of the only message in the app's outbox. */
  waitingMessage(): string {
    const file = join(this.home, "app/server/outbox.json");
    return JSON.parse(readFileSync(file, "utf8"))[0].id;
  }

  /** Closes the session, and opens it again as if it had had so many runs without a message of the person. */
  async setRuns(session: string, runs: number): Promise<void> {
    await this.askRunner({ op: "close", session });
    const file = join(this.state, "chats", `${session}.json`);
    writeFileSync(file, JSON.stringify({ ...this.host(session), runsWithoutPerson: runs }));
    await this.askRunner({ op: "open", session });
  }

  /** What the session's host has on disk about itself. */
  host(session: string): { pid: number; phase: string } {
    return JSON.parse(readFileSync(join(this.state, "chats", `${session}.json`), "utf8"));
  }

  /** Kills the session's host, as if it had just taken this message. */
  killHostWith(session: string, message: string): void {
    process.kill(this.host(session).pid, "SIGKILL");
    writeFileSync(join(this.state, "messages", `${session}.jsonl`), `${JSON.stringify({ id: message })}\n`);
  }

  async end(): Promise<void> {
    this.ended = true;
    await this.played.catch(() => {}); // the test has failed for the same reason
    for (const app of this.apps) await app.close();
    await this.server?.end();
    await this.processes.stop();
    rmSync(this.home, { recursive: true, force: true });
  }
}

/**
 * A test that gets `machine`, a function that sets one up, and `server`, which starts one for the machine. With
 * `creates`, that server creates machines with the fake backend.
 */
export const test = base.extend<{
  machine: (scenario: object) => Machine;
  server: (machine: Machine, creates?: "creates") => Promise<TestServer>;
}>({
  // biome-ignore lint/correctness/noEmptyPattern: Playwright reads the names of the fixtures from this pattern
  machine: async ({}, use) => {
    const machines: Machine[] = [];
    await use((scenario) => {
      const machine = new Machine(scenario);
      machines.push(machine);
      return machine;
    });
    for (const machine of machines) await machine.end();
  },
  // biome-ignore lint/correctness/noEmptyPattern: as above
  server: async ({}, use) => {
    await use(async (machine, creates) => {
      if (creates) mkdirSync(machine.backend);
      machine.server = await TestServer.create(creates && machine.backend);
      return machine.server;
    });
  },
});

/** Opens the app, signs it in and has the machine join. */
export async function signedIn(m: Machine): Promise<Page> {
  const page = await m.open();
  await m.signIn(page);
  await m.join();
  await expect(page.getByText("Start a session to chat with pi in a folder.")).toBeVisible();
  return page;
}
