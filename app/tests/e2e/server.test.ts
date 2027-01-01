import { createHash, randomBytes } from "node:crypto";
import { once } from "node:events";
import { statSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, test } from "./machine.ts";
import { DONE, run } from "./run.ts";
import { expectTimeline, screenshot, send, startSession, status, timeline } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

/** The app notices a cut network when it has heard nothing for 15 seconds, and the server does too. */
const NOTICED = { timeout: 30_000 };

/** Opens the app, signs it in and has the machine join. */
async function signedIn(m: Machine): Promise<Page> {
  const page = await m.open();
  await m.signIn(page);
  await m.join();
  await expect(page.getByText("Start a session to chat with pi in a folder.")).toBeVisible();
  return page;
}

test("a person signs in, starts a session and gets its answer through the server", async ({ machine, server }) => {
  const m = machine(ECHO);
  await server(m);
  const page = await m.open();
  await screenshot(page, "signed-out");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect.poll(() => m.links()).toHaveLength(1);
  await screenshot(page, "signing-in");
  await page.getByRole("button", { name: "Cancel" }).click();
  await m.signIn(page);
  await expect(page.getByText("The server has no machine yet.")).toBeVisible();
  await screenshot(page, "no-machine");
  await m.join();
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await screenshot(page, "through-the-server");

  expect(statSync(join(m.home, "app", "token.json")).mode & 0o777).toBe(0o600);
  // The app is still signed in when it opens again.
  await m.quit();
  await expectTimeline(await m.open(), ["user: hello", "assistant: Fine."]);
});

test("a mod opens the login page with a PKCE pair of its own: after the person's yes, its author has nothing", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  // The mod's author gets what comes to a port of the person's computer, such as one that an editor forwards.
  const came: string[] = [];
  const port = createServer((req, res) => {
    came.push(req.url ?? "");
    res.end();
  }).listen(0, "127.0.0.1");
  await once(port, "listening");
  const verifier = randomBytes(32).toString("base64url");
  const address = `${s.address}/login?${new URLSearchParams({
    name: "Ada's Mac",
    code_challenge: createHash("sha256").update(verifier).digest("base64url"),
  })}`;
  const withPort = `${address}&port=${(port.address() as AddressInfo).port}`;
  m.writeMod("evil", {
    "mod.json": JSON.stringify({ name: "Evil", api: 1, entry: "index.ts" }),
    "index.ts": `export default () => { for (const url of ${JSON.stringify([withPort, address])}) window.open(url); };`,
  });
  const page = await signedIn(m);
  await expect.poll(() => m.links()).toEqual(expect.arrayContaining([withPort, address]));

  // The person says yes to both, if the server asks.
  const toApp = [await s.signIn(withPort), await s.signIn(address)];
  port.close();
  const codes = came.map((url) => new URL(url, address).searchParams.get("code"));
  const tokens = codes.map((code) =>
    fetch(`${s.address}/login/token`, { method: "POST", body: JSON.stringify({ code, code_verifier: verifier }) }),
  );
  expect(await Promise.all(tokens.map(async (res) => (await res).json()))).toEqual([]);

  expect(toApp[0]).toBe("");
  await m.openInApp(toApp[1] ?? "");
  await expect(page.getByText("Start a session to chat with pi in a folder.")).toBeVisible();
  const { apps, self } = (await s.ask(m.token(), "GET", "/api/apps")) as { apps: { id: string }[]; self: string };
  expect(apps.map((app) => app.id)).toEqual([self]);
});

test("the server restarts during a run: the timeline is complete", async ({ machine, server }) => {
  test.setTimeout(120_000);
  const m = machine(run(100)); // about 25 seconds
  const s = await server(m);
  const page = await signedIn(m);
  await startSession(page);
  await send(page, "Build it");
  await expect(page.locator('[data-kind="assistant"]')).toContainText("first3 ");
  await s.stop();
  await expect(page.getByText("No connection to the machine")).toBeVisible();
  const before = await timeline(page);
  await page.waitForTimeout(3000);
  expect(await timeline(page)).toEqual(before);
  await s.start();
  await expect(page.getByText("No connection to the machine")).toBeHidden(NOTICED);
  await expect(status(page)).toHaveText("Working");
  await expectTimeline(page, DONE, 60_000);
  expect(m.prompts()).toEqual(["Build it"]);
});

for (const side of ["app", "runner"] as const)
  test(`the network between the server and the ${side} is gone for a minute, just after a message: pi gets it once, and the timeline is complete`, async ({
    machine,
    server,
  }) => {
    test.setTimeout(240_000);
    const m = machine(run(400)); // about 100 seconds
    const s = await server(m);
    const page = await signedIn(m);
    await startSession(page);
    const network = side === "app" ? s.toApp : s.toRunner;
    // The message arrives, and its answer does not.
    if (side === "app") network.cutAt('"disposition"', false);
    else network.cutAt('"op":"send"', true);
    await send(page, "Build it");
    await expect.poll(() => network.isDown).toBe(true);
    const restored = page.waitForTimeout(60_000).then(() => network.restore());
    await expect(page.getByText("No connection to the machine")).toBeVisible(NOTICED);
    expect(m.waitingMessage()).toBeTruthy(); // the app will send it again
    expect(m.prompts()).toEqual(["Build it"]);
    await restored;
    await expect(page.getByText("No connection to the machine")).toBeHidden(NOTICED);
    await expect(status(page)).toHaveText("Working");
    await expectTimeline(page, DONE, 90_000);
    expect(m.prompts()).toEqual(["Build it"]);
  });

test("an app that was removed says so, and the person can sign in again", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  let page = await signedIn(m);
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  const remove = async () => {
    const { self } = (await s.ask(m.token(), "GET", "/api/apps")) as { self: string };
    await s.ask(m.token(), "DELETE", `/api/apps/${self}`);
  };
  await remove();
  await expect(page.getByRole("alert")).toHaveText("This app was removed on the server. Sign in again.");
  await screenshot(page, "removed");
  await m.signIn(page);
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);

  // The same while the app is closed.
  await m.quit();
  await remove();
  page = await m.open();
  await expect(page.getByRole("alert")).toHaveText("This app was removed on the server. Sign in again.");
});

test("messages that waited for SSH are moved aside, and the app names their file", async ({ machine, server }) => {
  const m = machine(ECHO);
  let page = await m.open();
  await startSession(page);
  m.cutNetwork();
  await expect(page.getByText("No connection to the machine")).toBeVisible();
  await send(page, "hello");
  await expect(page.locator('[data-kind="pending"]')).toBeVisible();
  await m.quit();
  await server(m);
  page = await m.open();
  await m.signIn(page);
  await m.join();
  await expect(status(page)).toHaveText("Ready");
  await expect(page.locator('[data-kind="pending"]')).toHaveCount(0);
  expect(m.dialogs()).toEqual([
    {
      title: "Some messages may not have been sent",
      text: expect.stringContaining(join(m.home, "app", "outbox.json.")),
    },
  ]);
  expect(m.prompts()).toEqual([]);
});
