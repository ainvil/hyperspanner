// Installs the runner and the chat host with install.sh over a real SSH connection, on a machine that is a container.
// So the test never touches the services and sessions of whoever runs it. It needs Docker, Go and an SSH client.

import assert from "node:assert/strict";
import { execFile, execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, before, test } from "node:test";
import { isDeepStrictEqual, promisify } from "node:util";
import { ProcessLink } from "../../app/src/main/link.ts";
import { sshCommand } from "../../app/src/main/settings.ts";
import { PROTOCOL_VERSION } from "../../host/src/version.ts";
import { localInstaller, stubSsh } from "./stand-ins.ts";

const REPO = join(import.meta.dirname, "../..");
const IMAGE = "hyperspanner-install-test";
/** The fake pi's answer, which takes it about 25 seconds: longer than two updates. */
const WORDS = Array.from({ length: 500 }, (_, i) => `word${String(i).padStart(3, "0")}`).join(" ");
const VERSIONS = "/home/tester/.local/share/hyperspanner";

const dir = mkdtempSync(join(tmpdir(), "hs-install-"));
let container = "";

const run = promisify(execFile);
const docker = (...args: string[]) => execFileSync("docker", args, { encoding: "utf8" }).trim();
/** Runs a command on the machine as root. */
const onMachine = (command: string) => docker("exec", container, "sh", "-c", command);
const versions = () => onMachine(`ls ${VERSIONS}`).split("\n").filter(Boolean);

function writeSshConfig(): void {
  const port = docker("port", container, "22").split(":").at(-1);
  const config = `Host devbox
  HostName 127.0.0.1
  Port ${port}
  User tester
  IdentityFile ${dir}/key
  IdentitiesOnly yes
  UserKnownHostsFile ${dir}/known_hosts
  StrictHostKeyChecking accept-new
  LogLevel ERROR
`;
  writeFileSync(join(dir, "ssh_config"), config);
}

async function sshAnswers(): Promise<void> {
  for (let tries = 0; spawnSync("ssh", ["-o", "BatchMode=yes", "devbox", "true"]).status !== 0; tries++) {
    assert.ok(tries < 60, "sshd does not answer");
    await new Promise((r) => setTimeout(r, 500));
  }
}

function install(version: string): { ok: boolean; output: string } {
  const r = spawnSync("sh", [join(dir, `${version}.sh`), "devbox"], { encoding: "utf8" });
  return { ok: r.status === 0, output: r.stdout + r.stderr };
}

function mustInstall(version: string): void {
  const { ok, output } = install(version);
  assert.ok(ok, output);
}

type Rec = Record<string, unknown> & { t: string };

/** Connects as the app does. */
class App {
  private link = new ProcessLink(sshCommand("devbox"), {
    record: (record) => this.records.push(record as { session?: string; rec: Rec }),
    down: (error) => console.error(error),
  });
  private records: { session?: string; rec: Rec }[] = [];
  private ids = 0;

  constructor() {
    this.link.start();
  }

  async find(what: string, ok: (rec: Rec, session?: string) => boolean): Promise<Rec> {
    for (const end = Date.now() + 30_000; Date.now() < end; await new Promise((r) => setTimeout(r, 50))) {
      const found = this.records.findLast((r) => ok(r.rec, r.session));
      if (found) return found.rec;
    }
    throw new Error(`timed out: ${what}`);
  }

  async ask(op: string, session: string, folder?: string): Promise<void> {
    const id = String(++this.ids);
    this.send({ rec: { t: "req", id, op, session, folder } });
    const res = await this.find(op, (r) => r.t === "res" && r.id === id);
    assert.ok(res.ok, `${op}: ${res.error}`);
  }

  /** Attaches to the session, and returns what its host sends first. */
  async attach(session: string): Promise<{ pid: number; phase: string; texts: string[] }> {
    this.records = this.records.filter((r) => r.session !== session);
    await this.ask("attach", session);
    this.send({ session, rec: { t: "hello", v: PROTOCOL_VERSION } });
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
    for (const end = Date.now() + 60_000; ; await new Promise((r) => setTimeout(r, 500))) {
      const now = await this.attach(session);
      if (now.phase === "idle" && isDeepStrictEqual(now.texts, texts)) return now;
      const lengths = now.texts.map((text) => text.length);
      assert.ok(Date.now() < end, `the session is ${now.phase}, with messages of ${lengths} characters`);
    }
  }

  send(record: object): void {
    this.link.send(record);
  }

