// What the app shows of sessions that other sessions start and write to.

import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, screenshot, send, status } from "./window.ts";

const call = (tool: string, args: object, output: string) => {
  const name = `mcp__hyperspanner__${tool}`;
  return [{ assistant: { tools: [{ name, args }] } }, { tool: { name, output } }];
};
/** Longer than what the app gets of a call's arguments. */
const LONG = "Read the whole parser first. ".repeat(300);
const SCENARIO = {
  prompts: [
    {
      match: "delegate",
      steps: [
        ...call(
          "start_session",
          { folder: "~/project", message: LONG },
          '{"session":"child","note":"A report follows."}',
        ),
        ...call("send_message", { message: LONG, session: "child" }, "Sent."),
        ...call("close_session", { session: "gone" }, "Closed."),
        { assistant: { text: "Delegated." } },
      ],
    },
    { match: "slow", steps: [{ tool: { name: "bash", until: "abort", every: 50 } }] },
  ],
  default: [{ assistant: { text: "Fine." } }],
};

const row = (page: Page, title: string) =>
  page
    .getByRole("navigation")
    .getByRole("listitem")
    .filter({ has: page.locator(".session-title", { hasText: title }) });
const open = (page: Page, title: string) => row(page, title).locator(".session").click();
/** Opens a session that has no title of its own yet. The newest one is the first. */
const openAt = (page: Page, index: number) => page.getByRole("navigation").locator(".session").nth(index).click();
const title = (page: Page) => page.getByRole("heading", { level: 1 });
const card = (page: Page) => page.getByRole("region", { name: "Message of another session" });

test("a started session names its starter, and a message its sender, until they are removed", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await m.makeSession("parent");
  await openAt(page, 0);
  await send(page, "Plan the release");
  await expect(title(page)).toHaveText("Plan the release");
  await expect(page.getByText("Started by")).toHaveCount(0);

  await m.makeSession("child", "parent");
  await m.tell("parent", "child", "Fix the parser");
  const child = row(page, "Fix the parser");
  await expect(child).toContainText("Started by Plan the release");
  const header = page.locator(".chat-header");
  const sender = card(page).getByRole("button", { name: "Plan the release" });
  for (const link of [child, header, card(page)]) {
    await open(page, "Fix the parser");
    await expect(title(page)).toHaveText("Fix the parser");
    await expect(header).toContainText("Started by Plan the release");
    await expectTimeline(page, ["user: From Plan the releaseFix the parser", "assistant: Fine."]);
    await link.getByRole("button", { name: "Plan the release", exact: true }).click();
    await expect(title(page)).toHaveText("Plan the release");
  }
  await expect(card(page)).toHaveCount(0); // the person's own message

  await open(page, "Fix the parser");
  await send(page, "And its tests");
  await expectTimeline(page, [
    "user: From Plan the releaseFix the parser",
    "assistant: Fine.",
    "user: And its tests",
    "assistant: Fine.",
  ]);
  await screenshot(page, "started-by");
  // The next host has the sender from pi's history.
  await m.askRunner({ op: "close", session: "child" });
  await m.askRunner({ op: "open", session: "child" });
  await expect(status(page)).toHaveText("Ready");
  await expect(sender).toBeVisible();

  await m.askRunner({ op: "remove", session: "parent" });
  for (const place of [child, header]) {
    await expect(place).toContainText("Started by an archived or removed session");
    await expect(place.locator(".session-link")).toHaveCount(0);
  }
  await expect(card(page)).toContainText("From Plan the release (archived or removed)");
  await expect(card(page).getByRole("button")).toHaveCount(0);
  await screenshot(page, "starter-removed");
});

test("at the limit of runs, the app says why messages of other sessions do not come until the person writes", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await m.makeSession("parent");
  await m.makeSession("child", "parent");
  const note = page.getByText("takes no messages from other sessions");
  await m.setRuns("child", 99);
  await openAt(page, 0);
  await expect(status(page)).toHaveText("Ready");
  await expect(note).toHaveCount(0);
  await m.tell("parent", "child", "Fix the parser");
  await expect(note).toBeVisible();
  await expect(note).toContainText("once you write a message");
  await screenshot(page, "run-limit");
  await expect(m.tell("parent", "child", "more")).rejects.toThrow("100 runs in a row");
  await send(page, "Go on");
  await expect(note).toHaveCount(0);
  await m.tell("parent", "child", "more");
  await expect(card(page)).toHaveCount(2);
});

test("the cards of the tools for sessions open the session that the call names", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await m.makeSession("parent");
  await m.makeSession("child", "parent");
  await m.tell("parent", "child", "Fix the parser");
  await expect(row(page, "Fix the parser")).toBeVisible();
  await openAt(page, 1);
  await send(page, "delegate");
  await expect(page.getByText("Delegated.")).toBeVisible();
  const tool = (name: string) => page.locator(".card").filter({ hasText: name });
  await expect(tool("Close session")).toContainText("an archived or removed session");
  await screenshot(page, "session-cards");
  for (const name of ["Start session", "Message session"]) {
    await open(page, "delegate");
    await tool(name).getByRole("button", { name: "Fix the parser" }).click();
    await expect(title(page)).toHaveText("Fix the parser");
  }
});

test("the person can remove a queued message of another session, but not edit it", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await m.makeSession("parent");
  await openAt(page, 0);
  await send(page, "slow");
  await expect(status(page)).toHaveText("Working");
  await m.makeSession("child");
  await send(page, "mine");
  const queue = page.getByRole("list", { name: "Queued messages" }).getByRole("listitem");
  await expect(queue).toHaveCount(1);
  await m.tell("child", "parent", "theirs", { mode: "followUp" });
  await expect(queue).toHaveCount(2);
  const theirs = queue.filter({ hasText: "theirs" });
  await expect(theirs).toContainText("From");
  await expect(theirs.getByRole("button")).toHaveAccessibleName("Remove");
  await expect(queue.filter({ hasText: "mine" }).getByRole("button", { name: "Edit" })).toBeVisible();
  await theirs.getByRole("button", { name: "Remove" }).click();
  await expect(queue).toHaveCount(1);
});

test("a report links to the session that it is about, but not if there are several", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  for (const id of ["parent", "one", "two"]) await m.makeSession(id);
  await openAt(page, 2);
  await expect(status(page)).toHaveText("Ready");
  await m.tell("parent", "one", "Fix the parser", { report: true });
  await expect(card(page).getByRole("button", { name: "Fix the parser" })).toBeVisible();
  // What is new while the session is closed comes as one report.
  await m.askRunner({ op: "close", session: "parent" });
  await m.tell("parent", "one", "again", { report: true });
  await m.tell("parent", "two", "Write the docs", { report: true });
  for (const name of ["Fix the parser", "Write the docs"]) await expect(row(page, name)).toContainText("Ready");
  await m.askRunner({ op: "open", session: "parent" });
  const several = card(page).filter({ hasText: "From 2 sessions" });
  await expect(several).toBeVisible();
  await expect(several.getByRole("button")).toHaveCount(0);
  await screenshot(page, "reports");
});
