import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, test } from "./machine.ts";
import type { Network } from "./proxy.ts";
import { DONE, run } from "./run.ts";
import { expectTimeline, noConnection, screenshot, send, sessions, startSession, status } from "./window.ts";

const SCENARIO = {
  prompts: [
    {
      match: "^ask",
      steps: [
        {
          dialog: { method: "confirm", title: "Delete it?", message: "rm -rf build" },
          // biome-ignore lint/suspicious/noThenProperty: the fake pi's scenario names it so
          then: { "*": [{ assistant: { text: "{answer}" } }] },
        },
      ],
    },
  ],
  default: [{ assistant: { text: "Fine." } }],
};

const lost = (page: Page) => page.getByRole("list", { name: "Machines without a connection" }).getByRole("listitem");
const dialog = (page: Page) => page.getByRole("dialog");

/** An app with the machines "devbox" and "workshop". The network is the one of the second. */
async function open(first: Machine, second: Machine): Promise<[Page, Network]> {
  const page = await first.open();
  const network = await second.joinBeside(first, "workshop");
  await page.getByRole("button", { name: "New session" }).click();
  await expect(dialog(page).getByRole("option", { name: "workshop", exact: true })).toBeAttached();
  await page.keyboard.press("Escape");
  return [page, network];
}

test("the sessions of two machines are in one list, and each opens, asks, stops and resumes", async ({ machine }) => {
  const [first, second] = [machine(SCENARIO), machine(SCENARIO)];
  const [page, network] = await open(first, second);
  for (const [m, name, message] of [
    [first, "devbox", "hello"],
    [second, "workshop", "hi"],
  ] as const) {
    await startSession(page, "~/project", name);
    await expect(page.locator(".chat-folder")).toHaveText(`${m.home}/project on ${name}`);
    await send(page, message);
    await expectTimeline(page, [`user: ${message}`, "assistant: Fine."]);
    expect(m.prompts()).toEqual([message]);
  }
  // The newest one comes first.
  await expect(sessions(page)).toHaveText(["hiproject on workshopReady", "helloproject on devboxReady"]);

  for (const [m, title] of [
    [first, "hello"],
    [second, "hi"],
  ] as const) {
    await sessions(page).filter({ hasText: title }).click();
    await send(page, "ask");
    await expect(dialog(page)).toContainText("rm -rf build");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    const before = [`user: ${title}`, "assistant: Fine.", "user: ask", "assistant: true"];
    await expectTimeline(page, before);
    await page.getByRole("button", { name: "Session menu" }).click();
    await page.getByRole("menuitem", { name: "Close" }).click();
    await expect(page.getByText("This session is closed.")).toBeVisible();
    await page.getByRole("button", { name: "Open", exact: true }).click();
    await expect(status(page)).toHaveText("Ready");
    await send(page, "again");
    await expectTimeline(page, [...before, "user: again", "assistant: Fine."]);
    expect(m.prompts()).toEqual([title, "ask", "again"]);
  }
  await screenshot(page, "two-machines");

  // The next session starts where the last one on screen was, in a folder of that machine.
  await page.getByRole("button", { name: "New session" }).click();
  await expect(dialog(page).getByLabel("Machine", { exact: true })).toHaveValue(second.id);
  await expect(page.getByLabel("Folder on the machine")).toHaveValue(`${second.home}/project`);
  await screenshot(page, "new-session");
  await dialog(page).getByLabel("Machine", { exact: true }).selectOption({ label: "devbox" });
  await expect(page.getByLabel("Folder on the machine")).toHaveValue(`${first.home}/project`);

  // While one machine does not answer, the person can go on with the other one.
  network.replace([/"t":"res"/, '"t":"???"']);
  await dialog(page).getByLabel("Machine", { exact: true }).selectOption({ label: "workshop" });
  await dialog(page).getByRole("button", { name: "Start", exact: true }).click();
  await expect(dialog(page).getByRole("button", { name: "Starting…" })).toBeDisabled();
  await dialog(page).getByLabel("Machine", { exact: true }).selectOption({ label: "devbox" });
  await dialog(page).getByRole("button", { name: "Start", exact: true }).click();
  await expect(dialog(page)).toHaveCount(0);
  await expect(page.locator(".chat-folder")).toHaveText(`${first.home}/project on devbox`);
});

