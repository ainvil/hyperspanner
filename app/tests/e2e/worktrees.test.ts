// What the app shows of worktrees, and how the person archives and restores sessions.

import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, screenshot, send, sessionId, startSession, status } from "./window.ts";

const create = (branch: string, answer: { output: string; isError?: boolean }) => {
  const name = "mcp__hyperspanner__create_worktree";
  return [{ assistant: { tools: [{ name, args: { repo: "~/project", branch } }] } }, { tool: { name, ...answer } }];
};
const MADE = JSON.stringify({ path: "/w/project", note: "Change the files there only.", setup: "40 packages\nready" });
const CHANGED = "While the agent worked, files changed in the main checkout /home/me/project: a.ts";
const SCENARIO = {
  prompts: [
    {
      match: "worktrees",
      steps: [
        ...create("fix-y", { output: MADE }),
        ...create("fix-z", { output: "the script setup failed: exit status 3\nno compiler", isError: true }),
        // As host/extension/hyperspanner-worktrees.ts does.
        { ui: { method: "notify", message: CHANGED, notifyType: "warning" } },
        { assistant: { text: "Made." } },
      ],
    },
  ],
  default: [{ assistant: { text: "Fine." } }],
};
/** The chat after the person has sent "hello". */
const HELLO = ["user: hello", "assistant: Fine."];

const rows = (page: Page) => page.getByRole("navigation").locator(".session");
const worktrees = (page: Page) => page.getByRole("list", { name: "Worktrees" }).getByRole("listitem");
const note = (page: Page) => page.locator(".session-note");
const archived = (page: Page) => page.getByRole("dialog").getByRole("listitem");
const openArchived = (page: Page) => page.getByRole("button", { name: "Archived sessions" }).click();
const openMenu = (page: Page) => page.getByRole("button", { name: "Session menu" }).click();
async function archive(page: Page): Promise<void> {
  await openMenu(page);
  await page.getByRole("menuitem", { name: "Archive" }).click();
}

test("the header names the worktrees, the cards show the output of setup, and the chat a changed main checkout", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  m.makeRepo();
  const page = await m.open();
  await startSession(page);
  await expect(worktrees(page)).toHaveCount(0);
  const path = await m.makeWorktree(await sessionId(page), "fix-y");
  await expect(worktrees(page)).toHaveText(["project: fix-y"]);
  await expect(worktrees(page)).toHaveAttribute("title", path);
  m.git(path.slice(m.home.length), "switch", "--quiet", "--create", "other");
  await expect(worktrees(page)).toHaveText(["project: other"]);

  await send(page, "worktrees");
  await expect(page.getByText("Made.")).toBeVisible();
  await expect(page.locator(".notice")).toHaveText(CHANGED);
  const card = (branch: string) => page.locator(".card").filter({ hasText: branch });
  await expect(card("fix-z").locator(".output")).toContainText("no compiler"); // it is open, since the call failed
  await card("fix-y").getByRole("button", { name: "Create worktree" }).click();
  await expect(card("fix-y").locator(".output")).toHaveText("40 packages\nready");
  await screenshot(page, "worktrees");
});

test("the person turns the guard of the main checkouts off for a session, and on again", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  const id = await sessionId(page);
  const off = () => JSON.parse(readFileSync(join(m.state, "sessions", `${id}.json`), "utf8")).guardOff ?? false;
  const guard = page.getByRole("menuitemcheckbox", { name: "Guard the main checkouts" });
  for (const on of [true, false]) {
    await openMenu(page);
    await expect(guard).toHaveAttribute("aria-checked", `${on}`);
    if (on) await screenshot(page, "session-menu");
    await guard.click();
    await expect.poll(off).toBe(on);
  }
});

test("archiving asks before it loses work, and restoring brings the chat and the worktrees back", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  m.makeRepo();
  const page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, HELLO);
  const path = await m.makeWorktree(await sessionId(page), "fix-y");
  writeFileSync(join(path, "new.ts"), "");

  await archive(page);
  await expect.poll(() => m.questions()).toHaveLength(1);
  const [question] = m.questions();
  expect(question?.message).toBe("Archive “hello” and lose work?");
  expect(question?.detail).toContain(`${path}\nNot committed:\n  ?? new.ts`);
  await expect(status(page)).toHaveText("Ready");
  expect(existsSync(join(path, "new.ts"))).toBe(true);
  await send(page, "hello");
  await expectTimeline(page, [...HELLO, ...HELLO]);

  m.answer("Archive and lose it");
  await archive(page);
  await expect(rows(page)).toHaveCount(0);
  expect(existsSync(path)).toBe(false);

  await openArchived(page);
  await expect(archived(page)).toContainText("hello");
  await expect(archived(page)).toContainText("project · project: fix-y");
  await screenshot(page, "archived-sessions");
  await archived(page).getByRole("button", { name: "Restore" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(status(page)).toHaveText("Ready");
  await expect(worktrees(page)).toHaveText(["project: fix-y"]);
  expect(existsSync(path)).toBe(true);
  await send(page, "hello");
  await expectTimeline(page, [...HELLO, ...HELLO, ...HELLO]);
  await openArchived(page);
  await expect(page.getByText("No session is archived.")).toBeVisible();
});

