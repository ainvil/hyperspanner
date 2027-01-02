// SSH from the person's computer to their machines, such as with `ssh dev-box.hyperspanner`. All that it needs is in a folder
// of the app, and one line in `~/.ssh/config` includes the settings there:
//
//   config              a name for each machine, and how `ssh` reaches it
//   key, key.pub        the app's own key
//   command             what `ssh` runs to reach a machine (ssh-command.ts), which asks the app over the socket
//   socket              the app listens here
//   <machine's ID>/     `user` has who can log in there, and `known_hosts` the machine's key

import { execFile } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { createServer, type Server, type Socket } from "node:net";
import { dirname, join } from "node:path";
import type { Duplex } from "node:stream";
import { promisify } from "node:util";
import type { SSHSetup } from "../shared/api.ts";
import { writePrivate } from "./files.ts";
import { firstLine } from "./firstLine.ts";
import { STARTS_MS } from "./link.ts";
import type { NamedMachine, ServerLink } from "./server.ts";

/** What the command in `ssh`'s settings asks the app for. `user`: only to learn who can log in on the machine. */
export type SSHRequest = { machine: string; for: "user" | "connection" };
/** The app's answer, after which the connection follows if there is no error. */
export type SSHAnswer = { error?: string };

type Options = {
  /** The folder for all of this. */
  folder: string;
  /** The person's own settings for SSH. */
  configFile: string;
  /** Runs ssh-command.ts, if `ELECTRON_RUN_AS_NODE` is set. */
  command: string[];
  /** Starts the app. */
  start: string[];
  open: ServerLink["openSSH"];
};

/** It is a name in a path and in the settings. */
const isId = (id: unknown): id is string => typeof id === "string" && /^[\w-]{1,100}$/.test(id);
/** What `new_short_name` in the server's database makes. */
const isShortName = (name: unknown): name is string => typeof name === "string" && /^[a-z0-9-]{1,63}$/.test(name);
/** These two come from a machine, and no program there may write a setting of its own into the files of `ssh`. */
const isUser = (user: string) => /^\w[\w.@-]{0,255}$/.test(user);
const isKey = (key: string) => /^[a-z0-9@.-]+ [A-Za-z0-9+/]+=*$/.test(key);

/** Longer than the app waits for a machine and the command for the app, so that the person sees why it did not work. */
const CONNECT_S = STARTS_MS / 1000 + 60;

/** As a word for a shell. */
const quoted = (word: string) => `'${word.replaceAll("'", "'\\''")}'`;

export class SSH {
  private options: Options;
  private line: string;
  private server: Server | null = null;
  /** The last list of the server, or null until it has sent one. */
  private machines: NamedMachine[] | null = null;

  constructor(options: Options) {
    this.options = options;
    this.line = `Include "${this.path("config")}"`;
  }

  private path(...names: string[]): string {
    return join(this.options.folder, ...names);
  }

  get setup(): SSHSetup {
    const hosts = Object.fromEntries(this.named().map(({ id, host }) => [id, host]));
    return { on: hasLine(this.options.configFile, this.line), line: this.line, hosts };
  }

  /** Once the app runs. */
  async start(): Promise<void> {
    if (this.setup.on) await this.serve();
  }

  /** The line comes last, so that it never leads to settings that do not work. */
  async setUp(): Promise<void> {
    await this.serve();
    addLine(this.options.configFile, this.line);
  }

  undo(): void {
    removeLine(this.options.configFile, this.line);
    this.stop();
    rmSync(this.options.folder, { recursive: true, force: true });
  }

  /** The connections that are open end with those of the app to its server. */
  stop(): void {
    this.server?.close();
    this.server = null;
  }

  /** Takes up the server's list. */
  update(machines: NamedMachine[]): void {
    this.machines = machines;
    if (this.server) this.writeMachines();
  }

  /** A server of an older version does not send the short names. */
  private named(): { id: string; host: string }[] {
    return (this.machines ?? []).flatMap(({ id, shortName }) =>
      isId(id) && isShortName(shortName) ? [{ id, host: `${shortName}.hyperspanner` }] : [],
    );
  }

