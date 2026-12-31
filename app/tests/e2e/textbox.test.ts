import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { noisePng } from "./png.ts";
import { expectTimeline, give, send, sessionId, startSession, status, timeline, widths } from "./window.ts";

const box = (page: Page) => page.getByRole("textbox", { name: "Message" });
const queue = (page: Page) => page.getByRole("list", { name: "Queued messages" }).getByRole("listitem");
const options = (page: Page) => page.getByRole("listbox", { name: "Commands" }).getByRole("option");
const inTimeline = (page: Page) => page.locator(".timeline .picture img");
const inTextBox = (page: Page) => page.getByRole("list", { name: "Pictures of this message" }).getByRole("img");

const answer = (text: string) => ({ assistant: { text } });
const make = (tool: object) => [
  { assistant: { text: "On it.", tools: [{ name: "bash", args: { command: "make" } }] } },
  { tool: { name: "bash", output: "built", ...tool } },
];
/** "work" takes three seconds, "watch" goes on until it is stopped, and all else is answered at once. */
const SCENARIO = {
  prompts: [
    { match: "^work", once: false, steps: [...make({ duration: 3000 }), answer("Worked.")] },
    { match: "^watch", once: false, steps: [...make({ until: "abort", every: 100, tick: "{n}\n" })] },
  ],
  default: [answer("Fine.")],
  commands: [
    { name: "greet", description: "Say hello to someone", source: "extension" },
    { name: "skill:review", description: "Review a change", source: "skill" },
  ],
  extensionCommands: { greet: [{ custom: { customType: "greeting", content: "Hello, {args}!", display: true } }] },
};

test("stop a run: what waits in the queue comes back into the text box, with its picture", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await send(page, "watch it");
  await expect(status(page)).toHaveText("Working");
  await send(page, "steer"); // pi has it until the tool ends
  await give(page, "paste", "shot.png", "image/png", noisePng(40, 30));
  await expect(inTextBox(page)).toHaveCount(1);
  await box(page).fill("later");
  await page.keyboard.press("Alt+Enter");
  await expect(queue(page)).toHaveCount(2);
  await expect(queue(page).last()).toContainText("later 1 picture");
  await page.keyboard.press("Escape");
  await expect(status(page)).toHaveText("Ready");
  await expect(queue(page)).toHaveCount(0);
  await expect(box(page).locator("p")).toHaveText(["steer", "", "later"]);
  await expect.poll(() => widths(inTextBox(page))).toEqual([40]);

  await page.keyboard.press("Enter");
  await expect(page.locator('[data-kind="assistant"]').last()).toHaveText("Fine.");
  await expect(inTextBox(page)).toHaveCount(0);
  await expect.poll(() => widths(inTimeline(page))).toEqual([40]);
  expect(m.prompts()).toEqual(["watch it", "steer", "steer\n\nlater"]);

  await send(page, "watch again");
  await page.getByRole("button", { name: "Stop" }).click();
  await expect(status(page)).toHaveText("Ready");
});

test("steer a run, and queue two messages that pi gets one after the other", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await send(page, "work on it");
  await expect(status(page)).toHaveText("Working");
  await send(page, "use tabs");
  for (const text of ["work more", "dropped", "then rest"]) {
    await box(page).fill(text);
    await page.getByRole("button", { name: "Queue" }).click();
  }
  await expect(queue(page)).toHaveCount(4);
  await expect(queue(page).nth(0)).toContainText("Next stepuse tabs");
  await expect(queue(page).nth(1)).toContainText("After the runwork more");
  await queue(page).nth(2).getByRole("button", { name: "Remove" }).click();
  await expect(queue(page)).toHaveCount(3);
  // The newest one comes back with the arrow, and goes to the end of the queue again.
  await box(page).press("ArrowUp");
  await expect(box(page)).toHaveText("then rest");
  await expect(queue(page)).toHaveCount(2);
  await page.keyboard.type(" a bit");
  await page.keyboard.press("Alt+Enter");
  await expect(queue(page)).toHaveCount(3);

  const run = ["assistant: On it.", "tool: $ makebuilt"];
  const first = ["user: work on it", ...run, "user: use tabs", "assistant: Worked."];
  const second = ["user: work more", ...run, "assistant: Worked."];
  await expectTimeline(page, [...first, ...second, "user: then rest a bit", "assistant: Fine."], 30_000);
  expect(m.promptRecords().map((p) => [p.message, p.streamingBehavior])).toEqual([
    ["work on it", undefined],
    ["use tabs", "steer"],
    ["work more", undefined],
    ["then rest a bit", undefined],
  ]);
});

