// The machine that the app connects to: a real runner as a systemd user service, with the real chat host and the fake
// pi of the host's tests. Each test has one with a home folder of its own, and never sees the user's sessions.

import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { once } from "node:events";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { basename, dirname, join } from "node:path";
import { test as base, type ElectronApplication, _electron as electron, expect, type Page } from "@playwright/test";
import { piSession, text } from "../../../host/tests/pi-session.ts";
import { TestServer } from "./server.ts";

const APP = join(import.meta.dirname, "../..");
const HOST = join(APP, "../host");
/** Outside Electron, its package is the path of the program. */
const electronProgram = createRequire(import.meta.url)("electron") as string;
const runnerProgram = () => join(process.env.PROGRAMS ?? "", "hyperspanner-runner");

process.env.XDG_RUNTIME_DIR ||= `/run/user/${process.getuid?.()}`;

export class Machine {
  /** Not in Playwright's folder, whose path is too long for a socket. */
  readonly home = mkdtempSync(join(tmpdir(), "hs-"));
  readonly state = join(this.home, "state");
  private unit = `hyperspanner-test-${basename(this.home)}`;
  private apps: ElectronApplication[] = [];
  /** If the test sets one, the app reaches the machine through it, and not with the command in network.ts. */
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

  /** Saves files of the mod in this folder. */
  writeMod(folder: string, files: Record<string, string>): void {
    const dir = join(this.home, ".config/hyperspanner/mods", folder);
    mkdirSync(dir, { recursive: true });
    for (const [name, text] of Object.entries(files)) writeFileSync(join(dir, name), text);
  }

  removeMod(folder: string): void {
    rmSync(join(this.home, ".config/hyperspanner/mods", folder), { recursive: true });
  }

  private get appArgs(): string[] {
    return [APP, "--no-sandbox", "--disable-gpu", `--user-data-dir=${join(this.home, "app")}`];
  }

  /** Opens the app, on the same settings each time. */
  async open(): Promise<Page> {
    const connect = [process.execPath, join(import.meta.dirname, "network.ts"), this.home, runnerProgram()];
    const app = await electron.launch({
      args: ["-r", join(import.meta.dirname, "stand-ins.cjs"), ...this.appArgs],
      env: {
        ...(process.env as Record<string, string>),
        HOME: this.home,
        ...(this.server
          ? { HYPERSPANNER_SERVER: this.server.address }
          : { HYPERSPANNER_CONNECT: `${connect.join(" ")} connect --state-dir ${this.state}` }),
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

  /** The key with which the machine's runner connects to the server. */
  key(): string {
    return JSON.parse(readFileSync(join(this.state, "server.json"), "utf8")).key;
  }

  /** What stand-ins.cjs has written to this file. */
  private noted<T>(name: string): T[] {
    const file = join(this.home, name);
    if (!existsSync(file)) return [];
    const lines = readFileSync(file, "utf8").trim().split("\n");
    return lines.map((line) => JSON.parse(line));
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
  async join(): Promise<void> {
    if (!this.server) throw new Error("The machine has no server");
    const added = await this.server.ask(this.token(), "POST", "/api/machines", { name: "devbox" });
    await this.run(`hyperspanner-runner join ${this.server.runnerAddress}`, (added as { token: string }).token);
  }

  /** Runs a command that joins the machine, as the person would in a shell, and gives it the token. */
  async run(command: string, token: string): Promise<void> {
    // Not with execFileSync, since the network between the runner and the server is in this process.
    const shell = spawn("/bin/sh", ["-c", `exec ${command} --state-dir ${this.state}`], {
      env: { ...process.env, PATH: `${process.env.PROGRAMS}:${process.env.PATH}` },
      stdio: ["pipe", "ignore", "inherit"],
    });
    shell.stdin.end(token);
    expect(await once(shell, "exit")).toEqual([0, null]);
  }

  async quit(): Promise<void> {
    await this.apps.pop()?.close();
  }

  cutNetwork(): void {
    writeFileSync(join(this.home, "down"), "");
  }
  cutNetworkAtAnswer(): void {
    writeFileSync(join(this.home, "cut-at-answer"), "");
  }
  get networkIsDown(): boolean {
    return existsSync(join(this.home, "down"));
  }
  restoreNetwork(): void {
    rmSync(join(this.home, "down"));
  }

  slowNetwork(): void {
    writeFileSync(join(this.home, "slow"), "");
  }

  /** Makes the app and the hosts speak different versions, or the same again. */
  otherVersion(other: boolean): void {
    const file = join(this.home, "other-version");
    if (other) writeFileSync(file, "");
    else rmSync(file);
  }

  /** The messages that pi got. */
  prompts(): string[] {
    return this.promptRecords().map((x) => x.message);
  }

  /** The same with their pictures, and with `streamingBehavior: "steer"` if they steer a run. */
  promptRecords(): { message: string; images?: { data: string; mimeType: string }[]; streamingBehavior?: string }[] {
    return readFileSync(join(this.home, "pi.jsonl"), "utf8")
      .split("\n")
      .filter(Boolean)
      .map((line) => JSON.parse(line))
      .filter((x) => x.type === "prompt");
  }

  /** The ID of the only message in the app's outbox. */
  waitingMessage(): string {
    const file = join(this.home, "app", this.server ? "server" : "", "outbox.json");
    return JSON.parse(readFileSync(file, "utf8"))[0].id;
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
    for (const app of this.apps) await app.close();
    await this.server?.end();
    // The scopes of this runner's hosts (`scope` in runner/internal/runner/host.go).
    const hash = createHash("sha256").update(this.state).digest("hex").slice(0, 8);
    execFileSync("systemctl", ["--user", "stop", this.unit, `hyperspanner-${hash}-*.scope`]);
    rmSync(this.home, { recursive: true, force: true });
  }
}

/** A test that gets `machine`, a function that sets one up, and `server`, which starts one for the machine. */
export const test = base.extend<{
  machine: (scenario: object) => Machine;
  server: (machine: Machine) => Promise<TestServer>;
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
    await use(async (machine) => {
      machine.server = await TestServer.create();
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
