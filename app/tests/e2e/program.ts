import { type ChildProcessByStdio, spawn } from "node:child_process";
import { once } from "node:events";
import type { Readable, Writable } from "node:stream";

type Options = { env?: NodeJS.ProcessEnv; stderr?: "inherit" | "ignore" | "pipe" };

/**
 * Runs a shell script whose input closes with `stop`, and also if something kills this process. So the script can wait
 * for that with `cat`, and then end what the tests started. Only a kill of the shell itself keeps it from doing so.
 */
export function startShell(script: string, args: string[], { env = process.env, stderr = "inherit" }: Options = {}) {
  // In a session of its own, since Ctrl+C in a terminal also reaches the other processes of this one.
  const shell = spawn("/bin/sh", ["-c", script, "sh", ...args], {
    env,
    detached: true,
    stdio: ["pipe", "pipe", stderr],
  }) as ChildProcessByStdio<Writable, Readable, Readable | null>;
  shell.stdout.resume(); // a program whose output nobody reads would stop at some point
  const exited = once(shell, "exit").then(([code]) => code as number | null);
  const stop = () => {
    shell.stdin.end();
    return exited;
  };
  return { stdout: shell.stdout, stderr: shell.stderr, exited, stop };
}

const UNTIL_INPUT_CLOSES = `"$@" </dev/null &
exec 2>/dev/null # the shell would tell there that the program has ended
cat >/dev/null
kill $!
wait $!`;

/** Starts a program that ends with `stop`, and also with this process. */
export function startProgram(program: string, args: string[], options?: Options) {
  return startShell(UNTIL_INPUT_CLOSES, [program, ...args], options);
}
