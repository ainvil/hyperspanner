import { expect } from "@playwright/test";
import { test } from "./machine.ts";
import { DONE, run } from "./run.ts";
import { expectTimeline, noConnection, send, sessionId, startSession, status, timeline } from "./window.ts";

test("the app closes during a run and opens again: the timeline is complete", async ({ machine }) => {
  const m = machine(run(60));
  let page = await m.open();
  await startSession(page);
  await send(page, "Build it");
  await expect(page.locator('[data-kind="assistant"]')).toContainText("first3 ");
  await m.quit();

  page = await m.open();
  await expect(status(page)).toHaveText("Working");
  expect((await timeline(page)).at(-1)).not.toContain("second59");
  await expectTimeline(page, DONE, 30_000);
  await expect(status(page)).toHaveText("Ready");
  expect(m.prompts()).toEqual(["Build it"]);
});

test("the network goes after a message is sent and before it is answered: pi gets it once", async ({ machine }) => {
  const m = machine(run(10));
  let page = await m.open();
  await startSession(page);
  m.network.cutAt('"disposition"', false);
  await send(page, "Build it");
  await expect.poll(() => m.network.isDown).toBe(true);
  await expect(noConnection(page)).toBeVisible({ timeout: 30_000 }); // after 15 seconds
  expect(m.prompts()).toEqual(["Build it"]);
  // A message that never left, and one that waits while the app is closed.
  await send(page, "And test it");
  // "Build it" is pending too if the network went before the app got it back in the timeline.
  const pending = page.locator('[data-kind="pending"]').filter({ hasText: "And test it" });
  await expect(pending).toContainText("The app sends this once it is connected.");
  const id = await sessionId(page);
  await m.quit();
  // Pi would take a message that arrives during the run into that run.
  await expect.poll(() => m.host(id).phase, { timeout: 30_000 }).toBe("idle");
  page = await m.open();
  m.network.restore();
  await expectTimeline(page, [...DONE, "user: And test it", ...DONE.slice(1)], 30_000);
  expect(m.prompts()).toEqual(["Build it", "And test it"]);
});

test("the host ends before it answers a message: the app offers to send it again", async ({ machine }) => {
  const m = machine({ default: [{ assistant: { text: "Fine." } }] });
  const page = await m.open();
  await startSession(page);
  const id = await sessionId(page);
  // The host has the ID on disk, but no answer, as if it had ended in between.
  m.network.breakOff();
  await expect(noConnection(page)).toBeVisible();
  await send(page, "hello");
  await expect(page.locator('[data-kind="pending"]')).toBeVisible();
  m.killHostWith(id, m.waitingMessage());
  m.network.restore();
  await page.getByRole("button", { name: "Open", exact: true }).click();
  await expect(page.getByText("it may not have arrived")).toBeVisible();
  await expect(status(page)).toHaveText("Ready");
  expect(m.prompts()).toEqual([]);
  await page.getByRole("button", { name: "Send again" }).click();
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  expect(m.prompts()).toEqual(["hello"]);
});
