import { statSync } from "node:fs";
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
