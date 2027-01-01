// Installs the app with install.sh on a Mac, and opens it. A program in the place of ssh stands for the other machine:
// it only takes the archive, and joins the app to a runner on this Mac, which cannot start a chat host.
// RELEASE names the folder with install.sh and both archives. The test replaces /Applications/Hyperspanner.app.

import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { homedir } from "node:os";
import { join } from "node:path";
import { text } from "node:stream/consumers";
import { after, before, test } from "node:test";
import { _electron as electron } from "@playwright/test";
import { localInstaller, stubSsh } from "./stand-ins.ts";

const APP = "/Applications/Hyperspanner.app";
const PROGRAM = `${APP}/Contents/MacOS/Hyperspanner`;
const RELEASE = process.env.RELEASE ?? "";

const dir = mkdtempSync("/tmp/hs-"); // a socket's path has little room
const runner = join(dir, "hyperspanner-runner");
let serving: ReturnType<typeof spawn> | undefined;

/** The process of the installed app, without its helpers. */
const running = () => spawnSync("pgrep", ["-f", `^${PROGRAM}`], { encoding: "utf8" }).stdout.trim();
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

function install(): void {
  execFileSync("sh", [join(dir, "install.sh"), "devbox"], { stdio: "inherit" });
}

async function opened(): Promise<string> {
  for (const end = Date.now() + 30_000; !running(); await wait(200))
    assert.ok(Date.now() < end, "the app does not open");
  await wait(5000); // macOS ends a program that it does not trust soon after its start
  const pid = running();
  assert.match(pid, /^\d+$/);
  return pid;
}

before(() => {
  assert.ok(process.env.CI, "this test replaces the installed app, so it only runs in CI");
  execFileSync("go", ["build", "-o", runner, "./runner/cmd/hyperspanner-runner"], {
    cwd: join(import.meta.dirname, "../.."),
    stdio: "inherit",
  });
  localInstaller(RELEASE, join(dir, "install.sh"));
  serving = spawn(runner, ["serve", "--state-dir", join(dir, "state")], { stdio: "inherit" });
  stubSsh(
    dir,
    `case "$*" in
*hyperspanner-runner\\ connect) exec '${runner}' connect --state-dir '${dir}/state' ;;
*) tar -tzf - | grep -q hyperspanner-runner ;;
esac`,
  );
});

after(() => {
  serving?.kill();
  rmSync(dir, { recursive: true, force: true });
});

test("installs an app that opens, and replaces it while it runs", async () => {
  assert.ok(!existsSync(APP));
  install();
  const first = await opened();
  execFileSync("codesign", ["--verify", "--deep", "--strict", APP], { stdio: "inherit" });
  const settings = join(homedir(), "Library/Application Support/Hyperspanner/settings.json");
  assert.deepEqual(JSON.parse(readFileSync(settings, "utf8")), { machine: "devbox" });

  const server = '{"server": "http://127.0.0.1:9"}';
  writeFileSync(settings, server);
  install();
  assert.notEqual(await opened(), first);
  assert.equal(readFileSync(settings, "utf8"), server);
  execFileSync("pkill", ["-f", `^${PROGRAM}`]);
  while (running()) await wait(100);
  writeFileSync(settings, '{"machine": "devbox"}');
});

test("the installed app reaches the runner through ssh", async () => {
  const app = await electron.launch({ executablePath: PROGRAM });
  const page = await app.firstWindow();
  await page.getByText("Start a session to chat with pi in a folder.").waitFor();
  await app.close();
});

test("macOS hands the code of a sign-in to the installed app", async () => {
  const codes: string[] = [];
  const server = createServer(async (req, res) => {
    if (req.url === "/login/token") codes.push(JSON.parse(await text(req)).code);
    res.writeHead(403).end('{"code":"bad_code","error":"The server got the code."}');
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const address = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  const app = await electron.launch({
    executablePath: PROGRAM,
    env: { ...(process.env as Record<string, string>), HYPERSPANNER_SERVER: address },
  });
  // In place of the browser.
  await app.evaluate(({ shell }) => {
    shell.openExternal = async () => {};
  });
  const page = await app.firstWindow();
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByText("Go on in your browser").waitFor();
  execFileSync("open", ["hyperspanner://signin?code=the-code"]);
  await page.getByText("The server got the code.").waitFor();
  assert.deepEqual(codes, ["the-code"]);
  await app.close();
  server.close();
});
