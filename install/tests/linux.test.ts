// Installs the runner and the chat host on machines that are containers, with the command that the app shows, from a
// real server. So the test never touches the services and sessions of whoever runs it. It needs Docker and Go.
//
// A container has no network at all, and so no open port. It reaches the server only through a Unix socket.

import assert from "node:assert/strict";
import { execFile, execFileSync, spawn, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, join } from "node:path";
import { after, before, test } from "node:test";
import { isDeepStrictEqual, promisify } from "node:util";
import { appSessionId } from "../../app/src/main/client.ts";
import type { Link } from "../../app/src/main/link.ts";
import { Machines } from "../../app/src/main/machines.ts";
import { management } from "../../app/src/main/management.ts";
import { ServerLink } from "../../app/src/main/server.ts";
import { runnerInstallCommand } from "../../app/src/main/settings.ts";
import type { AppEvent } from "../../app/src/shared/api.ts";
import { startProgram } from "../../app/tests/e2e/program.ts";
import { TestServer } from "../../app/tests/e2e/server.ts";
import setUpServers from "../../app/tests/e2e/setup.ts";
import { PROTOCOL_VERSION } from "../../host/src/version.ts";
import { startContainer } from "./container.ts";

const REPO = join(import.meta.dirname, "../..");
const FORWARD = join(import.meta.dirname, "forward.mjs");
const IMAGE = "hyperspanner-install-test";
/** The fake pi's answer, which takes it about 35 seconds: longer than three updates. */
const WORDS = Array.from({ length: 500 }, (_, i) => `word${String(i).padStart(3, "0")}`).join(" ");
const VERSIONS = "/home/tester/.local/share/hyperspanner";

const dir = mkdtempSync(join(tmpdir(), "hs-install-"));
/** What ends all that the tests started, also if one failed halfway: anything left would keep this process running. */
const ends: (() => unknown)[] = [];

const run = promisify(execFile);
const docker = (...args: string[]) => execFileSync("docker", args, { encoding: "utf8" }).trim();
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** Each server that starts from now on is the one of this release, and gives it out. */
function release(version: string): void {
  const program = join(process.env.PROGRAMS ?? "", "hyperspanner-server");
  rmSync(program, { force: true });
  symlinkSync(join(dir, version, "hyperspanner-server"), program); // with the folder `release` beside it
}

/** Builds a release as the image of the server holds it. The `overlay` of Go replaces files of the source. */
async function build(version: string, overlay = ""): Promise<void> {
  const env = { ...process.env, ...(overlay && { GOFLAGS: `-overlay=${overlay}` }) };
  await run("sh", [join(REPO, "install/build-linux.sh"), version, join(dir, version, "release")], { env });
  const program = ["-o", join(dir, version, "hyperspanner-server"), "./server/cmd/hyperspanner-server"];
  await run("go", ["build", "-ldflags", `-X main.version=${version}`, ...program], { cwd: REPO });
}

/** A release whose runner asks for an address that the server does not have, and so never reaches it. */
async function buildBroken(): Promise<void> {
  const source = join(REPO, "runner/internal/runner/server.go");
  const broken = readFileSync(source, "utf8").replace("/api/runner/control", "/api/runner/nowhere");
  assert.notEqual(broken, readFileSync(source, "utf8"));
  writeFileSync(join(dir, "broken.go"), broken);
  writeFileSync(join(dir, "overlay.json"), JSON.stringify({ Replace: { [source]: join(dir, "broken.go") } }));
  await build("broken", join(dir, "overlay.json"));
}

/** A container with a server of its own, and the app of its person. */
class Machine {
  readonly server: TestServer;
  readonly container: string;
  private socket: { stop(): Promise<unknown> } | null = null;
  private folder: string;
  private token = "";
  private apps: App[] = [];

  private constructor(server: TestServer, folder: string, container: string) {
    this.server = server;
    this.folder = folder;
    this.container = container;
  }