  /** Writes all that the line needs, and listens. */
  private async serve(): Promise<void> {
    const { folder, command, start } = this.options;
    // OpenSSH gives these a meaning, which is not the same one in each of its settings and versions.
    if (/["'\\*?[\]{}$%\n]/.test(folder))
      throw new Error(`The name of the app's folder has a character that SSH does not take: ${folder}`);
    mkdirSync(folder, { recursive: true });
    chmodSync(folder, 0o700); // so that nobody else can open the socket
    if (!existsSync(this.path("key.pub"))) {
      rmSync(this.path("key"), { force: true }); // ssh-keygen would ask whether to replace it
      const options = ["-q", "-t", "ed25519", "-N", "", "-C", "", "-f", this.path("key")];
      await promisify(execFile)("ssh-keygen", options);
    }
    const words = [...command, this.path("socket")].map(quoted);
    const script = `#!/bin/sh
# Hyperspanner writes this file. SSH runs it to reach a machine.
export ELECTRON_RUN_AS_NODE=1
exec ${words.join(" ")} "$1" "$2" ${start.map(quoted).join(" ")}
`;
    writePrivate(this.path("command"), script, 0o700);
    this.writeMachines();
    if (this.server) return;
    rmSync(this.path("socket"), { force: true }); // one is left over after a crash, and only one app runs on this folder
    const server = createServer((socket) => void this.answer(socket));
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject).listen(this.path("socket"), resolve);
    });
    this.server = server;
  }

  /** Names the machines that are there, and forgets the others. Before the first list, the settings of the last time stay. */
  private writeMachines(): void {
    if (!this.machines) return;
    const named = this.named();
    const text = named.map(({ id, host }) => this.settings(id, host)).join("\n");
    writePrivate(this.path("config"), `# Hyperspanner writes this file.\n\n${text}`);
    for (const { name } of readdirSync(this.options.folder, { withFileTypes: true }).filter((it) => it.isDirectory()))
      if (!named.some(({ id }) => id === name)) rmSync(this.path(name), { recursive: true });
  }

  /**
   * How `ssh` reaches one machine. It has to know who can log in before it connects, so it first has the app ask the
   * machine for that, if the file does not exist yet. Of each setting, `ssh` takes the first one that it finds, so those
   * of the person for all hosts do not replace these.
   */
  private settings(id: string, host: string): string {
    const user = this.path(id, "user");
    const command = `'${this.path("command")}'`;
    return `Match originalhost ${host} exec "test -e '${user}' || ${command} user ${id}"
Host ${host}
  Include "${user}"
  ProxyCommand ${command} connection ${id}
  ConnectTimeout ${CONNECT_S}
  IdentityFile "${this.path("key")}"
  IdentitiesOnly yes
  AddKeysToAgent no
  HostKeyAlias ${id}
  UserKnownHostsFile "${this.path(id, "known_hosts")}"
  StrictHostKeyChecking yes
  UpdateHostKeys no
`;
  }

  /** Answers the command. The connection ends with it, also while its machine still starts. */
  private async answer(socket: Socket): Promise<void> {
    const gone = new AbortController();
    socket.on("error", () => {}).on("close", () => gone.abort());
    const answer = (answer: SSHAnswer) => socket.write(`${JSON.stringify(answer)}\n`);
    const fail = (e: unknown) => {
      if (gone.signal.aborted) return; // nobody waits any more
      console.error("An SSH connection did not work:", e);
      answer({ error: (e as Error).message });
      socket.end();
    };
    try {
      const { machine, for: what } = JSON.parse(await firstLine(socket)) as SSHRequest;
      if (!isId(machine)) throw new Error("This is not a machine.");
      socket.resume(); // otherwise its end would not show
      const use = async (stream: Duplex) => {
        try {
          const news = this.learn(machine, await firstLine(stream));
          if (news && what === "connection")
            throw new Error("The app has just learned who can log in on this machine. Please try again.");
          answer({});
          if (what === "connection") stream.pipe(socket).pipe(stream);
          else socket.end();
        } catch (e) {
          fail(e);
        }
      };
      await this.options.open(machine, readFileSync(this.path("key.pub"), "utf8").trim(), gone.signal, use);
      socket.end();
    } catch (e) {
      fail(e);
    }
  }

  /** Saves the first line that a machine sends, before `ssh` gets what follows. Returns whether another user can log in now. */
  private learn(machine: string, line: string): boolean {
    const { user, hostKey } = parse(line);
    if (typeof user !== "string" || typeof hostKey !== "string")
      throw new Error("The machine does not say who can log in there.");
    if (!isUser(user)) throw new Error(`SSH cannot use the name of the user on this machine: ${JSON.stringify(user)}`);
    if (!isKey(hostKey)) throw new Error("The machine does not have a key that SSH can use.");
    writePrivate(this.path(machine, "known_hosts"), `${machine} ${hostKey}\n`);
    const text = `User ${user}\n`;
    const file = this.path(machine, "user");
    if (existsSync(file) && readFileSync(file, "utf8") === text) return false;
    writePrivate(file, text);
    return true;
  }
}

function parse(line: string): { user?: unknown; hostKey?: unknown } {
  try {
    return JSON.parse(line) ?? {};
  } catch {
    return {};
  }
}

// ---------------------------------------------------------------- the line in the person's own file

// Each byte is a character here, so that all others stay as they are, whatever they stand for.
const ENCODING = "latin1";
const bytes = (text: string) => Buffer.from(text).toString(ENCODING);

function read(file: string): string {
  try {
    return readFileSync(file, ENCODING);
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") return "";
    throw e;
  }
}

const isLine = (text: string, line: string) => text.trim() === bytes(line);
const linesOf = (text: string) => text.split(/(?<=\n)/);

function hasLine(file: string, line: string): boolean {
  return linesOf(read(file)).some((text) => isLine(text, line));
}

/** At the top, since further down it could belong to a `Host`, and would then count for that one only. */
function addLine(file: string, line: string): void {
  if (!hasLine(file, line)) replace(file, `${bytes(line)}\n${read(file)}`);
}

function removeLine(file: string, line: string): void {
  if (!hasLine(file, line)) return;
  const others = linesOf(read(file)).filter((text) => !isLine(text, line));
  replace(file, others.join(""));
}

/** Replaces the file in one step, so that a crash cannot cut it off. A symbolic link stays, and so does the file's mode. */
function replace(file: string, text: string): void {
  if (!existsSync(file)) {
    mkdirSync(dirname(file), { recursive: true, mode: 0o700 });
    writeFileSync(file, text, { encoding: ENCODING, mode: 0o600 }); // where a link leads, if there is one
    return;
  }
  const real = realpathSync(file);
  const copy = `${real}.hyperspanner`;
  rmSync(copy, { force: true }); // one that is left over would keep its mode
  writeFileSync(copy, text, { encoding: ENCODING, mode: 0o600, flush: true });
  chmodSync(copy, statSync(real).mode);
  renameSync(copy, real);
}
