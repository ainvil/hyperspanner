import { readFileSync } from "node:fs";

/** How to start the program that joins its input and output to the runner. */
export type Command = { file: string; args: string[] };

/**
 * SSH notices a dead network with these: it asks the other side after 5 and 10 seconds without data, and gives up
 * after 15.
 */
const KEEP_ALIVE = ["-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2"];

/** Over a connection that the person's SSH config shares between commands, only the first command's keep-alive counts. */
const OWN_CONNECTION = ["-o", "ControlPath=none"];

export function sshCommand(machine: string): Command {
  // BatchMode: nobody can answer a question of ssh's here.
  const options = ["-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", ...KEEP_ALIVE, ...OWN_CONNECTION];
  return { file: "ssh", args: [...options, "--", machine, "~/.local/bin/hyperspanner-runner connect"] };
}

/**
 * Throws a text for the person if the settings file does not name a machine.
 * HYPERSPANNER_CONNECT, a shell command, replaces all of it.
 */
export function connectCommand(settingsFile: string, env: NodeJS.ProcessEnv = process.env): Command {
  if (env.HYPERSPANNER_CONNECT) return { file: "/bin/sh", args: ["-c", `exec ${env.HYPERSPANNER_CONNECT}`] };
  let text: string;
  try {
    text = readFileSync(settingsFile, "utf8");
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") throw new Error("The settings file does not exist yet.");
    throw e;
  }
  let settings: { machine?: unknown } | null;
  try {
    settings = JSON.parse(text);
  } catch (e) {
    throw new Error(`The settings file is not valid JSON: ${(e as Error).message}`);
  }
  const machine = settings?.machine;
  if (typeof machine !== "string" || !machine) throw new Error('The settings file has no "machine".');
  return sshCommand(machine);
}