  static async create(name: string): Promise<Machine> {
    const server = await TestServer.create();
    ends.push(() => server.end());
    const folder = join(dir, name);
    mkdirSync(folder);
    // Systemd needs --privileged.
    const options = ["--privileged", "--network", "none", "--volume", `${folder}:/srv/server`];
    const { container, stop } = await startContainer(options, IMAGE);
    ends.push(stop);
    const machine = new Machine(server, folder, container);
    ends.push(() => machine.end());
    machine.token = await machine.server.signInApp();
    writeFileSync(
      join(machine.folder, "token.json"),
      JSON.stringify({ server: machine.server.address, token: machine.token }),
    );
    // Not to the server's address, which is a port of this process: that cannot answer while it waits for a command.
    const forward = [FORWARD, join(machine.folder, "socket"), String(machine.server.port)];
    const socket = startProgram(process.execPath, forward);
    machine.socket = socket;
    await once(socket.stdout, "data");
    docker("cp", join(dir, "scenario.json"), `${machine.container}:/opt/scenario.json`);
    machine.asRoot(
      "chmod 644 /opt/scenario.json; echo 'export FAKE_PI_SCENARIO=/opt/scenario.json' >/etc/profile.d/fake-pi.sh",
    );
    await machine.booted();
    return machine;
  }

  /** Waits for systemd, and then gives the machine its way to the server. */
  async booted(): Promise<void> {
    const state = () =>
      spawnSync("docker", ["exec", this.container, "systemctl", "is-system-running"], { encoding: "utf8" }).stdout;
    for (const end = Date.now() + 60_000; !/^(running|degraded)/.test(state()); await wait(200))
      assert.ok(Date.now() < end, `the machine does not boot: ${state()}`);
    const forward = ["node", "/opt/forward.mjs", new URL(this.server.address).port, "/srv/server/socket"];
    docker("exec", "--detach", this.container, ...forward);
    const reaches = ["exec", this.container, "curl", "-fsS", `${this.server.address}/health`];
    for (const end = Date.now() + 10_000; spawnSync("docker", reaches).status !== 0; await wait(100))
      assert.ok(Date.now() < end, "the machine does not reach the server");
  }

  asRoot(command: string): string {
    return docker("exec", this.container, "sh", "-c", command);
  }

  /** What the person types in a terminal on the machine. */
  type(command: string, input?: string): { ok: boolean; output: string } {
    const args = ["exec", "--interactive", this.container, "su", "--login", "tester", "--command", command];
    const r = spawnSync("docker", args, { encoding: "utf8", input });
    return { ok: r.status === 0, output: r.stdout + r.stderr };
  }

  must(command: string, input?: string): string {
    const { ok, output } = this.type(command, input);
    assert.ok(ok, output);
    return output;
  }

  versions(): string[] {
    return this.asRoot(`ls ${VERSIONS}`).split("\n").filter(Boolean);
  }

  /** The command that the app shows for a new machine. */
  async command(): Promise<string> {
    const app = {
      server: this.server.address,
      plugins: null,
      projects: null,
      pluginRequests: [],
      projectRequests: [],
      request: (method: string, path: string, body?: object) => this.server.ask(this.token, method, path, body),
    };
    const added = await management(app, async () => true, null).addMachine("box");
    return added?.command ?? assert.fail();
  }

  /** The server is updated to this version, or goes back to it. */
  async updateServer(version: string): Promise<void> {
    await this.server.stop();
    release(version);
    await this.server.start();
  }

  /** The machine as the app shows it. */
  async shown(): Promise<ShownMachine> {
    const { machines } = (await this.server.ask(this.token, "GET", "/api/machines")) as { machines: ShownMachine[] };
    return machines[0] ?? assert.fail();
  }

  /** Waits until the app shows the machine like this. */
  async shows(what: string, seconds: number, ok: (machine: ShownMachine) => boolean): Promise<ShownMachine> {
    for (const end = Date.now() + seconds * 1000; ; await wait(100)) {
      const now = await this.shown();
      if (ok(now)) return now;
      assert.ok(Date.now() < end, `not within ${seconds} seconds: ${what}, but ${JSON.stringify(now)}`);
    }
  }

