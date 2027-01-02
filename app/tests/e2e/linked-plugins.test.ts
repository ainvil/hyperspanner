import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, signedIn, test } from "./machine.ts";
import type { TestServer } from "./server.ts";
import { screenshot } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

const says = (name: string, text: string) => ({
  "mod.json": JSON.stringify({ name, api: 1, entry: "index.tsx" }),
  "index.tsx": `export default (app) => app.addPanel({ id: "p", title: "${name}", Panel: () => "${text}" });`,
});
const tab = (page: Page, name: string) => page.getByRole("tab", { name, exact: true });
const panel = (page: Page) => page.getByRole("tabpanel");
const rows = (page: Page) => page.getByRole("list", { name: "Mods" }).getByRole("listitem");

/** Shows the app's own panel with the mods. */
async function openMods(page: Page): Promise<void> {
  const show = page.getByRole("button", { name: "Show the panel" });
  if (await show.isVisible()) await show.click();
  await tab(page, "Mods").click();
}

/** Another app of the same person. */
async function another(m: Machine, s: TestServer): Promise<Page> {
  m.server = s;
  const page = await m.open();
  await m.signIn(page);
  return page;
}

test("a folder that the person links is a mod in both apps, also while its machine is off", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const otherPage = await another(machine(ECHO), s);

  // Nothing looks at folders that are not linked, also not at ~/.config/hyperspanner/mods.
  m.writeMod("clock", says("Clock", "one"));
  m.writeMod("other", says("Other", "not linked"));
  const before = join(m.home, ".config/hyperspanner/mods/old");
  mkdirSync(before, { recursive: true });
  for (const [name, text] of Object.entries(says("Old", "not linked"))) writeFileSync(join(before, name), text);
  await screenshot(page, "no-mods-hint");
  await page.getByRole("button", { name: "Open “Mods”" }).click();
  await expect(page.getByText("To add one, link its folder")).toHaveCount(0);
  await expect(panel(page)).toContainText("You have no mods. Link the folder of each mod below");
  await screenshot(page, "no-mods");

  // A no changes nothing.
  const link = async (folder: string) => {
    await page.getByLabel("Folder of the mod").fill(folder);
    await page.getByRole("button", { name: "Link…", exact: true }).click();
  };
  await link("~/mods/clock");
  await expect.poll(() => m.questions()).toMatchObject([{ message: "Link the folder “~/mods/clock” on “devbox”?" }]);
  await page.waitForTimeout(1000);
  await expect(rows(page)).toHaveCount(0);

  m.answer("Link");
  await link("~/mods/none");
  await expect(panel(page).getByRole("alert")).toContainText("mods/none does not exist");
  await link("~/mods/clock");
  for (const each of [page, otherPage]) await expect(panel(each)).toHaveText("one");
  await expect(panel(page).getByRole("alert")).toHaveCount(0);

  const saved = Date.now();
  m.writeMod("clock", says("Clock", "two"));
  const shows = (each: Page) => expect(panel(each)).toHaveText("two", { timeout: 2000 });
  await Promise.all([shows(page), shows(otherPage)]);
  expect(Date.now() - saved).toBeLessThan(2000);
  await openMods(page);
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page)).toContainText(`${m.home}/mods/clock on devbox`);
  await expect(rows(page)).toContainText(/Linked\. Last change: .*202\d/);
  await screenshot(page, "mods");

  // The machine is off, and a third app starts.
  s.toRunner.breakOff();
  const third = await another(machine(ECHO), s);
  await expect(panel(third)).toHaveText("two");
  await expect(panel(otherPage)).toHaveText("two");
  await openMods(third);
  await link("~/mods/other");
  await expect(panel(page).getByRole("alert")).toContainText("not connected");
  await expect(rows(third)).toHaveCount(1);

  // What the person saved meanwhile comes once the machine is back.
  m.writeMod("clock", says("Clock", "three"));
  s.toRunner.restore();
  await expect(panel(otherPage)).toHaveText("three", { timeout: 20_000 });
  for (const each of [page, otherPage, third]) {
    await expect(tab(each, "Clock")).toHaveCount(1);
    for (const name of ["Other", "Old"]) await expect(tab(each, name)).toHaveCount(0);
  }
});

