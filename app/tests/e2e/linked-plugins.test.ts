import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, signedIn, test } from "./machine.ts";
import type { TestServer } from "./server.ts";
import { screenshot } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

const says = (name: string, text: string) => ({
  "plugin.json": JSON.stringify({ name, api: 2, app: "index.tsx" }),
  "index.tsx": `export default (app) => app.addPanel({ id: "p", title: "${name}", Panel: () => "${text}" });`,
});
const tab = (page: Page, name: string) => page.getByRole("tab", { name, exact: true });
const panel = (page: Page) => page.getByRole("tabpanel");
const rows = (page: Page) => page.getByRole("list", { name: "Plugins" }).getByRole("listitem");

/** Shows the app's own panel with the plugins. */
async function openPlugins(page: Page): Promise<void> {
  const show = page.getByRole("button", { name: "Show the panel" });
  if (await show.isVisible()) await show.click();
  await tab(page, "Plugins").click();
}

/** Another app of the same person. */
async function another(m: Machine, s: TestServer): Promise<Page> {
  m.server = s;
  const page = await m.open();
  await m.signIn(page);
  return page;
}

test("a folder that the person links is a plugin in both apps, also while its machine is off", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const otherPage = await another(machine(ECHO), s);

  // Nothing looks at folders that are not linked.
  m.writePlugin("clock", says("Clock", "one"));
  m.writePlugin("other", says("Other", "not linked"));
  await screenshot(page, "no-plugins-hint");
  await page.getByRole("button", { name: "Open “Plugins”" }).click();
  await expect(page.getByText("To add one, link its folder")).toHaveCount(0);
  await expect(panel(page)).toContainText("You have no plugins. Link the folder of one below");
  await screenshot(page, "no-plugins");

  // A no changes nothing.
  const link = async (folder: string) => {
    await page.getByLabel("Folder of the plugin").fill(folder);
    await page.getByRole("button", { name: "Link…", exact: true }).click();
  };
  await link("~/plugins/clock");
  await expect.poll(() => m.questions()).toMatchObject([{ message: "Link the folder “~/plugins/clock” on “devbox”?" }]);
  await page.waitForTimeout(1000);
  await expect(rows(page)).toHaveCount(0);

  m.answer("Link");
  await link("~/plugins/none");
  await expect(panel(page).getByRole("alert")).toContainText("plugins/none does not exist");
  await link("~/plugins/clock");
  for (const each of [page, otherPage]) await expect(panel(each)).toHaveText("one");
  await expect(panel(page).getByRole("alert")).toHaveCount(0);

  const saved = Date.now();
  m.writePlugin("clock", says("Clock", "two"));
  const shows = (each: Page) => expect(panel(each)).toHaveText("two", { timeout: 2000 });
  await Promise.all([shows(page), shows(otherPage)]);
  expect(Date.now() - saved).toBeLessThan(2000);
  await openPlugins(page);
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page)).toContainText(`${m.home}/plugins/clock on devbox`);
  await expect(rows(page)).toContainText(/Linked\. Last change: .*202\d/);
  await screenshot(page, "plugins");

  // The machine is off, and a third app starts.
  s.toRunner.breakOff();
  const third = await another(machine(ECHO), s);
  await expect(panel(third)).toHaveText("two");
  await expect(panel(otherPage)).toHaveText("two");
  await openPlugins(third);
  await link("~/plugins/other");
  await expect(panel(page).getByRole("alert")).toContainText("not connected");
  await expect(rows(third)).toHaveCount(1);

  // What the person saved meanwhile comes once the machine is back.
  m.writePlugin("clock", says("Clock", "three"));
  s.toRunner.restore();
  await expect(panel(otherPage)).toHaveText("three", { timeout: 20_000 });
  for (const each of [page, otherPage, third]) {
    await expect(tab(each, "Clock")).toHaveCount(1);
    await expect(tab(each, "Other")).toHaveCount(0);
  }
});

test("a runner cannot send the source for a folder that is not linked on its machine", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  const otherPage = await another(other, s);
  await other.join("second");
  await m.linkPlugin("clock", says("Clock", "one"));
  for (const each of [page, otherPage]) await expect(panel(each)).toHaveText("one");

  other.writePlugin("evil", says("Evil", "evil"));
  const evil = execFileSync("tar", ["-c", "-C", join(other.home, "plugins/evil"), "plugin.json", "index.tsx"]);
  const send = async (key: string, folder: string, plugin = "clock") => {
    const query = new URLSearchParams({ folder });
    const res = await fetch(`${s.address}/api/runner/plugins/${plugin}/source?${query}`, {
      method: "PUT",
      headers: { Authorization: `Bearer ${key}` },
      body: evil,
    });
    return res.status === 204 ? "taken" : ((await res.json()) as { code: string }).code;
  };
  const folder = join(m.home, "plugins/clock");
  expect(await send(other.key(), folder)).toBe("no_plugin");
  expect(await send(m.key(), join(m.home, "plugins/other"))).toBe("no_plugin");
  expect(await send(m.key(), folder, "evil")).toBe("no_plugin");
  await s.ask(m.token(), "DELETE", "/api/plugins/clock/link");
  expect(await send(m.key(), folder)).toBe("no_plugin");
  await page.waitForTimeout(1000);
  for (const each of [page, otherPage])
    for (const name of ["Clock", "Evil"]) await expect(tab(each, name)).toHaveCount(0);
});