  /** From now on, a runner that starts waits for `release`. So an update takes as long as the test needs. */
  holdRunner(): { release(): void } {
    const service = "~/.config/systemd/user/hyperspanner.service.d";
    const waits = "[Service]\nExecStartPre=/bin/sh -c 'while [ -e %h/hold ]; do sleep 0.1; done'\n";
    this.must(`touch ~/hold && mkdir -p ${service} && cat >${service}/hold.conf`, waits);
    return { release: () => this.must("rm ~/hold") };
  }

  /** What the person does with "Try again". */
  async updateAgain(): Promise<void> {
    await this.server.ask(this.token, "POST", `/api/machines/${(await this.shown()).id}/update`);
  }

  /** How many updates the runner has begun by itself or for the person. */
  updates(): number {
    const log = this.type(`export XDG_RUNTIME_DIR=/run/user/$(id -u)
      journalctl --user --no-pager --output=cat --unit=hyperspanner.service`).output;
    return log.match(/updates itself from/g)?.length ?? 0;
  }

  /** The version of the runner that an app reaches now. */
  async version(): Promise<unknown> {
    const app = this.app();
    const version = await app.version();
    app.end();
    return version;
  }

  /** The app's own main process, which keeps what the person sends until the host has it. */
  machines(emit: (event: AppEvent) => void): { machines: Machines; stop(): void } {
    const options = { server: this.server.address, tokenFile: join(this.folder, "token.json"), ...NO_SIGN_IN };
    const server = new ServerLink(options, { ...NO_EVENTS, machines: (list) => machines.update(list) });
    const outbox = join(this.folder, "outbox.json");
    const machines = new Machines(
      outbox,
      (id, events) => server.linkTo(id, events),
      emit,
      this.server.address,
      () => Promise.reject(new Error("no list")),
    );
    server.start();
    ends.push(() => server.stop());
    return { machines, stop: () => server.stop() };
  }

  app(): App {
    const app = new App(this.server.address, join(this.folder, "token.json"));
    this.apps.push(app);
    return app;
  }

  async end(): Promise<void> {
    for (const app of this.apps) app.end();
    await this.socket?.stop();
  }
}

type ShownMachine = { id: string; connected: boolean; update: { version: string; error?: string } | null };
const NO_SIGN_IN = { name: "", version: "dev", openBrowser: async () => {} };
const NO_EVENTS = {
  connection: () => {},
  appUpdate: () => {},
  machines: () => {},
  sessionsChanged: () => {},
  plugins: () => {},
  pluginRequests: () => {},
  projectRequests: () => {},
  projects: () => {},
  pluginUpdate: () => {},
};

type Rec = Record<string, unknown> & { t: string };

/** Connects to the person's only machine as the app does. */
class App {
  private server: ServerLink;
  /** Null until the server has sent the list of machines. */
  private link: Link | null = null;
  private records: { session?: string; rec: Rec }[] = [];
  private ids = 0;

  constructor(server: string, tokenFile: string) {
    const record = (record: unknown) => this.records.push(record as { session?: string; rec: Rec });
    this.server = new ServerLink(
      { server, tokenFile, ...NO_SIGN_IN },
      {
        ...NO_EVENTS,
        machines: ([machine]) => {
          if (this.link || !machine) return;
          this.link = this.server.linkTo(machine.id, { record, down: () => {}, wakes: () => false });
          this.link.start();
        },
      },
    );
    this.server.start();
  }

  async find(what: string, ok: (rec: Rec, session?: string) => boolean): Promise<Rec> {
    for (const end = Date.now() + 30_000; Date.now() < end; await wait(50)) {
      const found = this.records.findLast((r) => ok(r.rec, r.session));
      if (found) return found.rec;
    }
    throw new Error(`timed out: ${what}`);
  }

  async ask(op: string, session: string, folder?: string): Promise<void> {
    await this.version(); // before that, nothing takes the request
    const id = String(++this.ids);
    this.link?.send({ rec: { t: "req", id, op, session, folder } });
    const res = await this.find(op, (r) => r.t === "res" && r.id === id);
    assert.ok(res.ok, `${op}: ${res.error}`);
  }

