import { readFileSync } from "node:fs";

/** How to start the program that joins its input and output to the runner. */
export type Command = {
  file: string;
  args: string[];
  /** What the person can run to install the newest version of the app and of that runner. */
  install: string;
};

/**
 * SSH notices a dead network with these: it asks the other side after 5 and 10 seconds without data, and gives up
 * after 15.
 */
const KEEP_ALIVE = ["-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2"];

/** Over a connection that the person's SSH config shares between commands, only the first command's keep-alive counts. */
const OWN_CONNECTION = ["-o", "ControlPath=none"];

const INSTALLER = "https://github.com/ainvil/hyperspanner/releases/download/rolling/install.sh";
const installCommand = (machine: string) => `curl -fsSL ${INSTALLER} | sh -s ${machine}`;

export function sshCommand(machine: string): Command {
  // BatchMode: nobody can answer a question of ssh's here.
  const options = ["-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", ...KEEP_ALIVE, ...OWN_CONNECTION];
  const args = [...options, "--", machine, "~/.local/bin/hyperspanner-runner connect"];
  return { file: "ssh", args, install: installCommand(machine) };
}

/** For an app that does not know a name of the machine for ssh. */
export const INSTALL_APP = installCommand("<machine>");

/** How the app reaches the runner: through the server at this address, or with a command. */
export type Settings = { server: string } | { command: Command };

/**
 * Throws a text for the person if the settings file names neither a server nor a machine.
 * HYPERSPANNER_SERVER, the address of a server, or HYPERSPANNER_CONNECT, a shell command, replaces all of it.
 */
export function readSettings(settingsFile: string, env: NodeJS.ProcessEnv = process.env): Settings {
  if (env.HYPERSPANNER_SERVER) return { server: serverAddress(env.HYPERSPANNER_SERVER) };
  const shell = env.HYPERSPANNER_CONNECT;
  if (shell) return { command: { file: "/bin/sh", args: ["-c", `exec ${shell}`], install: INSTALL_APP } };
  let text: string;
  try {
    text = readFileSync(settingsFile, "utf8");
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") throw new Error("The settings file does not exist yet.");
    throw e;
  }
  let settings: { server?: unknown; machine?: unknown } | null;
  try {
    settings = JSON.parse(text);
  } catch (e) {
    throw new Error(`The settings file is not valid JSON: ${(e as Error).message}`);
  }
  const { server, machine } = settings ?? {};
  if (server !== undefined && machine !== undefined)
    throw new Error('The settings file has a "server" and a "machine". Remove one of them.');
  if (server !== undefined) return { server: serverAddress(server) };
  if (typeof machine !== "string" || !machine) throw new Error('The settings file has no "server" and no "machine".');
  return { command: sshCommand(machine) };
}

/** Takes only an address to which the token can go, as `ParseAddress` in internal/wire/wire.go does for the runner. */
function serverAddress(value: unknown): string {
  const url = typeof value === "string" ? URL.parse(value) : null;
  const loopback = url && /^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/.test(url.hostname);
  if (!url || !(url.protocol === "https:" || (url.protocol === "http:" && loopback)))
    throw new Error("The server's address has to start with https://, or be an http:// one of this computer.");
  if (url.href !== `${url.origin}/`) throw new Error("The server's address cannot have more than a host and a port.");
  return url.origin;
}