test("paste and drop pictures, and see them in the timeline, also after the app opens again", async ({ machine }) => {
  const shot = noisePng(500, 400); // three pieces
  const read = { name: "read", args: { path: "plot.png" } };
  const plot = { type: "image", data: noisePng(30, 20).toString("base64"), mimeType: "image/png" };
  const m = machine({ default: [{ assistant: { tools: [read] } }, { tool: { content: [plot] } }, answer("Fine.")] });
  let page = await m.open();
  await startSession(page);
  await give(page, "drop", "notes.txt", "text/plain", Buffer.from("x"));
  await expect(page.getByText("“notes.txt” was not added")).toBeVisible();
  await give(page, "paste", "shot.jpg", "image/jpeg", shot); // the name does not say what it is
  await give(page, "drop", "wrong.png", "image/png", noisePng(10, 10));
  await give(page, "drop", "wide.png", "image/png", noisePng(2500, 50)); // larger than pi takes
  await expect.poll(() => widths(inTextBox(page))).toEqual([500, 10, 2000]);
  await page.getByRole("button", { name: "Remove picture 2" }).click();
  await send(page, "What is this?");
  await expect.poll(() => widths(inTimeline(page))).toEqual([500, 2000, 30]);
  expect(m.promptRecords()[0]?.images?.[0]?.data).toBe(shot.toString("base64"));

  await page.getByRole("button", { name: "Enlarge picture 1" }).first().click();
  await expect(page.getByRole("dialog").getByRole("img")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toBeHidden();

  await m.quit();
  page = await m.open();
  await expect.poll(() => widths(inTimeline(page))).toEqual([500, 2000, 30]);
  // The session's next host has the pictures too.
  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("menuitem", { name: "Close" }).click();
  await page.getByRole("button", { name: "Open", exact: true }).click();
  await expect(status(page)).toHaveText("Ready");
  await expect.poll(() => widths(inTimeline(page))).toEqual([500, 2000, 30]);
});

test("a follow-up with a picture outlives a cut and a restart of the app", async ({ machine }) => {
  const m = machine(SCENARIO);
  let page = await m.open();
  await startSession(page);
  await send(page, "watch it");
  await expect(status(page)).toHaveText("Working");
  m.cutNetwork();
  await expect(page.getByText("No connection to the machine")).toBeVisible();
  const shot = noisePng(500, 400);
  await give(page, "paste", "shot.png", "image/png", shot);
  await expect(inTextBox(page)).toHaveCount(1);
  await box(page).fill("look at this");
  await page.keyboard.press("Alt+Enter");
  await expect.poll(() => widths(page.locator('[data-kind="pending"] img'))).toEqual([500]);
  await m.quit();
  page = await m.open();
  m.restoreNetwork();
  await expect(queue(page)).toContainText("After the runlook at this 1 picture");
  await expect(page.locator('[data-kind="pending"]')).toHaveCount(0);
  await queue(page).getByRole("button", { name: "Edit" }).click();
  await expect(box(page)).toHaveText("look at this");
  await expect(box(page)).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(status(page)).toHaveText("Ready");
  await page.keyboard.press("Enter");
  await expect.poll(() => widths(inTimeline(page))).toEqual([500]);
  expect(m.promptRecords().map((p) => p.message)).toEqual(["watch it", "look at this"]);
  expect(m.promptRecords()[1]?.images?.[0]?.data).toBe(shot.toString("base64"));
});

test("the slash menu runs commands of pi and of the app, and /new leaves the session as it is", async ({ machine }) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await box(page).press("/");
  await expect(options(page)).toContainText(["/new", "/clear", "/copy", "/model", "/thinking", "/compact"]);
  await expect(options(page)).toContainText(["/greet", "/skill:review"]);
  await expect(options(page).filter({ hasText: /^\/resume/ })).toHaveCount(0);
  await page.keyboard.type("rev"); // it is not at the start of the name
  await expect(options(page)).toHaveText([/^\/skill:review/]);
  await page.keyboard.press("Tab");
  await expect(box(page)).toHaveText("/skill:review ");
  await expect(options(page)).toHaveCount(0);

  await box(page).fill("/");
  await page.keyboard.press("Escape");
  await expect(options(page)).toHaveCount(0);
  await page.keyboard.type("gre"); // it stays closed for this one
  await expect(options(page)).toHaveCount(0);
  await box(page).fill("");
  await box(page).fill("/gre");
  await page.keyboard.press("Enter");
  await page.keyboard.type("Ada");
  await expect(box(page)).toHaveText("/greet Ada");
  await page.keyboard.press("Enter");
  await expect(page.locator('[data-kind="custom"]')).toContainText("Hello, Ada!");
  await expect(box(page)).toHaveText("");

  await send(page, "work on it");
  await expect(status(page)).toHaveText("Working");
  const first = await sessionId(page);
  await box(page).fill("/new fix the login");
  await page.keyboard.press("Enter");
  await expect(page.getByText("Nothing can follow /new.")).toBeVisible();
  await expect(box(page)).toHaveText("/new fix the login");
  await box(page).fill("/");
  await page.keyboard.press("ArrowUp"); // from the first to the last
  await expect(options(page).last()).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter"); // /new
  await expect.poll(() => sessionId(page)).not.toBe(first);
  await expect(status(page)).toHaveText("Ready");
  expect(await timeline(page)).toEqual([]);
  await expect(box(page)).toBeFocused();
  const second = await sessionId(page);
  await box(page).fill("/cle");
  await options(page).first().click();
  await expect.poll(() => sessionId(page)).not.toBe(second);
  const sessions = page.getByRole("navigation").getByRole("listitem");
  await expect(sessions).toHaveCount(3);
  await sessions.last().getByRole("button").click();
  expect(await sessionId(page)).toBe(first);
  await expect(page.locator('[data-kind="assistant"]').last()).toHaveText("Worked.");

  await box(page).fill("/copy");
  await page.keyboard.press("Enter");
  await expect(page.getByText("Copied pi's last answer.")).toBeVisible();
  await expect(box(page)).toHaveText("");
  await box(page).press("ControlOrMeta+v");
  await expect(box(page)).toHaveText("Worked.");
  expect(m.prompts()).toEqual(["/greet Ada", "work on it"]);
});

