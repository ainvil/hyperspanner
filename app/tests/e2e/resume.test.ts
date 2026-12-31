import { spawn } from "node:child_process";
import { rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, test } from "./machine.ts";
import { expectTimeline, send, startSession, status, timeline } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };
const TALK = ["Fix the parser", "The tokenizer drops a comma.", "Then add a test", "I added one for commas."];
const TALK_ITEMS = TALK.map((text, i) => `${i % 2 ? "assistant" : "user"}: ${text}`);

function savedSessions(m: Machine) {
  const project = join(m.home, "project");
  return {
    parser: m.savedSession("parser", project, "2026-03-01T10:00:00Z", TALK),
    docs: m.savedSession("docs", project, "2026-03-02T10:00:00Z", ["Write a page", "Done."], "Docs of the runner"),
    gone: m.savedSession("gone", join(m.home, "removed"), "2026-03-03T10:00:00Z", ["Try an idea", "It works."]),
  };
}

const search = (page: Page) => page.getByRole("combobox", { name: "Search the sessions" });
const options = (page: Page) => page.getByRole("option");
const rows = (page: Page) => page.getByRole("navigation").getByRole("listitem");

test("find a session by a word from a message, and open it with its whole timeline", async ({ machine }) => {
  const m = machine(ECHO);
  savedSessions(m);
  const page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);

  await page.getByRole("button", { name: "Resume…" }).click();
  await expect(search(page)).toBeFocused();
  await expect(options(page)).toHaveCount(4);
  await expect(options(page).nth(0)).toContainText("In your list");
  await expect(options(page).nth(2)).toContainText("Docs of the runner");
  await page.keyboard.type("no such words");
  await expect(page.getByText("No session has all of these words.")).toBeVisible();
  await search(page).fill("tokenizer");
  await expect(options(page)).toHaveCount(1);
  await expect(options(page).locator("mark")).toHaveText("tokenizer");
  // Enter right after the last key opens what the words find, not a row of the search before.
  await search(page).fill("");
  await expect(options(page)).toHaveCount(4);
  await page.keyboard.type("tokenizer");
  await page.keyboard.press("Enter");
  await expect(search(page)).toBeHidden();
  await expectTimeline(page, TALK_ITEMS);
  await expect(page.getByRole("heading", { name: "Fix the parser" })).toBeVisible();
  await expect(rows(page)).toHaveCount(2);

  // The person can type at once, and the session before is as it was.
  await expect(page.getByRole("textbox", { name: "Message" })).toBeFocused();
  await page.keyboard.type("go on");
  await page.keyboard.press("Enter");
  await expectTimeline(page, [...TALK_ITEMS, "user: go on", "assistant: Fine."]);
  await rows(page).getByRole("button", { name: "hello" }).click();
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
});

test("a session that is in the app's list opens there, also a closed one", async ({ machine }) => {
  const m = machine(ECHO);
  savedSessions(m);
  const page = await m.open();
  const resume = async (word: string) => {
    await page.getByRole("button", { name: "Resume…" }).click();
    await page.keyboard.type(word);
    await expect(options(page)).toHaveCount(1);
    await options(page).click();
    await expect(search(page)).toBeHidden();
  };
  await resume("tokenizer");
  await expectTimeline(page, TALK_ITEMS);
  await resume("runner");
  await expectTimeline(page, ["user: Write a page", "assistant: Done."]);
  await resume("tokenizer");
  await expectTimeline(page, TALK_ITEMS);
  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("menuitem", { name: "Close" }).click();
  await expect(page.getByText("This session is closed.")).toBeVisible();
  await resume("tokenizer");
  await expect(status(page)).toHaveText("Ready");
  await expectTimeline(page, TALK_ITEMS);
  await expect(rows(page)).toHaveCount(2);
});

test("a session that another program has open names it, and opens once it is free", async ({ machine }) => {
  const m = machine(ECHO);
  const { parser } = savedSessions(m);
  const other = spawn("sleep", ["600"]);
  try {
    const lock = `${parser}.herdr-chat.lock`;
    writeFileSync(lock, JSON.stringify({ pid: other.pid, chat: null, terminal: null, startedAt: Date.now() }));
    const page = await m.open();
    await page.getByRole("button", { name: "Resume…" }).click();
    await page.keyboard.type("tokenizer");
    await options(page).click();
    await expect(page.getByText(`open in pi in a terminal (process ${other.pid})`)).toBeVisible();
    await expect(status(page)).toHaveText("Open in another program");
    await expect(rows(page)).toContainText("Fix the parser");
    await expect(page.getByRole("textbox", { name: "Message" })).toHaveCount(0);
    const again = page.getByRole("button", { name: "Check again" });
    await expect(again).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.getByText("This session is still open in pi")).toBeVisible();
    expect(await timeline(page)).toEqual([]);
    rmSync(lock);
    await again.click();
    await expectTimeline(page, TALK_ITEMS);
    await expect(status(page)).toHaveText("Ready");
  } finally {
    other.kill();
  }
});

test("the list says why a session cannot open, and works with the keyboard", async ({ machine }) => {
  const m = machine(ECHO);
  savedSessions(m);
  const page = await m.open();
  await page.getByRole("button", { name: "Resume…" }).click();
  await expect(options(page)).toHaveCount(3);
  await page.keyboard.press("Enter");
  await expect(page.getByRole("alert")).toContainText("removed does not exist");
  await expect(rows(page)).toHaveCount(0);
  await page.keyboard.press("ArrowDown");
  await expect(options(page).nth(1)).toHaveAttribute("data-highlighted");
  await page.keyboard.type("x");
  await page.keyboard.press("Escape");
  await expect(search(page)).toBeHidden();
  await expect(page.getByRole("button", { name: "Resume…" })).toBeFocused();
});

test("the command /resume opens the same list, and Escape goes back to the text box", async ({ machine }) => {
  const m = machine(ECHO);
  savedSessions(m);
  const page = await m.open();
  await startSession(page);
  const box = page.getByRole("textbox", { name: "Message" });
  await box.press("/");
  await page.keyboard.type("res");
  await page.keyboard.press("Enter");
  await expect(search(page)).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(search(page)).toBeHidden();
  await expect(box).toBeFocused();
  await expect(box).toHaveText("");
  await page.keyboard.type("/resume");
  await page.keyboard.press("Enter");
  await expect(search(page)).toBeFocused();
  await page.keyboard.type("tokenizer");
  await expect(options(page)).toHaveCount(1);
  await page.keyboard.press("Enter");
  await expectTimeline(page, TALK_ITEMS);
  await expect(rows(page)).toHaveCount(2);
  await expect(box).toBeFocused();
});
