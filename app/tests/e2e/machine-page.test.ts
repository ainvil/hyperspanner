// The page of a machine in the main area, with what plugins add to it, and the machines in the sidebar.

import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { guideExample } from "./guide.ts";
import { type Machine, test } from "./machine.ts";
import { expectTimeline, machinePage, machines, openMachine, screenshot, send, startSession } from "./window.ts";

const LONG = Array.from({ length: 80 }, (_, i) => `Line ${i}`).join("\n\n");
const SCENARIO = {
  prompts: [{ match: "^long", steps: [{ assistant: { text: LONG } }] }],
  default: [{ assistant: { text: "Fine." } }],
};
const textBox = (page: Page) => page.getByRole("textbox", { name: "Message" });

test("the person goes from a chat to a machine and back, and the chat is as they left it", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await send(page, "long");
  await expect(page.getByText("Line 79")).toBeVisible();
  await page.mouse.move(600, 300);
  await page.mouse.wheel(0, -1200);
  await expect(page.getByText("Line 79")).not.toBeInViewport();
  await textBox(page).fill("half a thought");
  const place = () =>
    page.locator(".item").evaluateAll((items) => items.map((it) => it.getBoundingClientRect().top).sort());
  const before = await place();

  // With the keyboard alone: the row opens the page, and Escape leads back to the text box.
  const row = machines(page).getByRole("button");
  await row.focus();
  await page.keyboard.press("Enter");
  await expect(machinePage(page).getByRole("heading", { level: 1 })).toBeFocused();
  await expect(row).toHaveAttribute("aria-current", "true");
  await expect(page.locator(".session[aria-current]")).toHaveCount(0);
  await expect(textBox(page)).toHaveCount(0); // neither the eye nor the keyboard reaches what the page covers
  await expect(machinePage(page).getByRole("list", { name: "Sessions of the machine" })).toContainText("long");
  await page.keyboard.press("Escape");
  await expect(textBox(page)).toBeFocused();
  await expect(textBox(page)).toHaveText("half a thought");
  expect(await place()).toEqual(before);

  // Also after a click on plain text, which leaves nothing with the focus.
  await openMachine(page);
  await machinePage(page).getByRole("heading", { name: "Overview" }).click();
  await page.keyboard.press("Escape");
  await expect(textBox(page)).toBeFocused();

  // In the field for the name, Escape takes back only what was typed there.
  await openMachine(page);
  const name = machinePage(page).getByLabel("Name");
  await name.fill("other");
  await name.press("Escape");
  await expect(name).toHaveValue("devbox");
  await machinePage(page).getByRole("button", { name: "Back to the chat" }).click();
  await expect(machinePage(page)).toHaveCount(0);
  await expect(textBox(page)).toBeFocused();

  // A click on the session leads back too, in the list and on the page.
  await openMachine(page);
  await machinePage(page).getByRole("button", { name: "long" }).click();
  await expect(textBox(page)).toBeVisible();
  await openMachine(page);
  await page.locator(".session").click();
  await expect(textBox(page)).toBeVisible();
});

test("a plugin adds a section to the page, and one that throws an error leaves the rest usable", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  const manifest = (name: string) => JSON.stringify({ name, api: 2, app: "index.tsx" });
  await m.linkPlugin("age", {
    "plugin.json": manifest("Age"),
    "index.tsx": guideExample(`import type { Hyperspanner, Machine } from "hyperspanner";\n\nfunction Age`),
  });
  await m.linkPlugin("trouble", {
    "plugin.json": manifest("Trouble"),
    "index.tsx": `export default (app) => app.addMachineSection({ id: "trouble", title: "Trouble", Section: () => { throw new Error("no luck"); } });`,
  });
  await openMachine(page);
  const section = (name: string) => machinePage(page).getByRole("region", { name });
  await expect(section("Age")).toContainText("Added 0 days ago");
  await expect(section("Trouble").getByRole("alert")).toHaveText("The plugin “Trouble” could not draw this: no luck");
  const titles = machinePage(page).getByRole("heading", { level: 2 });
  await expect(titles).toHaveText(["Overview", "Sessions", "Projects", "Settings", "Age", "Trouble"]);
  await screenshot(page, "machine-page-plugins");

  await section("Settings").getByLabel("Name").fill("workshop");
  await section("Settings").getByRole("button", { name: "Rename" }).click();
  await expect(machines(page)).toContainText("workshop");
  m.writePlugin("trouble", {
    "index.tsx": `export default (app) => app.addMachineSection({ id: "trouble", title: "Trouble", Section: ({ machine }) => machine.name });`,
  });
  await expect(section("Trouble")).toContainText("workshop");
});

const setup = (script: string) => ({ "personal/setup": `#!/bin/sh\n${script}\n` });

test("a failed setup shows in the sidebar, and its machine's page says why and runs it again", async ({ machine }) => {
  const m: Machine = machine(SCENARIO);
  const page = await m.open();
  await m.accept("", setup('echo "no login"; test -e ~/login'));
  await expect(machines(page)).toContainText("Setup has failed");
  await openMachine(page);
  const projects = machinePage(page).getByRole("region", { name: "Projects" });
  await expect(projects).toContainText("The script “setup” has failed");
  await expect(projects).toContainText("no login");
  await screenshot(page, "machine-setup-failed");
  await m.accept("", setup("true"));
  await projects.getByRole("button", { name: "Run it again" }).click();
  await expect(projects).toContainText("Up to date");
  await expect(machines(page)).not.toContainText("failed");
  await startSession(page, join(m.home, "project"));
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
});