  async version(): Promise<unknown> {
    return (await this.find("the runner's welcome", (r, s) => !s && r.t === "welcome")).version;
  }

  end(): void {
    this.link.stop();
  }
}

before(async () => {
  const build = (version: string) => run("sh", [join(REPO, "install/build-linux.sh"), version, join(dir, version)]);
  await Promise.all(["v1", "v2", "v3"].map(build));
  for (const version of ["v1", "v2", "v3"]) localInstaller(join(dir, version), join(dir, `${version}.sh`));

  docker("build", "--quiet", "--tag", IMAGE, "--file", join(import.meta.dirname, "machine.Dockerfile"), REPO);
  // Systemd needs --privileged.
  container = docker("run", "--detach", "--privileged", "--publish", "127.0.0.1::22", IMAGE);

  execFileSync("ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-f", join(dir, "key")]);
  docker("cp", join(dir, "key.pub"), `${container}:/tmp/key.pub`);
  onMachine("install -D -o tester -g tester -m 600 /tmp/key.pub /home/tester/.ssh/authorized_keys");
  const scenario = { default: [{ assistant: { text: WORDS, chunk: 8, every: 50 } }] };
  writeFileSync(join(dir, "scenario.json"), JSON.stringify(scenario));
  docker("cp", join(dir, "scenario.json"), `${container}:/opt/scenario.json`);
  onMachine(
    "chmod 644 /opt/scenario.json; echo 'export FAKE_PI_SCENARIO=/opt/scenario.json' >/etc/profile.d/fake-pi.sh",
  );

  writeSshConfig();
  stubSsh(dir, `exec /usr/bin/ssh -F '${dir}/ssh_config' "$@"`);
  await sshAnswers();
});

after(() => {
  if (container) docker("rm", "--force", "--volumes", container);
  rmSync(dir, { recursive: true, force: true });
});

test("a machine that lacks something says what, and keeps what it has", () => {
  const without = (path: string, missing: RegExp) => {
    onMachine(`mv ${path} ${path}.away`);
    const { ok, output } = install("v1");
    onMachine(`mv ${path}.away ${path}`);
    assert.ok(!ok);
    assert.match(output, missing);
  };
  without("/usr/local/bin/pi", /pi does not run in your login shell/);
  onMachine("printf '#!/bin/sh\\necho v22.1.0\\n' >/usr/bin/node && chmod +x /usr/bin/node");
  without("/usr/local/bin/node", /node in your login shell on this machine is v22\.1\.0/);
  onMachine("rm /usr/bin/node");
  without("/usr/bin/loginctl", /could not turn on lingering.*sudo loginctl enable-linger/s);
  const elsewhere = spawnSync("sh", [join(dir, "v1.sh"), "no-such-host.invalid"], { encoding: "utf8" });
  assert.match(elsewhere.stderr, /"ssh no-such-host\.invalid" has to work without a question/);
  assert.deepEqual(versions(), []);
  assert.equal(onMachine("ls /home/tester/.config 2>/dev/null || true"), "");
});

test("installs into an empty home folder, and updates without stopping a run", async () => {
  mustInstall("v1");
  assert.equal(onMachine("loginctl show-user tester --property=Linger --value"), "yes");
  let app = new App();
  assert.equal(await app.version(), "v1");
  await app.ask("start", "one", "~");
  const { pid } = await app.attach("one");
  app.send({ session: "one", rec: { t: "req", id: "p", op: "send", text: "hello" } });
  await app.find("the host takes the message", (r, s) => s === "one" && r.t === "res" && r.id === "p");

  for (const version of ["v2", "v3"]) {
    mustInstall(version);
    app.end();
    app = new App();
    assert.equal(await app.version(), version);
    const now = await app.attach("one");
    assert.equal(now.pid, pid);
    assert.equal(now.phase, "working", "the run was over before the update");
    assert.deepEqual(versions(), ["v1", version]); // the host runs from the first
  }

  assert.equal((await app.idleWith("one", ["hello", WORDS])).pid, pid);

  await app.ask("close", "one");
  mustInstall("v3"); // the same version once more
  assert.deepEqual(versions(), ["v3"]);
  app.end();
  app = new App();
  await app.ask("open", "one");
  await app.idleWith("one", ["hello", WORDS]);
  app.end();
});

test("the runner comes back after a restart of the machine", async () => {
  docker("restart", container);
  writeSshConfig(); // Docker gave it another port
  await sshAnswers();
  const app = new App();
  assert.equal(await app.version(), "v3");
  app.end();
});
