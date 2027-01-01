// Installs the app on a Mac with the command from the README, and opens it. This Mac has no Docker for a real server, so
// one of the test's own gives out the release. RELEASE names the folder with install.sh and the app's archive.
// The test replaces /Applications/Hyperspanner.app.

import assert from "node:assert/strict";
import { execFile, execFileSync, spawnSync } from "node:child_process";
import { createReadStream, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { homedir } from "node:os";
import { join } from "node:path";
import { text } from "node:stream/consumers";
import { after, before, test } from "node:test";
import { promisify } from "node:util";
import { _electron as electron } from "@playwright/test";
import { appInstallCommand } from "../../app/src/main/settings.ts";

const APP = "/Applications/Hyperspanner.app";
const PROGRAM = `${APP}/Contents/MacOS/Hyperspanner`;
const RELEASE = process.env.RELEASE ?? "";
const SETTINGS = join(homedir(), "Library/Application Support/Hyperspanner");

let server: Server;
let address = "";
/** The codes of sign-ins that the server got. */
const codes: string[] = [];

/** The process of the installed app, without its helpers. */
const running = () => spawnSync("pgrep", ["-f", `^${PROGRAM}`], { encoding: "utf8" }).stdout.trim();
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
/** Not with execFileSync, since the server is in this process. */
const install = () => promisify(execFile)("sh", ["-c", appInstallCommand(address)]);

async function opened(): Promise<string> {
  for (const end = Date.now() + 30_000; !running(); await wait(200))
    assert.ok(Date.now() < end, "the app does not open");
  await wait(5000); // macOS ends a program that it does not trust soon after its start
  const pid = running();
  assert.match(pid, /^\d+$/);
  return pid;
}

before(async () => {
  assert.ok(process.env.CI, "this test replaces the installed app, so it only runs in CI");
  server = createServer(async (req, res) => {
    if (req.url === "/install.sh")
      res.end(readFileSync(join(RELEASE, "install.sh"), "utf8").replaceAll("@SERVER@", address));
    else if (req.url === "/release/hyperspanner-mac-arm64.tar.gz")
      createReadStream(join(RELEASE, "hyperspanner-mac-arm64.tar.gz")).pipe(res);
    else {
      if (req.url === "/login/token") codes.push(JSON.parse(await text(req)).code);
      res.writeHead(403).end('{"code":"bad_code","error":"The server got the code."}');
    }
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  address = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

after(() => {
  server?.close();
});

test("the command installs an app that opens and knows its server, and replaces it while it runs", async () => {
  assert.ok(!existsSync(APP));
  mkdirSync(SETTINGS, { recursive: true });
  writeFileSync(join(SETTINGS, "settings.json"), '{"machine": "devbox"}\n'); // from phase 1
  await install();
  const first = await opened();
  execFileSync("codesign", ["--verify", "--deep", "--strict", APP], { stdio: "inherit" });
  assert.deepEqual(JSON.parse(readFileSync(join(SETTINGS, "settings.json"), "utf8")), { server: address });

  await install();
  assert.notEqual(await opened(), first);
  execFileSync("pkill", ["-f", `^${PROGRAM}`]);
  while (running()) await wait(100);
});

test("the installed app signs in to that server, and macOS hands it the code", async () => {
  const app = await electron.launch({ executablePath: PROGRAM });
  // In place of the browser.
  await app.evaluate(({ shell }) => {
    shell.openExternal = async () => {};
  });
  const page = await app.firstWindow();
  await page.getByText(address).waitFor();
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByText("Go on in your browser").waitFor();
  execFileSync("open", ["hyperspanner://signin?code=the-code"]);
  await page.getByText("The server got the code.").waitFor();
  assert.deepEqual(codes, ["the-code"]);
  await app.close();
});