  /** Attaches to the session, and returns what its host sends first. */
  async attach(session: string): Promise<{ pid: number; phase: string; texts: string[] }> {
    this.records = this.records.filter((r) => r.session !== session);
    await this.ask("attach", session);
    this.link?.send({ session, rec: { t: "hello", v: PROTOCOL_VERSION } });
    const welcome = await this.find("the host's welcome", (r, s) => s === session && r.t === "welcome");
    const snapshot = await this.find("the host's snapshot", (r, s) => s === session && r.t === "snapshot");
    const items = snapshot.items as { kind: string; text: string }[];
    return {
      pid: (welcome.host as { pid: number }).pid,
      phase: (snapshot.state as { phase: string }).phase,
      texts: items.filter((it) => it.kind === "user" || it.kind === "assistant").map((it) => it.text),
    };
  }

  /** Attaches until the session is idle with these messages. */
  async idleWith(session: string, texts: string[]): Promise<{ pid: number }> {
    for (const end = Date.now() + 120_000; ; await wait(500)) {
      const now = await this.attach(session);
      if (now.phase === "idle" && isDeepStrictEqual(now.texts, texts)) return now;
      const lengths = now.texts.map((text) => text.length);
      assert.ok(Date.now() < end, `the session is ${now.phase}, with messages of ${lengths} characters`);
    }
  }

  async version(): Promise<unknown> {
    return (await this.find("the runner's welcome", (r, s) => !s && r.t === "welcome")).version;
  }

  end(): void {
    this.server.stop();
  }
}

before(async () => {
  const image = ["--tag", IMAGE, "--file", join(import.meta.dirname, "machine.Dockerfile"), REPO];
  const servers = setUpServers();
  ends.push(async () => (await servers)());
  await Promise.all([
    servers,
    ...["v1", "v2", "v3"].map((version) => build(version)),
    buildBroken(),
    run("docker", ["build", "--quiet", ...image]),
  ]);
  const scenario = { default: [{ assistant: { text: WORDS, chunk: 8, every: 70 } }] };
  writeFileSync(join(dir, "scenario.json"), JSON.stringify(scenario));
});

after(async () => {
  for (const end of ends.reverse()) await end();
  rmSync(dir, { recursive: true, force: true });
});

/** Starts a machine, prints the name of its container, and waits. */
const START_MACHINE = `
const { startContainer } = await import(process.argv[1]);
const { container } = await startContainer(process.argv.slice(3), process.argv[2]);
console.log(container);
setInterval(() => {}, 1000);`;

for (const moment of ["while its machine starts", "once its machine runs"])
  test(`a test program that something kills ${moment} leaves no machine behind`, async () => {
    const label = `hyperspanner-test=${randomUUID()}`;
    const left = () => docker("ps", "--all", "--quiet", "--filter", `label=${label}`);
    const options = ["--privileged", "--network=none", `--label=${label}`];
    const args = [join(import.meta.dirname, "container.ts"), IMAGE, ...options];
    const program = spawn(process.execPath, ["--input-type=module", "--eval", START_MACHINE, "--", ...args], {
      stdio: ["ignore", "pipe", "inherit"],
    });
    const exited = once(program, "exit");
    try {
      if (moment === "once its machine runs") await Promise.race([once(program.stdout, "data"), exited]);
      for (const end = Date.now() + 30_000; !left(); await wait(10))
        assert.ok(Date.now() < end, "the machine does not start");
    } finally {
      program.kill("SIGKILL");
    }
    await exited;
    try {
      for (const end = Date.now() + 20_000; left(); await wait(100))
        assert.ok(Date.now() < end, "the machine still runs");
    } finally {
      for (const container of left().split("\n").filter(Boolean)) docker("rm", "--force", "--volumes", container);
    }
  });

