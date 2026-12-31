// Stands in for ssh: `node network.ts <folder> <runner> <args…>` joins its input and output to the runner's command.
// The test controls the network with files in the folder (see Machine in machine.ts):
//   down           there is no network: a connection ends, and a new one fails
//   cut-at-answer  the network goes down when the host answers a message, before the app gets the answer
//   slow           the app gets 1 MB per second, as over a bad line
//   other-version  the app's hello names another version of the host's protocol, so the host refuses it

import { spawn } from "node:child_process";
import { existsSync, renameSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";

const [folder = "", runner = "", ...args] = process.argv.slice(2);
const down = join(folder, "down");
const cutAtAnswer = join(folder, "cut-at-answer");

function fail(): never {
  child?.kill();
  process.stderr.write("ssh: connect to host devbox port 22: Network is unreachable\n");
  process.exit(255);
}

let arrival: Promise<void> = Promise.resolve();
let child: ReturnType<typeof spawn> | undefined;
if (existsSync(down)) fail();
child = spawn(runner, args, { stdio: ["pipe", "pipe", "inherit"] });
child.on("exit", (code) => process.exit(code ?? 1));
const { stdin } = child;
if (stdin)
  createInterface({ input: process.stdin }).on("line", (line) => {
    const other = existsSync(join(folder, "other-version"));
    stdin.write(`${other ? line.replace(/"t":"hello","v":\d+/, '"t":"hello","v":0') : line}\n`);
  });
if (child.stdout)
  createInterface({ input: child.stdout }).on("line", (line) => {
    if (line.includes('"disposition"') && existsSync(cutAtAnswer)) {
      renameSync(cutAtAnswer, down);
      fail();
    }
    // Each record waits for the ones before it, as on a real line.
    const wait = existsSync(join(folder, "slow")) ? line.length / 1000 : 0;
    arrival = arrival
      .then(() => new Promise<void>((r) => (wait ? setTimeout(r, wait) : r())))
      .then(() => {
        process.stdout.write(`${line}\n`);
      });
  });
setInterval(() => {
  if (existsSync(down)) fail();
}, 50);
