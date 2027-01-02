// The names for SSH, as the real `ssh` reads them from a home folder of the test. The app's folder has a space in its name,
// as on a Mac.

import { execFile } from "node:child_process";
import {
  chmodSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Duplex } from "node:stream";
import { promisify } from "node:util";
import { afterEach, beforeEach, expect, test } from "vitest";
import { SSH } from "../../src/main/ssh.ts";
import { random } from "./random.ts";

const KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPvFyXJUUTNHvBm3o3iDXBiRjlAxOeXBu0BVxOjEpFHZ";

let home: string;
let ssh: SSH;
/** The first line that a machine sends. */
let hello: string;
/** The same for some of them alone, by their IDs. */
let hellos: Record<string, string>;
/** The machines that the app was asked for. */
let asked: string[];

const config = () => join(home, ".ssh/config");
const folder = () => join(home, "Application Support/ssh");

/** Runs the command with Node, as Electron runs it in the app. */
function open(start: string[] = ["/bin/false"]): SSH {
  return new SSH({
    folder: folder(),
    configFile: config(),
    command: [process.execPath, join(import.meta.dirname, "../../src/main/ssh-command.ts")],
    start,
    open: async (machine, key, _gone, use) => {
      expect(key).toMatch(/^ssh-ed25519 \S+$/);
      asked.push(machine);
      const stream = new Duplex({ read() {}, write: (_piece, _encoding, done) => done() });
      const closed = new Promise((r) => stream.on("close", r));
      use(stream);
      stream.push(`${hellos[machine] ?? hello}\n`);
      stream.push(null);
      stream.end();
      await closed;
    },
  });
}

const run = (program: string, ...args: string[]) =>
  promisify(execFile)(program, args, { env: { PATH: process.env.PATH } });

/** What `ssh` would use for this host. */
async function settings(host: string): Promise<Record<string, string>> {
  const { stdout } = await run("ssh", "-G", "-F", config(), host);
  return Object.fromEntries(stdout.split("\n").map((line) => [line.split(" ", 1)[0], line.replace(/^\S+ /, "")]));
}

beforeEach(() => {
  home = mkdtempSync(join(tmpdir(), "hs-ssh-"));
  mkdirSync(join(home, ".ssh"));
  hello = JSON.stringify({ user: "ubuntu", hostKey: KEY });
  hellos = {};
  asked = [];
  ssh = open();
});
afterEach(() => {
  ssh.stop();
  rmSync(home, { recursive: true });
});

test("the line comes first, and the rest of the file stays as it is, also once the line is gone", async () => {
  const pieces = [
    "Host work\n",
    "  User me\n",
    "\n",
    "# caf\u00e9\r\n",
    "Host *",
    "\tPort 22\n",
    'Include "x"\n',
    "\xff\xfe",
  ];
  const below = random(1);
  const before = Array.from({ length: 30 }, () =>
    Buffer.from(Array.from({ length: below(8) }, () => pieces[below(pieces.length)]).join(""), "latin1"),
  );
  for (const text of before) {
    writeFileSync(config(), text);
    chmodSync(config(), 0o640);
    await ssh.setUp();
    await ssh.setUp(); // it is there only once
    const line = `Include "${folder()}/config"\n`;
    expect(ssh.setup).toMatchObject({ on: true, line: line.trim() });
    expect(readFileSync(config())).toEqual(Buffer.concat([Buffer.from(line), text]));
    expect(statSync(config()).mode & 0o777).toBe(0o640);
    ssh.undo();
    expect(ssh.setup.on).toBe(false);
    expect(readFileSync(config())).toEqual(text);
    expect(existsSync(folder())).toBe(false);
  }
  // The person has moved the line, and written something below it.
  await ssh.setUp();
  writeFileSync(config(), `Host work\n${ssh.setup.line}`);
  ssh.undo();
  expect(readFileSync(config(), "utf8")).toBe("Host work\n");
  expect(readdirSync(join(home, ".ssh"))).toEqual(["config"]);
});

test("the file can be missing, or be a symbolic link", async () => {
  rmSync(join(home, ".ssh"), { recursive: true });
  await ssh.setUp();
  expect(readFileSync(config(), "utf8")).toBe(`${ssh.setup.line}\n`);
  expect(statSync(config()).mode & 0o777).toBe(0o600);
  expect(statSync(join(home, ".ssh")).mode & 0o777).toBe(0o700);

  // The link leads to a file, and then to one that is not there.
  for (const text of ["Host work\n", null]) {
    rmSync(config());
    rmSync(join(home, "dotfiles"), { force: true });
    if (text) writeFileSync(join(home, "dotfiles"), text);
    symlinkSync("../dotfiles", config());
    await ssh.setUp();
    expect(lstatSync(config()).isSymbolicLink()).toBe(true);
    expect(readFileSync(join(home, "dotfiles"), "utf8")).toBe(`${ssh.setup.line}\n${text ?? ""}`);
  }
});

