import { readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { screenshot, send, startSession, status } from "./window.ts";

const call = (name: string, args: object, output: string) => [
  { assistant: { tools: [{ name, args }] } },
  { tool: { name, output } },
];
const WORK = {
  default: [
    ...call("grep", { pattern: "greet", path: "src" }, "src/a.ts:1: greet\nsrc/b.ts:7: greet\n"),
    ...call("write", { path: "src/greet.ts", content: "hi\n" }, "Successfully wrote 3 bytes"),
    ...call("write", { path: "README.md", content: "# Hi\n" }, "Successfully wrote 5 bytes"),
    { assistant: { text: "Done." } },
  ],
};
const ECHO = { default: [{ assistant: { text: "Fine." } }] };

const manifest = (name: string, api = 1) => JSON.stringify({ name, api, entry: "index.tsx" });
const panel = (page: Page) => page.getByRole("tabpanel");
const textBox = (page: Page) => page.getByRole("textbox", { name: "Message" });

/** The files of the guide's example. */
function guide(): Record<string, string> {
  const text = readFileSync(join(import.meta.dirname, "../../docs/mods.md"), "utf8");
  const block = (language: string) => new RegExp(`\`\`\`${language}\n(.*?)\`\`\``, "s").exec(text)?.[1] ?? "";
  return { "mod.json": block("json"), "index.tsx": block("tsx") };
}

test("the guide's example adds a panel and a card while the app is open", async ({ machine }) => {
  const m = machine(WORK);
  const page = await m.open();
  await startSession(page);
  await expect(page.getByRole("button", { name: "Hide the panel" })).toHaveCount(0);
  m.writeMod("changed-files", guide());
  await expect(page.getByRole("tab", { name: "Changed files" })).toBeVisible();
  await expect(panel(page)).toHaveText("Pi has not changed a file yet.");

  await send(page, "Go");
  await expect(page.getByText("2 matches")).toBeVisible();
  await expect(panel(page).getByRole("listitem")).toHaveText(["src/greet.ts", "README.md"]);
  await expect(status(page)).toHaveText("Ready");
  await screenshot(page, "panel");
  await panel(page).getByRole("button", { name: "Ask for a review" }).click();
  await expect.poll(() => m.prompts()).toContain("Review your changes to src/greet.ts, README.md.");
});

const clock = (label: string, more = "") => `
import { useState } from "react";
import type { Hyperspanner } from "hyperspanner";
import label from "./label.css";
const count = (what: string) => localStorage.setItem(what, String(Number(localStorage.getItem(what)) + 1));
let entries = 0;
export default (app: Hyperspanner) => {
  entries++;
  const timer = setInterval(() => count("ticks of ${label}"), 50);
  function Clock() {
    const [clicks, setClicks] = useState(0);
    return <button onClick={() => setClicks(clicks + 1)}>${label} {clicks} {entries} {label}</button>;
  }
  app.addPanel({ id: "clock", title: "Clock", Panel: Clock });
  ${more}
  return () => { clearInterval(timer); count("cleanups of ${label}"); };
};`;

test("a saved change shows within two seconds, and a broken one leaves the last version", async ({ machine }) => {
  const m = machine(ECHO);
  m.writeMod("clock", { "mod.json": manifest("Clock"), "index.tsx": clock("one"), "label.css": "ok" });
  let page = await m.open();
  await startSession(page);
  const button = panel(page).getByRole("button");
  await button.click();
  await expect(button).toHaveText("one 1 1 ok");
  const kept = (key: string) => page.evaluate((k) => Number(localStorage.getItem(k)), key);
  await textBox(page).fill("a draft");

  const saved = Date.now();
  m.writeMod("clock", { "index.tsx": clock("two") });
  await expect(button).toHaveText("two 0 1 ok", { timeout: 2000 });
  expect(Date.now() - saved).toBeLessThan(2000);
  expect(await kept("cleanups of one")).toBe(1);
  const ticks = await kept("ticks of one");
  await expect.poll(() => kept("ticks of two")).toBeGreaterThan(3);
  expect(await kept("ticks of one")).toBe(ticks);
  await expect(textBox(page)).toHaveText("a draft"); // the window has not started again

  // An older version that comes back starts anew too.
  m.writeMod("clock", { "index.tsx": clock("one") });
  await expect(button).toHaveText("one 0 1 ok");

  m.writeMod("clock", { "index.tsx": clock("three", "app.addPanel({{ );") });
  const problem = page.getByRole("alert");
  await expect(problem).toHaveText("The mod “Clock” could not be built. Its last working version stays.");
  await expect(page.locator(".mod-problem")).toContainText(/index\.tsx:15:\d+:/);
  await expect(button).toHaveText("one 0 1 ok");
  await screenshot(page, "build-error");
  await m.quit();
  page = await m.open();
  await expect(panel(page).getByRole("button")).toHaveText("one 0 1 ok");
  await expect(page.getByRole("alert")).toHaveCount(1);

  // One that is built and does not load leaves the last version as well.
  m.writeMod("clock", { "index.tsx": `import { Missing } from "hyperspanner";\nexport default () => Missing;` });
  await expect(page.getByRole("alert")).toContainText("The mod “Clock” could not load: ");
  await expect(page.getByRole("alert")).toContainText("'Missing'");
  await expect(panel(page).getByRole("button")).toHaveText("one 0 1 ok");
  m.writeMod("clock", { "mod.json": manifest("Clock", 2), "index.tsx": clock("four") });
  await expect(page.getByRole("alert")).toHaveText(
    "The mod “Clock” is for version 2 of the mod API, and this app has version 1. Its last working version stays.",
  );

  m.writeMod("clock", { "mod.json": manifest("Clock") });
  await expect(panel(page).getByRole("button")).toHaveText("four 0 1 ok");
  await expect(page.getByRole("alert")).toHaveCount(0);
  rmSync(join(m.home, ".config/hyperspanner/mods/clock"), { recursive: true });
  await expect(page.getByRole("complementary", { name: "Panel" })).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => localStorage.getItem("cleanups of four"))).toBe("1");
});