test("one machine is cut off: a run on the other goes on, and a message waits for the right machine", async ({
  machine,
}) => {
  test.setTimeout(120_000);
  const [first, second] = [machine(run(60)), machine(SCENARIO)];
  const [page, network] = await open(first, second);
  await startSession(page, "~/project", "workshop");
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await startSession(page, "~/project", "devbox");
  await send(page, "Build it");
  await expect(page.locator('[data-kind="assistant"]')).toContainText("first3 ");

  network.breakOff();
  await expect(lost(page)).toContainText("No connection to “workshop”. Trying again.");
  await expect(lost(page)).toHaveCount(1);
  await expect(noConnection(page)).toHaveCount(0);
  await expect(status(page)).toHaveText("Working");
  await expect(sessions(page).filter({ hasText: "workshop" })).toContainText("Not connected");
  await sessions(page).filter({ hasText: "workshop" }).click();
  await expect(noConnection(page)).toHaveText("No connection to “workshop”. Trying again.");
  await expect(status(page)).toHaveText("Not connected");
  await send(page, "are you there");
  await expect(page.locator('[data-kind="pending"]')).toContainText("The app sends this once it is connected.");
  await screenshot(page, "machine-cut-off");

  await sessions(page).filter({ hasText: "devbox" }).click();
  await expectTimeline(page, DONE, 60_000);
  await expect(status(page)).toHaveText("Ready");
  expect(second.prompts()).toEqual(["hello"]);

  network.restore();
  await expect(lost(page)).toHaveCount(0);
  await expect.poll(() => second.prompts()).toEqual(["hello", "are you there"]);
  await sessions(page).filter({ hasText: "workshop" }).click();
  await expectTimeline(page, ["user: hello", "assistant: Fine.", "user: are you there", "assistant: Fine."]);
  expect(first.prompts()).toEqual(["Build it"]);
});

test("two machines with the same session IDs and files, as after a VM was cloned, are not mixed up", async ({
  machine,
}) => {
  const [first, second] = [machine(SCENARIO), machine(SCENARIO)];
  const texts = ["Fix the parser", "Done."];
  first.savedSession("parser", join(first.home, "project"), "2026-03-01T10:00:00Z", texts);
  // Both machines see the same saved session, under the same path.
  const profile = join(second.home, ".profile");
  writeFileSync(profile, readFileSync(profile, "utf8").replace('$HOME/pi"', `${first.home}/pi"`));
  let [page, network] = await open(first, second);
  await first.makeSession("same");
  await second.makeSession("same");
  const of = (name: string) => sessions(page).filter({ hasText: name });
  await expect(sessions(page)).toHaveCount(2);
  await of("devbox").click();
  await send(page, "to the first");
  await expectTimeline(page, ["user: to the first", "assistant: Fine."]);
  await of("workshop").click();
  await expectTimeline(page, []);
  await send(page, "to the second");
  await expectTimeline(page, ["user: to the second", "assistant: Fine."]);

  // The runner sends its list to the server at most once a second.
  const lastList = () => first.server?.ask(first.token(), "GET", `/api/machines/${second.id}/sessions`);
  await expect.poll(lastList).toMatchObject({ sessions: [{ id: "same" }] });
  // A message waits for the second one, also while the app is closed.
  network.breakOff();
  await expect(noConnection(page)).toBeVisible();
  await send(page, "later");
  await expect(page.locator('[data-kind="pending"]')).toContainText("later");
  await first.quit();
  page = await first.open();
  await expect(of("devbox")).toBeVisible();
  await expect(lost(page)).toContainText("“workshop”");
  await expect(of("workshop")).toContainText("Not connected"); // the server still has its last list
  await of("devbox").click();
  await expectTimeline(page, ["user: to the first", "assistant: Fine."]);
  await send(page, "more");
  await expectTimeline(page, ["user: to the first", "assistant: Fine.", "user: more", "assistant: Fine."]);
  network.restore();
  await expect.poll(() => second.prompts()).toEqual(["to the second", "later"]);
  expect(first.prompts()).toEqual(["to the first", "more"]);

  // The saved session goes on where the person says, also if the other machine has it in its list.
  const resume = async (name: string) => {
    await page.getByRole("button", { name: "Resume…" }).click();
    await dialog(page).getByLabel("Machine", { exact: true }).selectOption({ label: name });
    await dialog(page).getByRole("combobox", { name: "Search the sessions" }).fill("parser");
    await expect(page.locator(".saved-session")).toHaveCount(1);
  };
  await resume("devbox");
  await page.locator(".saved-session").click();
  await expectTimeline(page, ["user: Fix the parser", "assistant: Done."]);
  await expect(page.locator(".chat-folder")).toContainText("on devbox");
  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("menuitem", { name: "Close" }).click();
  await expect(page.getByText("This session is closed.")).toBeVisible();
  await resume("devbox");
  await expect(page.locator(".saved-session")).toContainText("In your list");
  await page.keyboard.press("Escape");
  await resume("workshop");
  await expect(page.locator(".saved-session")).not.toContainText("In your list");
  await screenshot(page, "resume");
  await page.locator(".saved-session").click();
  await expect(page.locator(".chat-folder")).toContainText("on workshop");
  await expectTimeline(page, ["user: Fix the parser", "assistant: Done."]);
  await expect(sessions(page)).toHaveCount(4);
});

