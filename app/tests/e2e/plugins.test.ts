import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { guideExample } from "./guide.ts";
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

const manifest = (name: string, api = 2) => JSON.stringify({ name, api, app: "index.tsx" });
const panel = (page: Page) => page.getByRole("tabpanel");
const textBox = (page: Page) => page.getByRole("textbox", { name: "Message" });

/** The files of the guide's example. */
function guide(): Record<string, string> {
  const text = readFileSync(join(import.meta.dirname, "../../docs/plugins.md"), "utf8");
  const block = (language: string) => new RegExp(`\`\`\`${language}\n(.*?)\`\`\``, "s").exec(text)?.[1] ?? "";
  return { "plugin.json": block("json"), "index.tsx": block("tsx") };
}

test("the guide's example adds a panel and a card while the app is open", async ({ machine }) => {
  const m = machine(WORK);
  const page = await m.open();
  await startSession(page);
  await expect(page.getByRole("button", { name: "Hide the panel" })).toHaveCount(0);
  await m.linkPlugin("changed-files", guide());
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

test("the guide's example for the cleanup stops its timer", async ({ machine }) => {
  const code = guideExample('import { showToast } from "hyperspanner";');
  const m = machine(ECHO);
  const page = await m.open();
  const often = code
    .replace("3_600_000", "100")
    .replace("showToast(", "window.ticks = (window.ticks ?? 0) + 1, showToast(");
  await m.linkPlugin("breaks", { "plugin.json": manifest("Breaks"), "index.tsx": often });
  await expect(page.getByText("Time for a break").first()).toBeVisible();
  await m.removePlugin("breaks");
  const ticks = () => page.evaluate("window.ticks");
  await expect(async () => {
    const before = await ticks();
    await page.waitForTimeout(500);
    expect(await ticks()).toBe(before);
  }).toPass();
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
  let page = await m.open();
  await m.linkPlugin("clock", { "plugin.json": manifest("Clock"), "index.tsx": clock("one"), "label.css": "ok" });
  await startSession(page);
  const button = panel(page).getByRole("button");
  await button.click();
  await expect(button).toHaveText("one 1 1 ok");
  const kept = (key: string) => page.evaluate((k) => Number(localStorage.getItem(k)), key);
  await textBox(page).fill("a draft");

  const saved = Date.now();
  m.writePlugin("clock", { "index.tsx": clock("two") });
  await expect(button).toHaveText("two 0 1 ok", { timeout: 2000 });
  expect(Date.now() - saved).toBeLessThan(2000);
  expect(await kept("cleanups of one")).toBe(1);
  const ticks = await kept("ticks of one");
  await expect.poll(() => kept("ticks of two")).toBeGreaterThan(3);
  expect(await kept("ticks of one")).toBe(ticks);
  await expect(textBox(page)).toHaveText("a draft"); // the window has not started again

  // An older version that comes back starts anew too.
  m.writePlugin("clock", { "index.tsx": clock("one") });
  await expect(button).toHaveText("one 0 1 ok");

  m.writePlugin("clock", { "index.tsx": clock("three", "app.addPanel({{ );") });
  const problem = page.getByRole("alert");
  await expect(problem).toHaveText("The plugin “Clock” could not be built. Its last working version stays.");
  await expect(page.locator(".plugin-problem")).toContainText(/index\.tsx:15:\d+:/);
  await expect(button).toHaveText("one 0 1 ok");
  await screenshot(page, "build-error");
  await m.quit();
  page = await m.open();
  await expect(panel(page).getByRole("button")).toHaveText("one 0 1 ok");
  await expect(page.getByRole("alert")).toHaveCount(1);

  // One that is built and does not load leaves the last version as well.
  m.writePlugin("clock", { "index.tsx": `import { Missing } from "hyperspanner";\nexport default () => Missing;` });
  await expect(page.getByRole("alert")).toContainText("The plugin “Clock” could not load: ");
  await expect(page.getByRole("alert")).toContainText("'Missing'");
  await expect(panel(page).getByRole("button")).toHaveText("one 0 1 ok");
  m.writePlugin("clock", { "plugin.json": manifest("Clock", 3), "index.tsx": clock("four") });
  await expect(page.locator(".plugin-problem", { hasText: "could not be built" })).toContainText("has to be 2");

  m.writePlugin("clock", { "plugin.json": manifest("Clock") });
  await expect(panel(page).getByRole("button")).toHaveText("four 0 1 ok");
  await expect(page.getByRole("alert")).toHaveCount(0);
  await m.removePlugin("clock");
  await expect(page.getByRole("complementary", { name: "Panel" })).toHaveCount(0);
  await expect.poll(() => page.evaluate(() => localStorage.getItem("cleanups of four"))).toBe("1");
});

test("a plugin that throws is named, and the chat stays usable", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  await startSession(page);
  const problem = page.getByRole("alert");
  const entry = (body: string) => ({
    "plugin.json": manifest("Trouble"),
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

  await m.linkPlugin("trouble", entry(`add(() => null); throw new Error("no entry");`));
  await expect(problem).toHaveText("The plugin “Trouble” could not start: no entry");
  await works("one");

  m.writePlugin(
    "trouble",
    entry(`add(() => <button onClick={function press() { throw new Error("no click"); }}>Press</button>);`),
  );
  await expect(problem).toHaveCount(0);
  await panel(page).getByRole("button").click();
  await expect(problem).toHaveText("The plugin “Trouble” had an error: no click");
  await expect(page.locator(".plugin-problem .code")).toContainText("in press");
  await works("two");
  await page.getByRole("button", { name: "Dismiss" }).click();
  await panel(page).getByRole("button").click();
  await expect(problem).toHaveCount(0);

  m.writePlugin(
    "trouble",
    entry(`const t = setInterval(() => { throw "no time"; }, 20); return () => clearInterval(t);`),
  );
  await expect(problem).toHaveText("The plugin “Trouble” had an error: no time");
  await works("three");

  // The error comes from the app's main process, which knows no plugin.
  m.writePlugin("trouble", entry(`add(() => <button onClick={() => void request("nobody", "abort")}>Ask</button>);`));
  await expect(problem).toHaveCount(0);
  await panel(page).getByRole("button").click();
  await expect(problem).toHaveText("The plugin “Trouble” had an error: This session is not on one of your machines.");

  m.writePlugin(
    "trouble",
    entry(`add(() => { throw new Error("no panel"); }); return () => { throw new Error("no end"); };`),
  );
  await expect(panel(page)).toHaveText("The plugin “Trouble” could not draw this: no panel");
  await works("four");
  m.writePlugin("trouble", entry(`add(() => "fine");`));
  await expect(panel(page)).toHaveText("fine");
  await expect(problem).toHaveText("The plugin “Trouble” could not clean up its last version: no end");
  await works("five");
});

test("the keyboard and the mouse reach the panels, and the app keeps how they are", async ({ machine }) => {
  const m = machine(ECHO);
  const add = (...titles: string[]) =>
    `export default (app) => {${titles.map((t) => `app.addPanel({ id: "${t}", title: "${t}", Panel: () => "This is ${t}" });`).join("")}}`;
  let page = await m.open();
  await m.linkPlugin("b", { "plugin.json": manifest("B"), "index.tsx": add("One", "Two") });
  await startSession(page);
  await expect(panel(page)).toHaveText("This is One");
  // A new panel shows at once, in the order in which the plugins were installed.
  await m.linkPlugin("a", { "plugin.json": manifest("A"), "index.tsx": add("Three") });
  await expect(panel(page)).toHaveText("This is Three");
  await expect(page.getByRole("tab")).toHaveText([
    "One",
    "Two",
    "Three",
    "Machines and apps",
    "Projects",
    "Plugins",
    "Terminal",
  ]);

  await textBox(page).focus();
  await page.keyboard.press("Control+j");
  await expect(panel(page)).toHaveCount(0);
  await page.keyboard.press("Control+j");
  await expect(page.getByRole("tab", { name: "Three" })).toBeFocused();
  await page.keyboard.press("ArrowLeft");
  await expect(panel(page)).toHaveText("This is Two");
  await page.keyboard.press("Control+j");
  await expect(textBox(page)).toBeFocused();

  await page.getByRole("button", { name: "Show the panel" }).click();
  const edge = page.getByRole("separator", { name: "Width of the panel" });
  await edge.focus();
  await page.keyboard.press("ArrowLeft");
  const column = page.getByRole("complementary", { name: "Panel" });
  const width = async () => (await column.boundingBox())?.width;
  await expect.poll(width).toBe(340);
  const box = await edge.boundingBox();
  if (!box) throw new Error("The edge is not on screen");
  await page.mouse.move(box.x + 3, 300);
  await page.mouse.down();
  await page.mouse.move(box.x - 57, 300, { steps: 4 });
  await page.mouse.up();
  const wide = 340 + 60;
  await expect.poll(width).toBe(wide); // the app can draw the steps of the drag later

  // A saved change does not move the tab or choose another one.
  m.writePlugin("a", { "index.tsx": add("Tres") });
  await expect(page.getByRole("tab")).toHaveText([
    "One",
    "Two",
    "Tres",
    "Machines and apps",
    "Projects",
    "Plugins",
    "Terminal",
  ]);
  await page.getByRole("tab", { name: "One" }).click();
  m.writePlugin("a", { "index.tsx": add("Tres").replace("This is", "This was") });
  await m.quit();
  page = await m.open();
  await expect(panel(page)).toHaveText("This is One");
  expect(await page.getByRole("complementary", { name: "Panel" }).boundingBox()).toMatchObject({ width: wide });
  await page.getByRole("button", { name: "Hide the panel" }).first().click();
  await m.quit();
  page = await m.open();
  await expect(page.getByRole("button", { name: "Show the panel" })).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
});

/** The files of a sample of the guide. */
function sample(name: string): Record<string, string> {
  const folder = join(import.meta.dirname, "../../docs/samples", name);
  return Object.fromEntries(readdirSync(folder).map((file) => [file, readFileSync(join(folder, file), "utf8")]));
}
const canvas = (page: Page) => page.evaluate(() => getComputedStyle(document.body).getPropertyValue("--canvas"));

test("the sample theme colours the window, and leaves nothing behind", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  await startSession(page);
  const own = await canvas(page);
  const accent = page.getByRole("button", { name: "Send" });
  const color = () => accent.evaluate((el) => getComputedStyle(el).backgroundColor);
  const ownAccent = await color();

  await m.linkPlugin("dusk", sample("dusk"));
  await expect.poll(() => canvas(page)).toBe("light-dark(#fdf8f1, #221c26)");
  expect(await color()).not.toBe(ownAccent);
  await send(page, "Hello");
  await expect(status(page)).toHaveText("Ready");
  await screenshot(page, "theme");

  // A colour that the new version leaves out is the app's own again.
  const files = sample("dusk");
  m.writePlugin("dusk", { "index.tsx": files["index.tsx"]?.replace(/ +petrol: .*\n/, "") ?? "" });
  await expect.poll(color).toBe(ownAccent);
  expect(await canvas(page)).toBe("light-dark(#fdf8f1, #221c26)");

  m.writePlugin("dusk", { "index.tsx": files["index.tsx"]?.replace("light-dark(#fdf8f1, #221c26)", "sunset") ?? "" });
  await expect(page.getByRole("alert")).toHaveText(
    'The plugin “Dusk” could not start: the colour "canvas" of the theme "Dusk" is not a CSS colour: sunset',
  );
  expect(await canvas(page)).toBe(own);
  await m.removePlugin("dusk");
  await expect(page.getByRole("alert")).toHaveCount(0);
  expect(await page.evaluate(() => document.documentElement.getAttribute("style") ?? "")).toBe("");
});

test("the sample command runs from the menu and with its key, which goes with the plugin", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  const COMMIT = "Commit your changes, with a message that says why you made them.";
  const problem = page.getByRole("alert");
  await m.linkPlugin("commit", sample("commit"));
  await expect(async () => {
    await page.keyboard.press("Control+Shift+K");
    await expect(problem).toHaveText("The plugin “Commit” had an error: There is no session on screen.", {
      timeout: 500,
    });
  }).toPass();
  await startSession(page);

  await textBox(page).fill("/com");
  await expect(page.getByRole("option", { name: "/commit" })).toContainText("Ctrl+Shift+K");
  await screenshot(page, "command");
  await page.keyboard.press("Enter");
  await expect.poll(() => m.prompts()).toEqual([COMMIT]);
  await expect(textBox(page)).toHaveText("");
  await expect(status(page)).toHaveText("Ready");
  await textBox(page).fill("a draft");
  await page.keyboard.press("Control+Shift+K");
  await expect.poll(() => m.prompts()).toEqual([COMMIT, COMMIT]);
  await expect(textBox(page)).toHaveText("a draft");
  await expect(status(page)).toHaveText("Ready");

  // The new version has another name and another key.
  const run = (body: string) => `export default (app) => app.addCommand({
    name: "fail", description: "Fails", key: "Mod+Shift+L", run() { ${body} },
  });`;
  m.writePlugin("commit", { "index.tsx": run('return Promise.reject("no luck");') });
  await expect(problem).toHaveCount(0);
  await textBox(page).fill("/");
  await expect(page.getByRole("option", { name: "/fail" })).toBeVisible();
  await expect(page.getByRole("option", { name: "/commit" })).toHaveCount(0);
  await textBox(page).fill("");
  await page.keyboard.press("Control+Shift+K");
  await page.keyboard.press("Control+Shift+L");
  await expect(problem).toHaveText("The plugin “Commit” had an error: no luck");
  await send(page, "Still here");
  await expect.poll(() => m.prompts()).toEqual([COMMIT, COMMIT, "Still here"]);

  // An error of a version that is gone says nothing to the person.
  m.writePlugin("commit", { "index.tsx": run('return new Promise((_, no) => setTimeout(() => no("late"), 3000));') });
  await expect(problem).toHaveCount(0);
  await page.keyboard.press("Control+Shift+L");
  await m.removePlugin("commit");
  await textBox(page).fill("/fail");
  await expect(page.getByRole("option", { name: "/fail" })).toHaveCount(0);
  await page.waitForTimeout(3500);
  await expect(problem).toHaveCount(0);
});

test("the sample timeline item shows below the last answer, and goes with the plugin", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  await startSession(page);
  await m.linkPlugin("answer-length", sample("answer-length"));
  const added = page.locator(".plugin-item");
  await send(page, "One");
  await expect(added).toHaveText(["Words: 1"]);
  await expect(status(page)).toHaveText("Ready");
  await send(page, "Two");
  await expect(page.locator('[data-kind="assistant"]')).toHaveCount(2);
  await expect(added).toHaveText(["Words: 1"]);
  const last = await page.locator('[data-kind="assistant"]').last().boundingBox();
  expect((await added.boundingBox())?.y).toBeGreaterThanOrEqual((last?.y ?? 0) + (last?.height ?? 0));
  await screenshot(page, "timeline-item");

  const item = (after: string, view: string) => ({
    "index.tsx": `export default (app) => app.addTimelineItem({
      id: "length", after: (item) => { ${after} }, View() { ${view} },
    });`,
  });
  m.writePlugin("answer-length", item('return item.kind === "user"', 'throw new Error("no view")'));
  await expect(added).toHaveText(Array(2).fill("The plugin “Answer length” could not draw this: no view"));
  await expect(page.locator('[data-kind="assistant"]')).toHaveCount(2);
  m.writePlugin("answer-length", item('throw new Error("no answer")', "return null"));
  await expect(added).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveText("The plugin “Answer length” had an error: no answer");
  await send(page, "Three");
  await expect(page.locator('[data-kind="assistant"]')).toHaveCount(3);
  await m.removePlugin("answer-length");
  await expect(page.getByRole("alert")).toHaveCount(0);
  await expect(added).toHaveCount(0);
});