test("each machine has its name, which goes with the machine", async () => {
  writeFileSync(
    config(),
    "Host *\n  User root\n  IdentityFile ~/.ssh/id_rsa\n  ProxyJump elsewhere\n  ConnectTimeout 5\n",
  );
  ssh.update([{ id: "m1", name: "Dev box", shortName: "dev-box" }]);
  await ssh.setUp();
  expect(await settings("dev-box.hyperspanner")).toMatchObject({
    user: "ubuntu",
    hostkeyalias: "m1",
    proxycommand: `'${folder()}/command' connection m1`,
    connecttimeout: "360",
    identitiesonly: "yes",
  });
  expect(readFileSync(join(folder(), "m1/known_hosts"), "utf8")).toBe(`m1 ${KEY}\n`);
  // The app asks the machine only once, and never for another host.
  await settings("dev-box.hyperspanner");
  expect(await settings("dev-box.example")).toMatchObject({ user: "root" });
  expect(asked).toEqual(["m1"]);

  // The person renames it, and adds another one. A server from before the short names sends none.
  ssh.update([
    { id: "m1", name: "Workshop", shortName: "dev-box" },
    { id: "m2", name: "New", shortName: "new" },
    { id: "m3", name: "Old" },
  ]);
  expect(ssh.setup.hosts).toEqual({ m1: "dev-box.hyperspanner", m2: "new.hyperspanner" });
  expect((await settings("dev-box.hyperspanner")).hostkeyalias).toBe("m1");
  expect((await settings("new.hyperspanner")).hostkeyalias).toBe("m2");

  // The name of a machine that is gone can come again, for another one.
  ssh.update([{ id: "m4", name: "Dev box", shortName: "dev-box" }]);
  expect(existsSync(join(folder(), "m1"))).toBe(false);
  expect((await settings("dev-box.hyperspanner")).hostkeyalias).toBe("m4");
  expect((await settings("new.hyperspanner")).proxycommand).toBeUndefined();

  // The app starts again, and has no list yet.
  ssh.stop();
  ssh = open();
  await ssh.start();
  expect((await settings("dev-box.hyperspanner")).hostkeyalias).toBe("m4");
  expect(asked).toEqual(["m1", "m2", "m4"]);
});

test("a machine cannot write settings of its own", async () => {
  ssh.update([{ id: "m1", name: "box", shortName: "box" }]);
  await ssh.setUp();
  const users = ["ada\n  ProxyCommand touch x", "-oProxyCommand=x", "a b", '"', "%h", "$HOME", "", 1, undefined];
  const lines: object[] = users.map((user) => ({ user, hostKey: KEY }));
  for (const hostKey of [`${KEY}\n* ${KEY}`, `@cert-authority ${KEY}`, "", undefined])
    lines.push({ user: "ada", hostKey });
  const command = (machine: string) => run(join(folder(), "command"), "connection", machine);
  hellos = Object.fromEntries(lines.map((line, i) => [`bad${i}`, JSON.stringify(line)]));
  await Promise.all(
    Object.keys(hellos).map((id) => expect(command(id)).rejects.toThrow(/Hyperspanner: (SSH cannot|The machine does)/)),
  );
  hellos = { m1: "x".repeat(5000) };
  await expect(command("m1")).rejects.toThrow("too long");
  for (const id of ["../m1", ""]) await expect(command(id)).rejects.toThrow("not a machine");
  expect(readdirSync(folder()).sort()).toEqual(["command", "config", "key", "key.pub", "socket"]);
});

test("the command says so if another user can log in by now, and if the app does not start", async () => {
  ssh.update([{ id: "m1", name: "box", shortName: "box" }]);
  await ssh.setUp();
  const command = () => run(join(folder(), "command"), "connection", "m1");
  await expect(command()).rejects.toThrow("has just learned who can log in");
  await command();
  hello = JSON.stringify({ user: "ada", hostKey: KEY });
  await expect(command()).rejects.toThrow("has just learned who can log in");
  expect((await settings("box.hyperspanner")).user).toBe("ada");

  ssh.stop();
  ssh = open(["/does/not/exist"]);
  await ssh.start();
  ssh.stop();
  await expect(command()).rejects.toThrow("The app did not start: spawn /does/not/exist ENOENT");
});

test("only the user can open the app's files and its socket", async () => {
  ssh.update([{ id: "m1", name: "box", shortName: "box" }]);
  await ssh.setUp();
  await settings("box.hyperspanner");
  expect(statSync(folder()).mode & 0o777).toBe(0o700);
  for (const name of ["config", "key", "m1/user", "m1/known_hosts"])
    expect(statSync(join(folder(), name)).mode & 0o777).toBe(0o600);
});