test("a streamed answer goes on while a large picture arrives", async ({ machine }) => {
  const shot = { type: "image", data: noisePng(1000, 1000).toString("base64"), mimeType: "image/png" }; // 3 MB
  const words = Array.from({ length: 400 }, (_, i) => `word${i}`).join(" ");
  const m = machine({
    default: [
      { assistant: { tools: [{ name: "read", args: { path: "shot.png" } }] } },
      { tool: { content: [shot] } },
      { assistant: { text: words, chunk: 8, every: 25 } },
    ],
  });
  const page = await m.open();
  await startSession(page);
  m.slowNetwork();
  await send(page, "Read it");
  // How long the answer is, each 100 ms until the picture is there: 4 MB take four seconds.
  const lengths: number[] = [];
  for (let loaded = false; !loaded; await page.waitForTimeout(100)) {
    const text = await page.locator('[data-kind="assistant"]').allTextContents();
    lengths.push(text.join("").length);
    loaded = ((await widths(inTimeline(page)))[0] ?? 0) > 0;
  }
  const grown = lengths.filter((n, i) => i > 0 && n > (lengths[i - 1] ?? 0)).length;
  expect(lengths.length).toBeGreaterThan(20);
  expect(grown).toBeGreaterThan(5);
  await expect(page.locator('[data-kind="assistant"]').last()).toContainText("word399", { timeout: 30_000 });
});
