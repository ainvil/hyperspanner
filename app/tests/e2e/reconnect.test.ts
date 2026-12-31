import { expect } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, send, sessionId, startSession, status, timeline } from "./window.ts";

const words = (name: string, n: number) => Array.from({ length: n }, (_, i) => `${name}${i}`).join(" ");
const FIRST = words("first", 40);
const SECOND = words("second", 60);

/** A run with two texts and a tool call between them. `every`: the ms before each of about 200 pieces. */
const run = (every: number) => ({
  default: [
    { assistant: { text: FIRST, chunk: 4, every, tools: [{ name: "bash", args: { command: "make" } }] } },
    { tool: { name: "bash", output: "built" } },
    { assistant: { text: SECOND, chunk: 4, every } },
  ],
});
const DONE = ["user: Build it", `assistant: ${FIRST}`, "tool: $ makebuilt", `assistant: ${SECOND}`];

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

test("the network is gone for a minute during a run: the timeline is complete", async ({ machine }) => {
  test.setTimeout(180_000);
  const m = machine(run(400)); // about 100 seconds
  const page = await m.open();
  await startSession(page);
  await send(page, "Build it");
  await expect(page.locator('[data-kind="assistant"]')).toContainText("first3 ");
  m.cutNetwork();
  await expect(page.getByText("No connection to the machine")).toBeVisible();
  const before = await timeline(page);
  await page.waitForTimeout(60_000);
  expect(await timeline(page)).toEqual(before);
  m.restoreNetwork();
  await expect(page.getByText("No connection to the machine")).toBeHidden();
  await expect(status(page)).toHaveText("Working");
  await expectTimeline(page, DONE, 90_000);
  expect(m.prompts()).toEqual(["Build it"]);
});

test("the network goes after a message is sent and before it is answered: pi gets it once", async ({ machine }) => {
  const m = machine(run(10));
  let page = await m.open();
  await startSession(page);
  m.cutNetworkAtAnswer();
  await send(page, "Build it");
  await expect.poll(() => m.networkIsDown).toBe(true);
  await expect(page.getByText("No connection to the machine")).toBeVisible();
  expect(m.prompts()).toEqual(["Build it"]);
  // A message that never left, and one that waits while the app is closed.
  await send(page, "And test it");
  await expect(page.locator('[data-kind="pending"]')).toContainText("The app sends this once it is connected.");
  const id = await sessionId(page);
  await m.quit();
  // Pi would take a message that arrives during the run into that run.
  await expect.poll(() => m.host(id).phase, { timeout: 30_000 }).toBe("idle");
  page = await m.open();
  m.restoreNetwork();
  await expectTimeline(page, [...DONE, "user: And test it", ...DONE.slice(1)], 30_000);
  expect(m.prompts()).toEqual(["Build it", "And test it"]);
});

test("the host ends before it answers a message: the app offers to send it again", async ({ machine }) => {
  const m = machine({ default: [{ assistant: { text: "Fine." } }] });
  const page = await m.open();
  await startSession(page);
  const id = await sessionId(page);
  // The host has the ID on disk, but no answer, as if it had ended in between.
  m.cutNetwork();
  await expect(page.getByText("No connection to the machine")).toBeVisible();
  await send(page, "hello");
  await expect(page.locator('[data-kind="pending"]')).toBeVisible();
  m.killHostWith(id, m.waitingMessage());
  m.restoreNetwork();
  await page.getByRole("button", { name: "Open", exact: true }).click();
  await expect(page.getByText("it may not have arrived")).toBeVisible();
  await expect(status(page)).toHaveText("Ready");
  expect(m.prompts()).toEqual([]);
  await page.getByRole("button", { name: "Send again" }).click();
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  expect(m.prompts()).toEqual(["hello"]);
});
