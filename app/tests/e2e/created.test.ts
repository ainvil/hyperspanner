// The machines that the server creates: how the person creates, uses and deletes one, and what shows while it sleeps.
// The fake backend stands in for the real one, and `playCreated` for the machine.

import { writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, test } from "./machine.ts";
import type { TestServer } from "./server.ts";
import {
  expectTimeline,
  machinePage,
  machines,
  openMachine,
  openPanel,
  screenshot,
  send,
  sessions,
  startSession,
  status,
} from "./window.ts";

const SCENARIO = {
  prompts: [
    {
      match: "^pick",
      steps: [
        { assistant: { tools: [{ id: "t1", name: "bash", args: { command: "git branch" } }] } },
        { dialog: { method: "select", title: "Which branch?", options: ["main", "next"] } },
      ],
    },
    { match: "^work", steps: [{ wait: 8000 }, { assistant: { text: "Built." } }] },
  ],
  default: [{ assistant: { text: "Fine." } }],
};

const button = (page: Page, name: string) => machinePage(page).getByRole("button", { name });

/** The app, signed in to a server that has created this machine, with the page of the machine open. */
async function open(
  m: Machine,
  server: (m: Machine, creates: "creates") => Promise<TestServer>,
  after: number | "never" = "never",
): Promise<Page> {
  const s = await server(m, "creates");
  const page = await m.open();
  await m.signIn(page);
  await s.ask(m.token(), "PATCH", "/api/settings", { sleepAfter: after });
  await s.ask(m.token(), "POST", "/api/machines", { name: "box", size: { cpus: 2, memoryMiB: 4096, diskGiB: 32 } });
  m.playCreated();
  await expect((await openMachine(page)).getByRole("status")).toHaveText("Connected");
  return page;
}