test("a machine with another version shows that in its own place, and works once its runner is updated", async ({
  machine,
}) => {
  const [first, second] = [machine(SCENARIO), machine(SCENARIO)];
  const page = await first.open();
  await startSession(page);
  await expect(page.locator(".chat-folder")).toHaveText(`${first.home}/project`); // there is only one machine
  // The first machine is connected already, so only the second one is another.
  first.network.replace([/("t":"welcome","v":)2/, "$11"]);
  const network = await second.joinBeside(first, "workshop");
  await expect(lost(page)).toContainText("The runner on “workshop” has another version than the app.");
  await lost(page).getByRole("button", { name: "What to do" }).click();
  await expect(dialog(page)).toContainText("speaks version 1 of the protocol, and this app speaks version 2");
  await expect(dialog(page).locator(".code pre")).toHaveText(
    `curl -fsSL '${first.server?.address}/install-runner.sh' | sh`,
  );
  await screenshot(page, "other-version");
  await dialog(page).getByRole("button", { name: "Close" }).click();
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);

  first.network.replace(null);
  network.breakOff(); // as the runner does when it restarts for its update
  network.restore();
  await expect(lost(page)).toHaveCount(0);
  await startSession(page, "~/project", "workshop");
  await expect(sessions(page)).toHaveCount(2);

  // The names and the machines in the list follow the changes on the server.
  const ask = (method: string, body?: object) =>
    first.server?.ask(first.token(), method, `/api/machines/${second.id}`, body);
  await ask("PATCH", { name: "attic" });
  await expect(page.locator(".chat-folder")).toContainText("on attic");
  await ask("DELETE");
  await expect(sessions(page)).toHaveCount(1);
  await expect(sessions(page)).toHaveText("helloprojectReady");
});

test("a plugin starts a session on the machine that it names, or on the one of the session on screen", async ({
  machine,
}) => {
  const [first, second] = [machine(SCENARIO), machine(SCENARIO)];
  const [page] = await open(first, second);
  await first.linkPlugin("starter", {
    "plugin.json": '{ "name": "Starter", "api": 2, "app": "index.tsx" }',
    "index.tsx": `import { listMachines, startSession, useSession } from "hyperspanner";
function Starter() {
  const session = useSession();
  const there = async () => startSession("~/project", (await listMachines()).find((m) => m.name === "workshop").id);
  return <><p>{session ? session.machine : "none"}</p>
    <button onClick={there}>There</button><button onClick={() => startSession("~/project")}>Here</button></>;
}
export default (app) => app.addPanel({ id: "starter", title: "Starter", Panel: Starter });`,
  });
  const panel = page.getByRole("tabpanel");
  await startSession(page, "~/project", "devbox");
  await expect(panel).toContainText(first.id);
  await panel.getByRole("button", { name: "There" }).click();
  await expect(panel).toContainText(second.id);
  await panel.getByRole("button", { name: "Here", exact: true }).click();
  await expect(sessions(page).filter({ hasText: "on workshop" })).toHaveCount(2);
  await expect(sessions(page)).toHaveCount(3);
});