test("a mod that throws is named, and the chat stays usable", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  await startSession(page);
  const problem = page.getByRole("alert");
  const entry = (body: string) => ({
    "mod.json": manifest("Trouble"),
    "index.tsx": `import { request, type Hyperspanner } from "hyperspanner";
export default (app: Hyperspanner) => {
  const add = (Panel: () => React.ReactNode) => app.addPanel({ id: "p", title: "Trouble", Panel });
  ${body}
};`,
  });
  const works = async (text: string) => {
    await send(page, text);
    await expect(page.locator('[data-kind="user"]', { hasText: text })).toBeVisible();
    await expect(status(page)).toHaveText("Ready");
  };

  m.writeMod("trouble", entry(`add(() => null); throw new Error("no entry");`));
  await expect(problem).toHaveText("The mod “Trouble” could not start: no entry");
  await works("one");

  m.writeMod(
    "trouble",
    entry(`add(() => <button onClick={function press() { throw new Error("no click"); }}>Press</button>);`),
  );
  await expect(problem).toHaveCount(0);
  await panel(page).getByRole("button").click();
  await expect(problem).toHaveText("The mod “Trouble” had an error: no click");
  await expect(page.locator(".mod-problem .code")).toContainText("in press");
  await works("two");
  await page.getByRole("button", { name: "Dismiss" }).click();
  await panel(page).getByRole("button").click();
  await expect(problem).toHaveCount(0);

  m.writeMod("trouble", entry(`const t = setInterval(() => { throw "no time"; }, 20); return () => clearInterval(t);`));
  await expect(problem).toHaveText("The mod “Trouble” had an error: no time");
  await works("three");

  // The error comes from the app's main process, which knows no mod.
  m.writeMod("trouble", entry(`add(() => <button onClick={() => void request("nobody", "abort")}>Ask</button>);`));
  await expect(problem).toHaveCount(0);
  await panel(page).getByRole("button").click();
  await expect(problem).toHaveText("The mod “Trouble” had an error: This session is not connected");

  m.writeMod(
    "trouble",
    entry(`add(() => { throw new Error("no panel"); }); return () => { throw new Error("no end"); };`),
  );
  await expect(panel(page)).toHaveText("The mod “Trouble” could not draw this: no panel");
  await works("four");
  m.writeMod("trouble", entry(`add(() => "fine");`));
  await expect(panel(page)).toHaveText("fine");
  await expect(problem).toHaveText("The mod “Trouble” could not clean up its last version: no end");
  await works("five");
});

test("the keyboard and the mouse reach the panels, and the app keeps how they are", async ({ machine }) => {
  const m = machine(ECHO);
  const add = (...titles: string[]) =>
    `export default (app) => {${titles.map((t) => `app.addPanel({ id: "${t}", title: "${t}", Panel: () => "This is ${t}" });`).join("")}}`;
  m.writeMod("b", { "mod.json": manifest("B"), "index.tsx": add("Two", "Three") });
  let page = await m.open();
  await startSession(page);
  await expect(panel(page)).toHaveText("This is Two");
  // A new panel shows at once, in the order of the folders.
  m.writeMod("a", { "mod.json": manifest("A"), "index.tsx": add("One") });
  await expect(panel(page)).toHaveText("This is One");
  await expect(page.getByRole("tab")).toHaveText(["One", "Two", "Three"]);

  await textBox(page).focus();
  await page.keyboard.press("Control+j");
  await expect(panel(page)).toHaveCount(0);
  await page.keyboard.press("Control+j");
  await expect(page.getByRole("tab", { name: "One" })).toBeFocused();
  await page.keyboard.press("ArrowRight");
  await expect(panel(page)).toHaveText("This is Two");
  await page.keyboard.press("Control+j");
  await expect(textBox(page)).toBeFocused();

  await page.getByRole("button", { name: "Show the panel" }).click();
  const edge = page.getByRole("separator", { name: "Width of the panel" });
  await edge.focus();
  await page.keyboard.press("ArrowLeft");
  const column = page.getByRole("complementary", { name: "Panel" });
  const width = async () => (await column.boundingBox())?.width;
  expect(await width()).toBe(340);
  const box = await edge.boundingBox();
  if (!box) throw new Error("The edge is not on screen");
  await page.mouse.move(box.x + 3, 300);
  await page.mouse.down();
  await page.mouse.move(box.x - 57, 300, { steps: 4 });
  await page.mouse.up();
  expect(await width()).toBeGreaterThan(390);
  const wide = await width();

  // A saved change does not move the tab or choose another one.
  m.writeMod("a", { "index.tsx": add("Uno") });
  await expect(page.getByRole("tab")).toHaveText(["Uno", "Two", "Three"]);
  await page.getByRole("tab", { name: "Three" }).click();
  m.writeMod("a", { "index.tsx": add("Uno").replace("This is", "This was") });
  await m.quit();
  page = await m.open();
  await expect(panel(page)).toHaveText("This is Three");
  expect(await page.getByRole("complementary", { name: "Panel" }).boundingBox()).toMatchObject({ width: wide });
  await page.getByRole("button", { name: "Hide the panel" }).first().click();
  await m.quit();
  page = await m.open();
  await expect(page.getByRole("button", { name: "Show the panel" })).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
});