test("the person creates a machine, sees each step and why one fails, and starts a session on it", async ({
  machine,
  server,
}) => {
  const m = machine(SCENARIO);
  await server(m, "creates");
  const page = await m.open();
  await m.signIn(page);
  await openPanel(page);
  await page.getByLabel("Name of a new machine").fill("box");
  await page.getByText("Size of a machine that the server creates").click();
  await page.getByLabel("Processors").fill("2");
  await page.getByLabel("Memory in GiB").fill("3");

  // Without an answer set, the stand-in for the dialog says no.
  await page.getByRole("button", { name: "Create…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(m.questions()[0]?.detail).toContain("2 processors, 3072 MiB of memory and 40 GiB of disk");
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();

  m.fault("create made fail always");
  m.answer("Create");
  await page.getByRole("button", { name: "Create…" }).click();
  await expect(machinePage(page)).toContainText("Step 1 of 2: the server creates the machine");
  await expect(machinePage(page)).toContainText("The last step has failed: it failed at made");
  await expect(machines(page)).toContainText("The last step has failed");
  await screenshot(page, "create-failed");

  // The person gives this one up, and creates another.
  m.answer("Delete");
  await button(page, "Delete…").click();
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();
  m.answer("Create");
  await page.getByLabel("Name of a new machine").fill("box2");
  await page.getByRole("button", { name: "Create…" }).click();
  await expect(machinePage(page)).toContainText("The last step has failed");
  // With its short pace, the tests' server soon tries again by itself as well.
  await button(page, "Try again now").click();
  m.fault(null);
  await expect(machinePage(page)).toContainText("Step 2 of 2: the machine starts and installs its runner");
  await expect(machinePage(page)).toContainText("An earlier try has failed: it failed at made");
  await screenshot(page, "create-joining");

  m.playCreated();
  await expect(machinePage(page).getByRole("status")).toHaveText("Connected");
  await expect(machinePage(page)).not.toContainText("failed");
  await expect(machinePage(page)).toContainText("2 processors, 3 GiB of memory, 40 GiB of disk");
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
});

test("the app shows what keeps a machine awake, and its sessions while it sleeps, and a click wakes it", async ({
  machine,
  server,
}) => {
  test.setTimeout(120_000);
  const m = machine(SCENARIO);
  let page = await open(m, server);
  await startSession(page);
  await send(page, "work");
  await openMachine(page);
  await expect(machinePage(page)).toContainText("Kept awake by");
  await expect(machinePage(page)).toContainText("an agent that works in work");
  await screenshot(page, "kept-awake");

  // The person's time for this machine. The tests' server counts a minute as a second.
  await machinePage(page).getByLabel("Goes to sleep").selectOption("after 5 minutes without use");
  await expect(machinePage(page).getByLabel("Goes to sleep")).toHaveValue("5");
  await page.keyboard.press("Escape");
  await expect(machinePage(page)).toHaveCount(0);
  await expectTimeline(page, ["user: work", "assistant: Built."]);
  await expect(machines(page)).toContainText("Asleep");
  await expect(sessions(page)).toContainText("Asleep");
  await expect(page.getByText("“box” is asleep. It wakes up once you")).toBeVisible();
  await expectTimeline(page, ["user: work", "assistant: Built."]);
  await screenshot(page, "asleep");

  // Neither the session that is still on screen nor a start of the app wakes it.
  await m.quit();
  page = await m.open();
  await expect(sessions(page)).toContainText("Asleep");
  await expect(page.getByText("“box” is asleep, and wakes up if you open the session.")).toBeVisible();
  await page.waitForTimeout(3000);
  expect([m.calls("start"), m.backendState()]).toEqual([0, "stopped"]);

  m.fault("start begun slow");
  await sessions(page).click();
  await expect(page.getByText("“box” is waking up. Then the chat shows here.")).toBeVisible();
  await expect(sessions(page)).toContainText("Waking up");
  await screenshot(page, "waking");
  await expectTimeline(page, ["user: work", "assistant: Built."]);
  await expect(status(page)).toHaveText("Ready");
  expect(m.calls("start")).toBe(1);

  // A message wakes it too.
  await expect(sessions(page)).toContainText("Asleep");
  await send(page, "hello");
  await expectTimeline(page, ["user: work", "assistant: Built.", "user: hello", "assistant: Fine."]);
  expect(m.calls("start")).toBe(2);

  await openMachine(page);
  await machinePage(page).getByLabel("Goes to sleep").selectOption("never");
  await button(page, "Shut down").click();
  await expect(machinePage(page).getByRole("status")).toHaveText("Asleep");
  await button(page, "Start").click();
  await expect(machinePage(page).getByRole("status")).toHaveText("Connected");
  await sessions(page).click();
  await expect(status(page)).toHaveText("Ready");
  expect([m.calls("stop"), m.calls("start")]).toEqual([3, 3]);
  expect(m.questions()).toEqual([]);
});

test("a page at a web address wakes the machine and then loads, and a forgotten one does not", async ({
  machine,
  server,
  page,
}) => {
  test.setTimeout(120_000);
  const m = machine(SCENARIO);
  const s = await server(m, "creates");
  const token = await s.signInApp();
  const sleepsAfter = (after: number | "never") => s.ask(token, "PATCH", "/api/settings", { sleepAfter: after });
  await sleepsAfter("never");
  await s.ask(token, "POST", "/api/machines", { name: "box", size: { cpus: 2, memoryMiB: 4096, diskGiB: 32 } });
  m.playCreated();
  const web = createServer((_, res) => res.setHeader("Content-Type", "text/html").end("<h1>It runs</h1>"));
  await new Promise<void>((r) => web.listen(0, "127.0.0.1", r));
  const { port } = web.address() as AddressInfo;
  try {
    const heading = page.getByRole("heading");
    await page.goto(s.webAddress("box", port));
    await page.getByLabel("sub").fill("ada");
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(heading).toHaveText("It runs", { timeout: 30_000 });
    web.closeAllConnections();
    await new Promise((r) => web.close(r));
    await page.reload();
    await expect(heading).toHaveText(`Nothing listens on port ${port}`);

    // This page looks again all the time, and the machine sleeps nevertheless.
    await sleepsAfter(5);
    await expect(heading).toHaveText("The machine is asleep", { timeout: 30_000 });
    await expect(page.getByText("Load the page again to wake “box”.")).toBeVisible();
    await expect.poll(() => m.backendState()).toBe("stopped");
    await page.waitForTimeout(4000);
    expect(m.calls("start")).toBe(0);

    await sleepsAfter("never");
    await new Promise<void>((r) => web.listen(port, "127.0.0.1", r));
    m.fault("start begun slow");
    await page.reload();
    await expect(heading).toHaveText("The machine is waking up");
    await expect(heading).toHaveText("It runs", { timeout: 30_000 });
    expect(m.calls("start")).toBe(1);
  } finally {
    web.close();
  }
});

test("the person answers a question while the machine sleeps, and the agent goes on", async ({ machine, server }) => {
  const m = machine(SCENARIO);
  const page = await open(m, server, 3);
  await startSession(page);
  await send(page, "pick");
  const question = page.getByRole("dialog", { name: "Which branch?" });
  await expect(question).toBeVisible();
  await expect(machines(page)).toContainText("Asleep");
  await expect(sessions(page)).toContainText("Asks a question");
  await screenshot(page, "asleep-question");
  await question.getByRole("button", { name: "next" }).click();
  await expect.poll(() => m.prompts().at(-1)).toContain("next");
  await expect(question).toHaveCount(0);
  await expect(page.locator('[data-kind="assistant"]').last()).toContainText("Fine.");
  expect(m.calls("start")).toBe(1);
});

test("before a machine is deleted, a dialog of the system names what will be lost", async ({ machine, server }) => {
  test.setTimeout(120_000);
  const m = machine(SCENARIO);
  m.makeRepo();
  const page = await open(m, server);
  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  writeFileSync(join(m.home, "project/new.txt"), "");

  await openMachine(page);
  await button(page, "Delete…").click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(m.questions()[0]?.message).toBe("Delete the machine “box” with its whole disk?");
  m.answer("Delete");
  await button(page, "Delete…").click();
  await expect(machinePage(page)).toContainText("The machine is not deleted yet, since something would be lost.");
  await expect(machines(page)).toContainText("Waits for your answer");
  await screenshot(page, "deletion-asks");

  await button(page, "Show what, and delete…").click();
  await expect.poll(() => m.questions()).toHaveLength(3);
  const { message, detail } = m.questions()[2] ?? {};
  expect(message).toBe("Delete “box” and lose this?");
  expect(detail).toContain("The session “hello”\nIts chat is only on this machine.");
  expect(detail).toContain(`${join(m.home, "project")}\nNot committed:\n  ?? new.txt`);
  expect(m.backendState()).toBe("running"); // since the stand-in has said no
  m.answer("Delete and lose it");
  await button(page, "Show what, and delete…").click();
  await expect(machines(page)).toHaveCount(0);
  await expect(machinePage(page)).toHaveCount(0);
  expect(m.backendState()).toBeUndefined();

  await page.getByRole("button", { name: "Archived sessions" }).click();
  const archived = page.getByRole("dialog").getByRole("listitem");
  await expect(archived).toContainText("hello");
  await expect(archived).toContainText("on box, which was deleted");
  await expect(archived.getByRole("button")).toHaveCount(0);
  await screenshot(page, "archived-of-deleted");
});

test("an agent asks for a machine to be deleted, the person says no and then yes, and the agent learns it", async ({
  machine,
  server,
}) => {
  test.setTimeout(120_000);
  const [box, m] = [machine(SCENARIO), machine(SCENARIO)];
  const s = await server(box, "creates");
  m.server = s;
  const page = await m.open();
  await m.signIn(page);
  await m.join();
  await s.ask(m.token(), "PATCH", `/api/machines/${m.id}`, { reachesOthers: true });
  await m.makeSession("tidy");
  // The request names the session by its title, which the host writes once pi has started.
  await expect.poll(() => m.host("tidy").phase, { timeout: 30_000 }).toBe("idle");
  await s.ask(m.token(), "PATCH", "/api/settings", { sleepAfter: "never" });
  const ask = async (tool: string) => JSON.parse(await m.callTool("tidy", tool, { machine: box.id }));

  const created = JSON.parse(await m.callTool("tidy", "create_machine", { name: "box" }));
  expect(created.ready).toBeUndefined();
  box.playCreated();
  await expect.poll(() => box.id).toBe(created.machine);
  await expect.poll(async () => (await ask("get_machine")).ready).toBe(true);
  const row = machinePage(page);
  const button = (name: string) => row.getByRole("button", { name });

  // Nothing would be lost, and the machine still waits for the person.
  await ask("delete_machine");
  const notice = page.getByText("Delete the machine “box”? It stays until you say yes.");
  await expect(notice).toBeVisible(); // wherever the person is
  await screenshot(page, "agent-asks-without-page");
  await page.getByRole("button", { name: "Answer…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(m.questions()[0]?.detail).toContain("The session “Pi” on “devbox” asks you for this.");
  await openMachine(page, "box");
  await expect(row).toContainText("The session Pi on devbox asks you to delete this machine.");
  await expect(row).toContainText("The server has not found anything that would be lost.");
  await expect(row).toContainText("Connected");
  await button("Delete…").click();
  await expect.poll(() => m.questions()).toHaveLength(2);
  expect(m.questions()[1]?.message).toBe("Delete the machine “box” with its whole disk?");
  expect(box.backendState()).toBe("running");
  await button("Keep the machine").click();
  await expect(row).not.toContainText("asks you to delete");
  await expect(notice).toHaveCount(0);
  expect((await ask("get_machine")).deletion).toContain("The person has said no");

  await box.makeSession("one");
  box.makeRepo();
  writeFileSync(join(box.home, "project/new.txt"), "");
  await ask("delete_machine");
  await expect(row).toContainText("Something would be lost.");
  await screenshot(page, "agent-asks-to-delete");
  await button("Show what, and delete…").click();
  await expect.poll(() => m.questions()).toHaveLength(3);
  const { detail } = m.questions()[2] ?? {};
  expect(detail).toContain("on “devbox” asks you for this.");
  expect(detail).toContain(`${join(box.home, "project")}\nNot committed:\n  ?? new.txt`);
  m.answer("Delete and lose it");
  await button("Show what, and delete…").click();
  await expect(row).toHaveCount(0);
  expect(box.backendState()).toBeUndefined();
  await expect(ask("get_machine")).rejects.toThrow("no such machine");
});
