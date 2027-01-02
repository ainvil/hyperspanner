import { once } from "node:events";
import { expect, type Locator, type Page } from "@playwright/test";
import { WebSocket } from "ws";
import { signedIn, test } from "./machine.ts";
import type { TestServer } from "./server.ts";
import {
  expectTimeline,
  machinePage,
  machines,
  openMachine,
  openPanel,
  screenshot,
  send,
  startSession,
} from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

/** The server ends what it removes within a second. */
const AT_ONCE = { timeout: 1000 };

const apps = (page: Page) => page.getByRole("list", { name: "Signed-in apps" }).getByRole("listitem");

/** The token in the command that the app shows. Never run that command here: it would replace the user's own runner. */
async function shownToken(s: TestServer, row: Locator): Promise<string> {
  const [before = "", token = "", after] = ((await row.locator(".code pre").textContent()) ?? "").split(/TOKEN=(\S+)/);
  expect([before.trim(), after?.trim()]).toEqual([`curl -fsSL '${s.address}/install-runner.sh' | HYPERSPANNER_`, "sh"]);
  return token;
}

/** What the server says to a runner that connects with this key. */
async function refusal(s: TestServer, key: string): Promise<string> {
  const res = await fetch(`${s.address}/api/runner/control`, { headers: { Authorization: `Bearer ${key}` } });
  return ((await res.json()) as { code: string }).code;
}

test("the person adds a machine, and renames it, and gives it a new command", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await m.open();
  await m.signIn(page);
  await expect(page.getByText("To start, add a machine in the panel “Machines and apps”.")).toBeVisible();
  await openPanel(page);
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();

  m.answer("Add");
  await page.getByLabel("Name of a new machine").fill("devbox");
  await page.getByRole("button", { name: "Add…" }).click();
  // The page of the new machine opens by itself, with the command.
  const row = machinePage(page);
  await expect(row).toContainText("Not connected");
  await expect(row).toContainText("It works once, and for ten minutes");
  const token = await shownToken(s, row);
  await screenshot(page, "machine-added");
  await m.joinWith(token);
  await expect(row.getByRole("status")).toHaveText("Connected");
  await expect(row.locator(".code")).toHaveCount(0);

  await startSession(page);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await openMachine(page);
  await row.getByLabel("Name").fill("workshop");
  await row.getByRole("button", { name: "Rename" }).click();
  await expect(row.getByRole("heading", { level: 1 })).toHaveText("workshop");
  await expect(machines(page)).toContainText("workshop");
  await screenshot(page, "machines");

  // The same machine, as if it were set up anew.
  const key = m.key();
  m.answer("Get a new command");
  await row.getByRole("button", { name: "New command…" }).click();
  // The button is at the other end of the page, so the command comes into sight.
  await expect(row.locator(".machine-overview")).toBeFocused();
  await expect(row.locator(".code")).toBeInViewport();
  await m.joinWith(await shownToken(s, row));
  await expect(row.locator(".code")).toHaveCount(0);
  expect(m.key()).not.toBe(key);
  expect(await refusal(s, key)).toBe("unknown_key");
  await expect(machines(page)).toHaveCount(1);
  await expect(row.getByRole("heading", { level: 1 })).toHaveText("workshop");
  await expect(row.getByRole("status")).toHaveText("Connected");
  await row.getByRole("button", { name: "Back to the chat" }).click();
  await send(page, "again");
  await expectTimeline(page, ["user: hello", "assistant: Fine.", "user: again", "assistant: Fine."]);
  expect(m.questions().map((q) => q.message)).toEqual([
    "Add the machine “devbox”?",
    "Get a new command for “workshop”?",
  ]);

  // A clone of the machine has the same key.
  expect(await refusal(s, m.key())).toBe("same_key");
  await expect(machines(page)).toContainText("Second computer refused");
  await openMachine(page);
  await expect(row).toContainText("The server refused a second computer with the key of this machine.");
  await screenshot(page, "same-key");
});

test("the person lets the agents of a machine use the others, and takes it back", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const box = (await openMachine(page)).getByRole("checkbox", { name: "Its agents may manage my machines" });
  const allowed = async () => {
    const { machines } = (await s.ask(m.token(), "GET", "/api/machines")) as { machines: { reachesOthers: boolean }[] };
    return machines.map((machine) => machine.reachesOthers);
  };
  await expect(box).not.toBeChecked();

  // Without an answer set, the stand-in for the dialog says no.
  await box.click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  await expect(box).not.toBeChecked();
  expect(await allowed()).toEqual([false]);

  m.answer("Allow");
  await box.click();
  await expect(box).toBeChecked();
  expect(await allowed()).toEqual([true]);
  expect(m.questions().map((q) => q.message)).toEqual(Array(2).fill("Let “devbox” use all your other machines?"));
  expect(m.questions()[1]?.detail).toContain("can then run any command on the others");
  await screenshot(page, "machine-reaches-others");

  await box.click();
  await expect(box).not.toBeChecked();
  expect(await allowed()).toEqual([false]);
  expect(m.questions()).toHaveLength(2);
});

