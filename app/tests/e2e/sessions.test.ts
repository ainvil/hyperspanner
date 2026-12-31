import { expect } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, send, startSession, status } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

test("start, close, open and remove a session", async ({ machine }) => {
  const page = await machine(ECHO).open();
  await page.getByRole("button", { name: "New session" }).click();
  const folder = page.getByLabel("Folder on the machine");
  await folder.fill("~/nowhere");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("does not exist");
  await folder.fill("~/project");
  await page.keyboard.press("Enter");
  await expect(status(page)).toHaveText("Ready");
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  const row = page.getByRole("navigation").getByRole("listitem");
  await expect(row).toContainText("hello"); // the title

  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("menuitem", { name: "Close" }).click();
  await expect(page.getByText("This session is closed.")).toBeVisible();
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await page.getByRole("button", { name: "Open", exact: true }).click();
  await send(page, "again");
  await expectTimeline(page, ["user: hello", "assistant: Fine.", "user: again", "assistant: Fine."]);

  await page.getByRole("button", { name: "New session" }).click();
  await folder.fill("");
  await folder.press("ArrowDown");
  await expect(page.getByRole("option", { name: /\/project$/ })).toBeVisible();
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");

  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("menuitem", { name: "Remove…" }).click();
  await page.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(row).toHaveCount(0);
  await expect(page.getByText("Start a session to chat with pi in a folder.")).toBeVisible();
});

test("two sessions keep their timelines and drafts apart", async ({ machine }) => {
  const page = await machine(ECHO).open();
  const text = page.getByRole("textbox", { name: "Message" });
  await startSession(page);
  await send(page, "one");
  await expectTimeline(page, ["user: one", "assistant: Fine."]);
  await text.fill("a draft\nof two lines");
  await startSession(page);
  await expect(text).toHaveText("");
  await send(page, "two");
  await expectTimeline(page, ["user: two", "assistant: Fine."]);
  await page.getByRole("navigation").getByRole("button", { name: "one" }).click();
  await expectTimeline(page, ["user: one", "assistant: Fine."]);
  await expect(text.locator("p")).toHaveText(["a draft", "of two lines"]);
});

test("a long timeline opens at its end and loads its older items", async ({ machine }) => {
  const steps = Array.from({ length: 320 }, (_, i) => ({ assistant: { text: `Line ${i}.`, chunk: 20, every: 0 } }));
  const m = machine({ default: steps });
  let page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expect(page.getByText("Line 319.")).toBeInViewport();
  await m.quit();
  page = await m.open();
  await expect(page.getByText("Line 319.")).toBeInViewport();
  await expect(async () => {
    await page.locator(".timeline").evaluate((e) => {
      e.scrollTop = 0;
    });
    await expect(page.locator('[data-kind="user"]')).toBeVisible({ timeout: 500 });
  }).toPass();
  await expect(page.getByText("Line 0.", { exact: true })).toBeVisible();
});

test("a person who scrolls up during an answer stays there", async ({ machine }) => {
  const steps = Array.from({ length: 80 }, (_, i) => ({ assistant: { text: `Line ${i}.`, chunk: 20, every: 50 } }));
  const page = await machine({ default: steps }).open();
  await startSession(page);
  await send(page, "hello");
  await expect(page.getByText("Line 30.")).toBeInViewport();
  await page.locator(".timeline").hover();
  await page.mouse.wheel(0, -600);
  const top = () => page.locator(".timeline").evaluate((e) => e.scrollTop);
  await page.waitForTimeout(500);
  const before = await top();
  await expect(status(page)).toHaveText("Ready");
  await page.waitForTimeout(500);
  expect(Math.abs((await top()) - before)).toBeLessThan(5);
});

test("a session of another version is not shown until the person restarts it", async ({ machine }) => {
  const m = machine(ECHO);
  let page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await m.quit();
  m.otherVersion(true);
  page = await m.open();
  await expect(page.getByText("still runs the version that it started with")).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Message" })).toHaveCount(0);
  m.otherVersion(false);
  await page.getByRole("button", { name: "Restart the session" }).click();
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await send(page, "again");
  await expectTimeline(page, ["user: hello", "assistant: Fine.", "user: again", "assistant: Fine."]);
});