test("if a script fails, the app shows its output, and the person can open, archive and restore the session", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  m.writeScript("archive", "echo the bucket is gone; exit 1");
  const page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, HELLO);
  await archive(page);
  await expect(note(page)).toContainText("the bucket is gone");
  await expect(page.getByText("This session is closed.")).toBeVisible();
  await screenshot(page, "archive-failed");

  await page.getByRole("button", { name: "Open", exact: true }).click();
  await expect(status(page)).toHaveText("Ready");
  await expect(note(page)).toHaveCount(0);
  await archive(page);
  await expect(note(page)).toContainText("the bucket is gone");
  // The script waits, so that the test sees what the app says meanwhile.
  m.writeScript("archive", 'until [ -e "$HOME/go" ]; do sleep 0.1; done');
  await archive(page);
  await expect(page.getByText("The app is archiving this session")).toBeVisible();
  await expect(status(page)).toHaveText("Archiving");
  await expect(note(page)).toHaveCount(0);
  writeFileSync(join(m.home, "go"), "");
  await expect(rows(page)).toHaveCount(0);

  m.writeScript("restore", "echo no network; exit 1");
  await openArchived(page);
  const restore = archived(page).getByRole("button", { name: "Restore" });
  await restore.click();
  await expect(archived(page).getByRole("alert")).toContainText("no network");
  m.writeScript("restore", "");
  await restore.click();
  await expect(status(page)).toHaveText("Ready");
  await expectTimeline(page, HELLO);
});

test("an archived session is deleted for good only after a yes in a dialog of the system", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, HELLO);
  const id = await sessionId(page);
  await archive(page);
  await expect(rows(page)).toHaveCount(0);
  const files = join(m.state, "archive", id);
  expect(existsSync(files)).toBe(true);

  // A plugin cannot do it without the dialog.
  const refusal = await page.evaluate(async () => {
    const session = localStorage.getItem("selected session") ?? "";
    return window.hyperspanner.sessionOp("remove", session).catch(String);
  });
  expect(refusal).toContain("this session is archived");
  expect(m.questions()).toEqual([]);

  await openArchived(page);
  const remove = archived(page).getByRole("button", { name: "Delete" });
  await remove.click();
  await expect.poll(() => m.questions().length).toBe(1);
  expect(m.questions()[0]?.message).toBe("Delete “hello” for good?");
  await expect(remove).toBeEnabled();
  await expect(archived(page)).toHaveCount(1);
  expect(existsSync(files)).toBe(true);
  await screenshot(page, "archived");

  m.answer("Delete");
  await remove.click();
  await expect(page.getByRole("dialog")).toContainText("No session is archived.");
  expect(existsSync(files)).toBe(false);
});

test("a worktree that is not set up after a restore is a warning that stays until the person has read it", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  m.makeRepo();
  const page = await m.open();
  await startSession(page);
  await m.makeWorktree(await sessionId(page), "fix-y");
  await archive(page);
  await expect(rows(page)).toHaveCount(0);
  m.writeScript("setup", "echo no compiler; exit 1");
  await openArchived(page);
  await archived(page).getByRole("button", { name: "Restore" }).click();
  await expect(status(page)).toHaveText("Ready");
  await expect(note(page)).toContainText("no compiler");
  await note(page).getByRole("button", { name: "Dismiss" }).click();
  await expect(note(page)).toHaveCount(0);
});

test("the archived sessions of all machines are in one list, which names the machines", async ({ machine }) => {
  const [first, second] = [machine(SCENARIO), machine(SCENARIO)];
  const page = await first.open();
  await second.joinBeside(first, "workshop");
  for (const m of [first, second]) {
    await m.makeSession("one");
    await expect(rows(page)).toHaveCount(1);
    await m.askRunner({ op: "archive", session: "one" });
    await expect(rows(page)).toHaveCount(0);
  }
  await openArchived(page);
  const places = archived(page).locator(".saved-folder");
  await expect(places).toHaveText(["project on workshop", "project on devbox"]); // the last one first
  await archived(page).filter({ hasText: "on devbox" }).getByRole("button", { name: "Restore" }).click();
  await expect(page.locator(".chat-folder")).toHaveText(`${first.home}/project on devbox`);

  await openArchived(page);
  await expect(archived(page)).toHaveCount(1);
  second.stopRunner();
  await expect(page.getByRole("dialog")).toContainText("“workshop”");
  await expect(archived(page).getByRole("button", { name: "Restore" })).toBeDisabled();
});
