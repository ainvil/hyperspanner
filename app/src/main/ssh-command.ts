// What `ssh` runs to reach a machine, as the app's settings for it say (ssh.ts). It is a program of its own, which Electron
// runs as Node would. It asks the app for the connection, and so never has the app's token.

import { spawn } from "node:child_process";
import { connect, type Socket } from "node:net";
import { setTimeout as wait } from "node:timers/promises";
import { firstLine } from "./firstLine.ts";
import type { SSHAnswer, SSHRequest } from "./ssh.ts";

/** How long the app has to start. */
const STARTS_MS = 30_000;

const [socketPath = "", what, machine, app = "", ...args] = process.argv.slice(2);

/** Returns null if the app does not run. */
function toApp(): Promise<Socket | null> {
  return new Promise((resolve) => {
    const socket = connect(socketPath, () => resolve(socket));
    socket.on("error", () => resolve(null)); // later ones only end the connection
  });
}

async function startApp(): Promise<Socket> {
  const { ELECTRON_RUN_AS_NODE: _, ...env } = process.env;
  let problem = "";
  const started = spawn(app, args, { detached: true, stdio: "ignore", env });
  started.on("error", (e) => {
    problem = `: ${e.message}`;
  });
  started.unref();
  for (const end = Date.now() + STARTS_MS; Date.now() < end && !problem; ) {
    await wait(200);
    const socket = await toApp();
    if (socket) return socket;
  }
  throw new Error(`The app did not start${problem}`);
}

try {
  const socket = (await toApp()) ?? (await startApp());
  socket.write(`${JSON.stringify({ machine, for: what } as SSHRequest)}\n`);
  const { error } = JSON.parse(await firstLine(socket)) as SSHAnswer;
  if (error !== undefined) throw new Error(error);
  if (what === "connection") {
    process.stdout.on("error", () => socket.destroy()); // `ssh` has ended
    process.stdin.pipe(socket).pipe(process.stdout);
    await new Promise((resolve) => socket.on("close", resolve));
    process.stdin.destroy();
  } else socket.end();
} catch (e) {
  // While `ssh` only asks who can log in, it goes on after a failure, and the connection then says what is wrong.
  if (what === "connection") console.error(`Hyperspanner: ${(e as Error).message}`);
  process.exit(1);
}