test("a linked folder runs in place of what the repo has, moves to another machine, and goes when the person removes it", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  const otherPage = await another(other, s);
  await other.join("second");

  // Without a place in the repo, a plugin stops once its link ends.
  await m.linkPlugin("brief", says("Brief", "only linked"));
  await expect(panel(otherPage)).toHaveText("only linked");
  await openPlugins(page);
  m.answer("End the link");
  await rows(page).getByRole("button", { name: "End the link…" }).click();
  for (const each of [page, otherPage]) await expect(tab(each, "Brief")).toHaveCount(0);

  // One whose first build fails is in the list, with its error.
  await m.linkPlugin("clock", { ...says("Clock", "one"), "index.tsx": "export default (" });
  await openPlugins(page);
  await expect(rows(page)).toContainText("No build yet");
  await expect(rows(page)).toContainText("index.tsx:1:16");
  await screenshot(page, "plugin-without-a-build");
  m.writePlugin("clock", says("Clock", "one"));
  await expect(panel(otherPage)).toHaveText("one");

  // The branch main of the repo gets the plugin. The folder goes on until its link ends.
  await m.acceptPlugin("clock", says("Clock", "from main"));
  await page.waitForTimeout(1000);
  await expect(panel(otherPage)).toHaveText("one");
  await openPlugins(page);
  m.answer("End the link");
  await rows(page).getByRole("button", { name: "End the link…" }).click();
  await expect(rows(page)).toContainText("Not linked");
  await screenshot(page, "plugin-from-main");
  m.writePlugin("clock", says("Clock", "two"));
  await page.waitForTimeout(1500);
  await expect(panel(otherPage)).toHaveText("from main");

  // This app is connected to the first machine only, and the plugin's next folder is on the second one.
  other.writePlugin("moved", says("Clock", "from the second"));
  m.answer("Link");
  await rows(page).getByRole("button", { name: "Link a folder" }).click();
  await rows(page).getByLabel("Machine").selectOption({ label: "second" });
  await rows(page).getByLabel("Folder of the plugin").fill("~/plugins/moved");
  await screenshot(page, "move-a-plugin");
  await rows(page).getByRole("button", { name: "Link…", exact: true }).click();
  await expect(rows(page)).toContainText(`${other.home}/plugins/moved on second`);
  await expect(panel(otherPage)).toHaveText("from the second");
  other.writePlugin("moved", says("Clock", "saved on the second"));
  await expect(panel(otherPage)).toHaveText("saved on the second", { timeout: 2000 });

  m.answer("Remove");
  await rows(page).getByRole("button", { name: "Remove…" }).click();
  await expect(rows(page)).toHaveCount(0);
  for (const each of [page, otherPage]) await expect(tab(each, "Clock")).toHaveCount(0);
  expect(m.questions().map((q) => q.message)).toEqual([
    "End the link of the plugin “Brief”?",
    "End the link of the plugin “Clock”?",
    "Link the plugin “Clock” to the folder “~/plugins/moved” on “second”?",
    "Remove the plugin “Clock”?",
  ]);
});

test("a mod from before there were plugins still runs, and becomes a plugin once its folder is linked again", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  m.writePlugin("clock", says("Clock", "new"));
  await expect(page.getByRole("button", { name: "Open “Plugins”" })).toBeVisible();
  await m.quit();
  // What the update of the server leaves of a mod: a build for version 1 of the API, and no source.
  const old = `import { jsx } from "react/jsx-runtime";
import { linkMod, moveMod, removeMod, unlinkMod, useMods } from "hyperspanner";
const all = [linkMod, moveMod, removeMod, unlinkMod].every((f) => typeof f === "function");
function Old() { return jsx("p", { children: "old " + useMods()?.[0]?.name + " " + all }); }
export default (app) => app.addPanel({ id: "p", title: "Clock", Panel: Old });`;
  s.sql(`INSERT INTO plugins (owner, id, name, api, hash, code, changed)
    SELECT id, 'clock', 'Clock', 1, '0123456789abcdef', convert_to('${old.replaceAll("'", "''")}', 'UTF8'), now() FROM people`);
  const again = await m.open();
  await expect(panel(again)).toHaveText("old Clock true");
  await expect(again.getByRole("alert")).toHaveCount(0);

  await openPlugins(again);
  await expect(rows(again)).toContainText("Not linked");
  m.answer("Link");
  await rows(again).getByRole("button", { name: "Link a folder" }).click();
  await rows(again).getByLabel("Folder of the plugin").fill("~/plugins/clock");
  await rows(again).getByRole("button", { name: "Link…", exact: true }).click();
  await tab(again, "Clock").click();
  await expect(panel(again)).toHaveText("new");
});