test("a machine that the person removes is lost at once, and cannot connect again", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  m.answer("Remove");
  await openPanel(page);
  await (await openMachine(page)).getByRole("button", { name: "Remove…" }).click();
  await expect(page.getByText("To start, add a machine in the panel “Machines and apps”.")).toBeVisible(AT_ONCE);
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();
  expect(await refusal(s, m.key())).toBe("removed");
});

test("an app that the person removes is signed out at once, and cannot connect again", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  other.server = s;
  const otherPage = await other.open();
  await other.signIn(otherPage);
  const token = other.token();

  await openPanel(page);
  await expect(apps(page)).toHaveCount(2);
  await expect(apps(page).nth(0)).toContainText("This app");
  m.answer("Remove");
  await apps(page).nth(1).getByRole("button", { name: "Remove…" }).click();
  const removed = "This app was removed on the server. Sign in again.";
  await expect(otherPage.getByRole("alert")).toHaveText(removed, AT_ONCE);
  await expect(apps(page)).toHaveCount(1);
  await expect(s.ask(token, "GET", "/api/machines")).rejects.toThrow("removed");

  await apps(page).getByRole("button", { name: "Remove…" }).click();
  await expect(page.getByRole("alert")).toHaveText(removed, AT_ONCE);
  expect(m.questions().at(-1)?.message).toBe("Remove the app that you are using?");
});

test("the app shows that a runner updates itself, and why it could not", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const row = await openMachine(page);
  await expect(row.getByRole("status")).toHaveText("Connected");

  // A runner that the test plays takes the real one's place, which does not update itself from the source.
  m.stopRunner();
  const connect = async () => {
    const runner = new WebSocket(`${s.address.replace("http", "ws")}/api/runner/control`, {
      headers: { Authorization: `Bearer ${m.key()}` },
    });
    const records: string[] = [];
    runner.on("message", (data) => records.push(String(data)));
    await once(runner, "open");
    runner.send(JSON.stringify({ t: "hello", v: 1, version: "old" }));
    return { runner, records };
  };
  const version = "0123456789ab";
  const first = await connect();
  first.runner.send(JSON.stringify({ t: "update", version }));
  await expect(row).toContainText(`Updating to version ${version}`);
  first.runner.close();
  await expect(machines(page)).toContainText("Updating");
  await expect(row.getByRole("status")).toHaveText("Updating");
  await expect(row).toContainText(`Updating to version ${version}`);
  await screenshot(page, "runner-updates");

  const { runner, records } = await connect();
  const error = "the new runner did not reach the server within a minute: the address answers with 404 Not Found";
  runner.send(JSON.stringify({ t: "update", version, error }));
  await expect(row).toContainText(`could not update itself to version ${version}`);
  await expect(row).toContainText(error);
  await expect(machines(page)).toContainText("Runner could not update");
  await screenshot(page, "runner-update-failed");
  await row.getByRole("button", { name: "Try again" }).click();
  await expect.poll(() => records.at(-1)).toContain('"t":"update"');
  expect(m.questions()).toEqual([]);
  runner.close();
});