test("the command that the app shows installs the runner on a new machine, which then appears on the server", async () => {
  release("v1");
  const machine = await Machine.create("new");
  const command = await machine.command();

  // A machine that lacks something says what, keeps what it has, and can use the same command again.
  const without = (path: string, missing: RegExp) => {
    machine.asRoot(`mv ${path} ${path}.away`);
    const { ok, output } = machine.type(command);
    machine.asRoot(`mv ${path}.away ${path}`);
    assert.ok(!ok, output);
    assert.match(output, missing);
  };
  /** As `without`, but with an older program in its place. */
  const older = (name: string, prints: string, error: RegExp) => {
    machine.asRoot(
      `printf '#!/bin/sh\\necho 99.0.0 is out >&2\\necho ${prints}\\n' >/usr/bin/${name} && chmod +x /usr/bin/${name}`,
    );
    without(`/usr/local/bin/${name}`, error);
    machine.asRoot(`rm /usr/bin/${name}`);
  };
  const node = /nodesource\.com\/setup_24\.x.*does not read ~\/\.bashrc/s;
  without("/usr/bin/git", /git does not run in your login shell.*apt-get install -y git/s);
  without("/usr/local/bin/pi", /pi does not run in your login shell.*npm install --global/s);
  older(
    "pi",
    "1.4.0",
    /pi in your login shell on this machine is 1\.4\.0.*needs 1\.5\.0 or newer.*npm install --global/s,
  );
  without("/usr/local/bin/node", new RegExp(`node does not run in your login shell.*${node.source}`, "s"));
  older("node", "v22.1.0", new RegExp(`node in your login shell on this machine is v22\\.1\\.0.*${node.source}`, "s"));
  without("/usr/bin/loginctl", /could not turn on lingering.*sudo loginctl enable-linger/s);
  assert.deepEqual(machine.versions(), []);
  assert.equal(machine.asRoot("ls /home/tester/.config 2>/dev/null || true"), "");
  const tokenless = machine.type(runnerInstallCommand(machine.server.address));
  assert.ok(!tokenless.ok);
  assert.match(tokenless.output, /this machine has not joined a server yet/);
  assert.equal((await machine.shown()).connected, false);

  assert.match(machine.must(command), /joined the server as "box"/);
  assert.equal(machine.asRoot("loginctl show-user tester --property=Linger --value"), "yes");
  let app = machine.app();
  assert.equal(await app.version(), "v1");
  assert.equal((await machine.shown()).connected, true);
  app.end();

  docker("restart", machine.container);
  await machine.booted();
  app = machine.app();
  assert.equal(await app.version(), "v1");
  app.end();
});