test("the sample button changes the text box, and goes with the plugin", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  await startSession(page);
  await m.linkPlugin("plan-first", sample("plan-first"));
  const button = page.getByRole("button", { name: "Ask for a plan first" });
  await textBox(page).fill("Add a search.");
  await button.click();
  await screenshot(page, "button");
  await page.keyboard.press("Enter"); // the text box has the keyboard again
  const PLAN = "Make a plan, and wait for my yes before you change a file.\nAdd a search.";
  await expect.poll(() => m.prompts()).toEqual([PLAN]);
  await expect(status(page)).toHaveText("Ready");

  const broken = (icon: string, run: string) => ({
    "index.tsx": `export default (app) => app.addComposerButton({
      id: "plan", label: "Break", Icon() { ${icon} }, async run(composer) { ${run} },
    });`,
  });
  const other = page.getByRole("button", { name: "Break" });
  m.writePlugin("plan-first", broken("return 1", "composer.setText(undefined)"));
  await other.click();
  await expect(button).toHaveCount(0);
  const problem = page.getByRole("alert");
  await expect(problem).toHaveText("The plugin “Plan first” had an error: the text for the text box is not a text");
  m.writePlugin("plan-first", broken('throw new Error("no icon")', ""));
  await expect(problem).toHaveText("The plugin “Plan first” could not draw this: no icon");
  await expect(other).toHaveCount(0);
  await send(page, "Still here");
  await expect.poll(() => m.prompts()).toEqual([PLAN, "Still here"]);

  // The keyboard goes where the button's code puts it, also with a new text in the text box.
  m.writePlugin("plan-first", {
    "index.tsx": `import { togglePanel } from "hyperspanner";
    export default (app) => {
      app.addPanel({ id: "p", title: "Plans", Panel: () => "No plan" });
      app.addComposerButton({ id: "plan", label: "Plans", Icon: () => "P", run(composer) {
        composer.setText(composer.text + "x");
        togglePanel();
      } });
    };`,
  });
  await expect(panel(page)).toHaveText("No plan");
  const twoFrames = () =>
    page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  await textBox(page).focus();
  await page.getByRole("button", { name: "Plans" }).click();
  await expect(panel(page)).toHaveCount(0);
  await twoFrames();
  await expect(textBox(page)).toBeFocused();
  await page.getByRole("button", { name: "Plans" }).click();
  await twoFrames();
  await expect(page.getByRole("tab", { name: "Plans" })).toBeFocused();
  await expect(textBox(page)).toHaveText("xx");
  await m.removePlugin("plan-first");
  await expect(problem).toHaveCount(0);
});