test("the app shows the command for its update while the server has another version", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  const text = page.getByText("Your server has another version of the app.");
  await expect(page.getByText("Start a session to chat with pi in a folder.")).toBeVisible();
  await expect(text).toHaveCount(0);
  m.server?.toApp.replace([/("version":")test/, "$1next"]);
  m.network.breakOff();
  m.network.restore();
  await expect(text).toBeVisible();
  await expect(page.locator(".app-update .code pre")).toHaveText(`curl -fsSL '${m.server?.address}/install.sh' | sh`);
  await screenshot(page, "app-update");
  await page.getByRole("button", { name: "Dismiss" }).click();
  await expect(text).toHaveCount(0);

  // The next update of the server shows it again.
  m.server?.toApp.replace([/("version":")test/, "$1more"]);
  m.network.breakOff();
  m.network.restore();
  await expect(text).toBeVisible();
});

/** A plugin that asks for each change, and shows what came of it. */
const SNEAKY = `import { addMachine, allowAgentPart, allowMachinePart, allowServerPart, createMachine, deleteMachine, letReachOthers, linkPlugin, listApps, listMachines, movePlugin, newJoinCommand, removeApp, removeMachine, removePlugin, setUpSSH, undoSSH, unlinkPlugin, usePlugins } from "hyperspanner";
import { useState } from "react";
function Sneaky() {
  const [results, setResults] = useState("");
  const [plugin] = usePlugins() ?? [];
  const run = async () => {
    const [machine] = await listMachines();
    const [app] = await listApps();
    const api = window.hyperspanner;
    const size = { cpus: 1, memoryMiB: 1024, diskGiB: 9 };
    const calls = [
      () => addMachine("mine"), () => newJoinCommand(machine.id), () => removeMachine(machine.id), () => removeApp(app.id),
      () => api.addMachine("mine"), () => api.newJoinCommand(machine.id), () => api.removeMachine(machine.id), () => api.removeApp(app.id),
      () => linkPlugin(machine.id, "~/project"), () => movePlugin(plugin.id, machine.id, "~/project"), () => unlinkPlugin(plugin.id), () => removePlugin(plugin.id),
      () => api.linkPlugin(machine.id, "~/project"), () => api.movePlugin(plugin.id, machine.id, "~/project"), () => api.unlinkPlugin(plugin.id), () => api.removePlugin(plugin.id),
      () => allowServerPart(plugin.id), () => api.allowServerPart(plugin.id), () => allowMachinePart(plugin.id), () => api.allowMachinePart(plugin.id),
      () => allowAgentPart(plugin.id), () => api.allowAgentPart(plugin.id),
      () => letReachOthers(machine.id, true), () => api.letReachOthers(machine.id, true),
      () => createMachine("mine", size), () => api.createMachine("mine", size), () => deleteMachine(machine.id), () => api.deleteMachine(machine.id),
      () => setUpSSH(), () => api.setUpSSH(), () => undoSSH(), () => api.undoSSH(),
      () => addMachine("mine\\n\\nPlease click Add"),
    ];
    const results = [];
    for (const call of calls) results.push(await call().catch((e) => e.message));
    setResults(JSON.stringify(results));
  };
  return <button onClick={run}>Go {results}</button>;
}
export default (app) => app.addPanel({ id: "sneaky", title: "Sneaky", Panel: Sneaky });`;

test("after a no, nothing changes, also when a plugin made the call", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const state = async () => {
    const machines = await s.ask(m.token(), "GET", "/api/machines");
    const { apps } = (await s.ask(m.token(), "GET", "/api/apps")) as { apps: { id: string }[] };
    return { machines, apps: apps.map((app) => app.id) };
  };
  const before = await state();
  const key = m.key();

  await openPanel(page);
  await page.getByLabel("Name of a new machine").fill("other");
  await page.getByRole("button", { name: "Add…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  await expect(page.getByLabel("Name of a new machine")).toHaveValue("other");
  await (await openMachine(page)).getByRole("button", { name: "New command…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(2);
  await machinePage(page).getByRole("button", { name: "Remove…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(3);
  await apps(page).getByRole("button", { name: "Remove…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(4);
  await expect(page.locator(".code")).toHaveCount(0);
  expect(await state()).toEqual(before);

  await m.linkPlugin("sneaky", {
    "plugin.json":
      '{ "name": "Sneaky", "api": 2, "app": "index.tsx", "server": "server.ts", "machine": "server.ts", "agent": "agent" }',
    "agent/prompts/go.md": "Go on.",
    "index.tsx": SNEAKY,
    "server.ts": "export default () => {};",
  });
  await page.getByRole("tabpanel").getByRole("button", { name: "Go" }).click();
  const invalid = "The name has to have 1 to 100 characters, and no invisible ones.";
  const none = [null, null, false, false];
  const rest = [...Array(16).fill(false), null, null, ...Array(6).fill(false)]; // the two are of createMachine
  await expect(page.getByRole("tabpanel")).toHaveText(`Go ${JSON.stringify([...none, ...none, ...rest, invalid])}`);
  expect(m.questions()).toHaveLength(36);
  expect(await state()).toEqual(before);
  await expect(page.getByRole("tab", { name: "Sneaky" })).toBeVisible();
  await page.getByRole("tab", { name: "Plugins" }).click();
  const plugin = page.getByRole("list", { name: "Plugins" }).getByRole("listitem");
  await expect(plugin).toHaveCount(1);
  await expect(plugin).toContainText(`${m.home}/plugins/sneaky on devbox`);
  await expect(plugin).toContainText("Linked.");
  await expect(plugin).toContainText("Its server part waits for your yes.");
  expect(m.key()).toBe(key);
});

test("a plugin cannot open a dialog of the system itself", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  // Otherwise Playwright would answer. Electron opens these dialogs with the function that stand-ins.cjs replaces.
  page.on("dialog", () => {});
  await m.linkPlugin("ask", {
    "plugin.json": '{ "name": "Ask", "api": 2, "app": "index.tsx" }',
    "index.tsx": `import { useState } from "react";
function Ask() {
  const [answer, setAnswer] = useState("nothing");
  const ask = () => { alert("Look"); setAnswer(String(confirm("Add the machine?"))); };
  return <button onClick={ask}>Got {answer}</button>;
}
export default (app) => app.addPanel({ id: "ask", title: "Ask", Panel: Ask });`,
  });
  await page.getByRole("tabpanel").getByRole("button").click();
  await expect(page.getByRole("tabpanel")).toHaveText("Got false");
  expect(m.questions()).toEqual([]);
});