test("the skill's script checks the guide's examples with the types in the archive, and finds a mistake", () => {
  const unpacked = join(dir, "unpacked");
  const plugin = join(dir, "examples");
  for (const folder of [unpacked, plugin]) mkdirSync(folder);
  execFileSync("tar", ["-xzf", join(dir, "v1/release/hyperspanner-linux-x64.tar.gz"), "-C", unpacked]);
  const script = join(unpacked, "host/skills/hyperspanner/scripts/check-types.sh");
  const check = () => spawnSync("bash", [script, plugin], { encoding: "utf8" });
  const guide = readFileSync(join(unpacked, "app/docs/plugins.md"), "utf8");
  const examples = [...guide.matchAll(/^( *)```tsx?\n(.*?)^ *```$/gms)];
  assert.equal(examples.length, guide.match(/^ *```ts/gm)?.length);
  for (const [i, [, , code = ""]] of examples.entries()) writeFileSync(join(plugin, `example${i}.tsx`), code);
  writeFileSync(join(plugin, "plugin.json"), "{}");
  // What the guide says without an example.
  const extension = `import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import css from "./style.css";
export default (pi: ExtensionAPI) =>
  pi.registerTool({
    name: "css", label: "CSS", description: css, parameters: Type.Object({}),
    execute: async () => ({ content: [{ type: "text", text: css }], details: {} }),
  });
`;
  writeFileSync(join(plugin, "extension.ts"), extension);
  const right = check();
  assert.equal(right.status, 0, right.stdout + right.stderr);

  const wrong = 'import { useSessions } from "hyperspanner";\nexport const Waits = () => useSessions()?.[0]?.waits;\n';
  writeFileSync(join(plugin, "wrong.tsx"), wrong);
  const found = check();
  assert.equal(found.status, 1, found.stderr);
  assert.match(found.stdout, /^wrong\.tsx\(2,.*Property 'waits' does not exist on type 'Session'/);

  // It never says that all is well if it could not check.
  const offline = spawnSync("bash", [script, plugin], {
    encoding: "utf8",
    env: { ...process.env, npm_config_offline: "true", npm_config_cache: join(dir, "no-cache") },
  });
  assert.equal(offline.status, 2, offline.stdout);
  const skills = join(dir, "skills");
  mkdirSync(skills);
  writeFileSync(join(skills, "plugin.json"), "{}");
  assert.equal(spawnSync("bash", [script, skills], { encoding: "utf8" }).stdout, "The plugin has no TypeScript\n");
});

/** Sends its input to the runner over the Unix socket, and prints the answers. */
const ASK_RUNNER = `
const socket = require("net").connect(process.env.HOME + "/.local/state/hyperspanner/sockets/runner.sock");
socket.end(require("fs").readFileSync(0));
socket.pipe(process.stdout);`;

test("a machine from phase 1 keeps its sessions, also while one works, and so does each update", async () => {
  release("v2");
  const machine = await Machine.create("old");
  // What the installer of phase 1 did over SSH.
  docker("cp", join(dir, "v1/release/hyperspanner-linux-x64.tar.gz"), `${machine.container}:/opt/v1.tar.gz`);
  machine.must(`mkdir -p ${VERSIONS}/.new && tar -xzf /opt/v1.tar.gz -C ${VERSIONS}/.new`);
  machine.must(`${VERSIONS}/.new/hyperspanner-runner install`);
  const start = { rec: { t: "req", id: "1", op: "start", session: "one", folder: "~" } };
  const answers = machine.must(`node -e '${ASK_RUNNER}'`, `${JSON.stringify(start)}\n`);
  assert.match(answers, /"id":"1","ok":true/);
  machine.must(`node ${VERSIONS}/v1/host/src/main.ts send --chat one hello`);

  machine.must(await machine.command());
  let app = machine.app();
  assert.equal(await app.version(), "v2");
  const { pid, phase } = await app.attach("one");
  assert.equal(phase, "working", "the run was over before the machine joined");
  assert.deepEqual(machine.versions(), ["v1", "v2"]); // the host runs from the first
  app.end();

  // The machine cannot reach the internet, and has all that the skill and the guide point to.
  const [, skill = ""] = /--skill (\S+)/.exec(machine.must("cat ~/.local/state/hyperspanner/logs/one.log")) ?? [];
  const pages = machine.must(`find ${skill} -name '*.md'`).trim().split("\n");
  for (const page of ["plugins.md", "projects.md"]) assert.ok(pages.includes(`${skill}/${page}`), pages.join());
  const linked = (page: string) =>
    [...machine.must(`cat ${page}`).matchAll(/\]\((?!https?:)([^)#]+)[^)]*\)/g)].map(([, path = ""]) =>
      join(dirname(page), path),
    );
  const paths = new Set(pages.flatMap(linked));
  for (const path of [...paths]
    .filter((path) => /\/(app\/docs\/plugins|runner\/docs\/projects)\.md$/.test(path))
    .flatMap(linked))
    paths.add(path);
  for (const needed of ["plugins.md", "api.ts", "program.ts", "samples", "projects.md", "examples"])
    assert.ok(
      [...paths].some((path) => basename(path) === needed),
      `the skill does not point to ${needed}`,
    );
  machine.must(`ls -d ${[...paths].join(" ")}`);

  // The runner updates itself after each update of the server, and also goes back with it.
  const events: AppEvent[] = [];
  const { machines, stop } = machine.machines((event) => events.push(event));
  const session = appSessionId((await machine.shown()).id, "one");
  for (const version of ["v3", "v2"]) {
    // The app learns of the update only if it tries to connect while the runner is away.
    const held = version === "v3" ? machine.holdRunner() : null;
    await machine.updateServer(version);
    await machine.shows(`it updates itself to ${version}`, 15, (m) => m.update?.version === version);
    if (held) {
      // A message that the person sends meanwhile arrives once.
      const updating = () =>
        events.some((e) => e.type === "machines" && e.machines[0]?.connection.state === "updating");
      for (const end = Date.now() + 15_000; !updating(); await wait(10))
        assert.ok(Date.now() < end, "the app does not show the update");
      await machine.shows("the old runner has stopped", 15, (m) => !m.connected);
      machines.send(session, { text: "second", followUp: true });
      held.release();
    }
    await machine.shows(`it runs ${version}`, 20, (m) => m.connected && m.update === null);
    app = machine.app();
    assert.equal(await app.version(), version);
    const now = await app.attach("one");
    app.end();
    assert.equal(now.pid, pid);
    assert.equal(now.phase, "working", "the run was over before the update");
  }
  app = machine.app();
  assert.equal((await app.idleWith("one", ["hello", WORDS, "second", WORDS])).pid, pid);
  stop();
  assert.deepEqual(machine.versions(), ["v1", "v2"]);

  await app.ask("close", "one");
  machine.must(runnerInstallCommand(machine.server.address)); // the same version once more
  assert.deepEqual(machine.versions(), ["v2"]);
  app.end();
  app = machine.app();
  await app.ask("open", "one");
  await app.idleWith("one", ["hello", WORDS, "second", WORDS]);
  app.end();
});

test("a machine goes back to its old runner if the new one fails, and tries again only if the person asks", async () => {
  release("v1");
  const machine = await Machine.create("back");
  machine.must(await machine.command());

  // The new version finds no pi, and the old runner goes on.
  machine.asRoot("mv /usr/local/bin/pi /usr/local/bin/pi.away");
  await machine.updateServer("v2");
  const without = await machine.shows("the update fails", 30, (m) => !!m.update?.error);
  assert.equal(without.update?.version, "v2");
  assert.match(without.update?.error ?? "", /pi does not run in your login shell/);
  assert.equal(await machine.version(), "v1");
  assert.deepEqual(machine.versions(), ["v1"]);

  // An update does not ask for more than the first runners did: a machine without Git and with an older pi gets it too.
  machine.asRoot("printf '#!/bin/sh\\necho 1.4.0\\n' >/usr/local/bin/pi && chmod +x /usr/local/bin/pi");
  machine.asRoot("mv /usr/bin/git /usr/bin/git.away");
  await machine.updateAgain();
  await machine.shows("it runs v2", 30, (m) => m.connected && m.update === null);
  assert.equal(await machine.version(), "v2");
  machine.asRoot("mv /usr/local/bin/pi.away /usr/local/bin/pi && mv /usr/bin/git.away /usr/bin/git");

  // The new runner starts, and never reaches the server.
  await machine.updateServer("broken");
  await machine.shows("it updates itself", 15, (m) => m.update?.version === "broken" && !m.update.error);
  await machine.shows("the old runner has stopped", 30, (m) => !m.connected);
  const stopped = Date.now();
  await machine.shows(
    "the update still shows as one that runs",
    1,
    (m) => m.update?.version === "broken" && !m.update.error,
  );
  const back = await machine.shows("the old runner is back", 90, (m) => m.connected);
  const seconds = (Date.now() - stopped) / 1000;
  assert.ok(seconds > 55, `the new runner had ${seconds} seconds`);
  const failed = await machine.shows("the error", 5, (m) => !!m.update?.error);
  assert.equal(back.id, failed.id);
  assert.equal(failed.update?.version, "broken");
  assert.match(failed.update?.error ?? "", /did not reach the server within a minute: .*404/);
  assert.equal(await machine.version(), "v2");
  assert.deepEqual(machine.versions(), ["v2"]);

  // Neither a new connection nor a restart makes it try again.
  const before = machine.updates();
  await machine.updateServer("broken");
  await machine.shows("it is connected again", 30, (m) => m.connected && m.update?.error === failed.update?.error);
  docker("restart", machine.container);
  await machine.booted();
  await machine.shows("it has started again", 30, (m) => m.connected && m.update?.error === failed.update?.error);
  await wait(5000);
  assert.equal((await machine.shown()).update?.error, failed.update?.error);
  assert.equal(machine.updates(), before);
  await machine.updateAgain();
  await machine.shows("it tries again", 5, (m) => m.update?.version === "broken" && !m.update.error);
  assert.equal(machine.updates(), before + 1);
});