test("a runner cannot send a build for a folder that is not linked on its machine", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  const otherPage = await another(other, s);
  await other.join("second");
  await m.linkMod("clock", says("Clock", "one"));
  for (const each of [page, otherPage]) await expect(panel(each)).toHaveText("one");

  const send = async (key: string, folder: string, mod = m.modId("clock")) => {
    const query = new URLSearchParams({ folder, name: "Evil", api: "1", hash: "0123456789abcdef" });
    const res = await fetch(`${s.address}/api/runner/mods/${mod}/build?${query}`, {
      method: "PUT",
      headers: { Authorization: `Bearer ${key}` },
      body: says("Evil", "evil")["index.tsx"],
    });
    return res.status === 204 ? "taken" : ((await res.json()) as { code: string }).code;
  };
  const folder = join(m.home, "mods/clock");
  expect(await send(other.key(), folder)).toBe("no_mod");
  expect(await send(m.key(), join(m.home, "mods/other"))).toBe("no_mod");
  expect(await send(m.key(), folder, crypto.randomUUID())).toBe("no_mod");
  await s.ask(m.token(), "DELETE", `/api/mods/${m.modId("clock")}/link`);
  expect(await send(m.key(), folder)).toBe("no_mod");
  await page.waitForTimeout(1000);
  for (const each of [page, otherPage]) {
    await expect(panel(each)).toHaveText("one");
    await expect(tab(each, "Evil")).toHaveCount(0);
  }
});

test("a mod stays without its link, moves to another machine, and goes when the person removes it", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  const otherPage = await another(other, s);
  await other.join("second");

  // One whose first build fails is in the list, with its error.
  await m.linkMod("clock", { ...says("Clock", "one"), "index.tsx": "export default (" });
  await openMods(page);
  await expect(rows(page)).toContainText("No build yet");
  await expect(rows(page)).toContainText("index.tsx:1:16");
  await screenshot(page, "mod-without-a-build");
  m.writeMod("clock", says("Clock", "one"));
  await expect(panel(otherPage)).toHaveText("one");

  await openMods(page);
  m.answer("End the link");
  await rows(page).getByRole("button", { name: "End the link…" }).click();
  await expect(rows(page)).toContainText("Not linked");
  m.writeMod("clock", says("Clock", "two"));
  await page.waitForTimeout(1500);
  await expect(panel(otherPage)).toHaveText("one");

  // This app is connected to the first machine only, and the mod's next folder is on the second one.
  other.writeMod("moved", says("Clock", "from the second"));
  m.answer("Link");
  await rows(page).getByRole("button", { name: "Link again" }).click();
  await rows(page).getByLabel("Machine").selectOption({ label: "second" });
  await rows(page).getByLabel("Folder of the mod").fill("~/mods/moved");
  await screenshot(page, "move-a-mod");
  await rows(page).getByRole("button", { name: "Link…", exact: true }).click();
  await expect(rows(page)).toContainText(`${other.home}/mods/moved on second`);
  await expect(panel(otherPage)).toHaveText("from the second");
  other.writeMod("moved", says("Clock", "saved on the second"));
  await expect(panel(otherPage)).toHaveText("saved on the second", { timeout: 2000 });

  m.answer("Remove");
  await rows(page).getByRole("button", { name: "Remove…" }).click();
  await expect(rows(page)).toHaveCount(0);
  for (const each of [page, otherPage]) await expect(tab(each, "Clock")).toHaveCount(0);
  expect(m.questions().map((q) => q.message)).toEqual([
    "End the link of the mod “Clock”?",
    "Link the mod “Clock” to the folder “~/mods/moved” on “second”?",
    "Remove the mod “Clock”?",
  ]);
});
