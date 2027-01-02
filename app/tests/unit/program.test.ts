import { spawn } from "node:child_process";
import { once } from "node:events";
import { join } from "node:path";
import { createInterface } from "node:readline";
import type { Readable } from "node:stream";
import { expect, test } from "vitest";
import { startProgram } from "../e2e/program.ts";

/** A program that prints its process ID, and then runs for a minute. */
const SLEEP = ["-c", "echo $$; exec sleep 60"];

const firstLine = async (out: Readable) => Number((await once(createInterface({ input: out }), "line"))[0]);

function runs(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

test("`stop` ends the program", async () => {
  const { stdout, stop } = startProgram("sh", SLEEP);
  const pid = await firstLine(stdout);
  expect(runs(pid)).toBe(true);
  await stop();
  expect(runs(pid)).toBe(false);
});

// A kill of the group is what a terminal or a tool does to all of a run.
for (const whole of [false, true])
  test(`a kill of ${whole ? "the process group of the test program" : "the test program"} ends the program too`, async () => {
    const start = `
      const { startProgram } = await import(process.argv[1]);
      startProgram("sh", JSON.parse(process.argv[2])).stdout.pipe(process.stdout);`;
    const args = [join(import.meta.dirname, "../e2e/program.ts"), JSON.stringify(SLEEP)];
    const killed = spawn(process.execPath, ["--input-type=module", "--eval", start, "--", ...args], {
      detached: true,
      stdio: ["ignore", "pipe", "inherit"],
    });
    const pid = await firstLine(killed.stdout);
    expect(runs(pid)).toBe(true);
    process.kill((whole ? -1 : 1) * (killed.pid ?? 0), "SIGKILL");
    try {
      await expect.poll(() => runs(pid), { timeout: 4000 }).toBe(false);
    } finally {
      if (runs(pid)) process.kill(pid);
    }
  });
