import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, send, startSession, status } from "./window.ts";

/** Pi says how each question was answered. */
const ask = (dialog: object, answer = "*", text = "{answer}") => [
  // biome-ignore lint/suspicious/noThenProperty: the fake pi's scenario names it so
  { dialog, then: { [answer]: [{ assistant: { text } }] } },
];
const SCENARIO = {
  prompts: [
    { match: "^select", steps: ask({ method: "select", title: "Which\nbranch?", options: ["main", "next", "old"] }) },
    { match: "^confirm", steps: ask({ method: "confirm", title: "Delete it?", message: "rm -rf build" }) },
    { match: "^input", steps: ask({ method: "input", title: "Name?", placeholder: "a name" }) },
    {
      match: "^editor",
      steps: ask({ method: "editor", title: "Plan?", prefill: "Line 1" }, "Line 1\nLine 2", "Two lines."),
    },
    { match: "^timeout", steps: ask({ method: "select", title: "Soon?", options: ["yes"], timeout: 2500 }) },
  ],
  default: [{ assistant: { text: "Fine." } }],
};

const question = (page: Page) => page.getByRole("dialog");
const message = (page: Page) => page.getByRole("textbox", { name: "Message" });
const answered = (page: Page, prompt: string, answer: string) =>
  expect.poll(() => page.locator(".item").allTextContents()).toEqual(expect.arrayContaining([prompt, answer]));

test("the person answers each kind of question with the keyboard", async ({ machine }) => {
  const page = await machine(SCENARIO).open();
  await startSession(page);

  await send(page, "select");
  await expect(question(page)).toBeFocused();
  await page.keyboard.press("Enter"); // a key that comes too late for the text box answers nothing
  await page.keyboard.press("2");
  await page.keyboard.press("ArrowDown");
  await expect(page.getByRole("button", { name: "old" })).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("Enter");
  await answered(page, "select", "next");
  await expect(question(page)).toHaveCount(0);
  await expect(message(page)).toBeFocused();

  await send(page, "confirm");
  await expect(question(page)).toContainText("rm -rf build");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await answered(page, "confirm", "true");

  await send(page, "input");
  await expect(page.getByPlaceholder("a name")).toBeFocused();
  await page.keyboard.type("Ada");
  await page.keyboard.press("Enter");
  await answered(page, "input", "Ada");

  await send(page, "editor");
  const editor = question(page).getByRole("textbox");
  await expect(editor).toHaveValue("Line 1");
  await expect(editor).toBeFocused();
  await page.keyboard.press("Control+End");
  await page.keyboard.press("Enter");
  await page.keyboard.type("Line 2");
  await page.keyboard.press("Control+Enter");
  await answered(page, "editor", "Two lines.");
  await expect(message(page)).toBeFocused();
});

test("the person cancels a question, and Escape keeps an answer that they have begun", async ({ machine }) => {
  const page = await machine(SCENARIO).open();
  await startSession(page);
  await send(page, "confirm");
  await page.getByRole("button", { name: "No", exact: true }).click();
  await answered(page, "confirm", "false");
  await send(page, "select");
  await expect(question(page)).toBeFocused();
  await page.keyboard.press("Escape");
  await answered(page, "select", "cancelled");
  await send(page, "input");
  await page.getByPlaceholder("a name").fill("Ada");
  await page.keyboard.press("Escape");
  await expect(page.getByPlaceholder("a name")).toHaveValue("Ada");
  await question(page).getByRole("button", { name: "Cancel" }).click();
  await expectTimeline(page, [
    "user: confirm",
    "assistant: false",
    "user: select",
    "assistant: cancelled",
    "user: input",
    "assistant: cancelled",
  ]);
});

test("one press of Escape cancels a question or stops the run, and never both", async ({ machine }) => {
  const dialog = { method: "confirm", title: "Go on?" };
  const page = await machine({
    // biome-ignore lint/suspicious/noThenProperty: the fake pi's scenario names it so
    default: [{ dialog, then: { "*": [{ dialog, then: { "*": [{ wait: 60_000 }] } }] } }],
  }).open();
  await startSession(page);
  await send(page, "hello");
  const stop = page.getByRole("button", { name: "Stop" });
  await expect(question(page)).toBeFocused();
  const first = await question(page).elementHandle();
  await page.keyboard.down("Escape");
  await expect.poll(() => first?.evaluate((el) => el.isConnected)).toBe(false);
  await expect(question(page)).toBeFocused();
  await page.keyboard.down("Escape"); // held, so it repeats
  await page.waitForTimeout(300);
  await expect(question(page)).toBeFocused();
  await page.keyboard.up("Escape");

  await page.keyboard.down("Escape");
  await expect(message(page)).toBeFocused();
  await page.keyboard.down("Escape");
  await page.waitForTimeout(300);
  await expect(stop).toBeVisible();
  await page.keyboard.up("Escape");
  await page.keyboard.press("Escape");
  await expect(stop).toHaveCount(0);
});

test("an open question is there again when the app opens again", async ({ machine }) => {
  const m = machine(SCENARIO);
  let page = await m.open();
  await startSession(page);
  await send(page, "select");
  await expect(question(page)).toBeVisible();
  await m.quit();
  page = await m.open();
  await expect(question(page)).toContainText("Which\nbranch?");
  await page.getByRole("button", { name: "main" }).click();
  await expectTimeline(page, ["user: select", "assistant: main"]);
});

test("a question leaves the keyboard with a message that the person writes, and goes when its time is up", async ({
  machine,
}) => {
  const page = await machine({
    ...SCENARIO,
    prompts: [
      { match: "^slow", steps: [{ wait: 1500 }, ...ask({ method: "confirm", title: "Now?" })] },
      ...SCENARIO.prompts,
    ],
  }).open();
  await startSession(page);
  await send(page, "slow");
  await page.keyboard.type("1 more thing");
  await expect(question(page)).toBeVisible();
  await page.keyboard.type("!");
  await expect(message(page)).toHaveText("1 more thing!");
  await page.getByRole("button", { name: "Yes" }).click();
  await answered(page, "slow", "true");

  await send(page, "confirm");
  await expect(question(page)).toBeFocused();
  await page.keyboard.type("1 more thing");
  await expect(message(page)).toHaveText("more thing"); // the number chose, and the rest began a message
  await page.getByRole("button", { name: "Yes" }).click();
  await answered(page, "confirm", "true");

  await message(page).fill("timeout");
  await message(page).press("Enter");
  await expect(question(page)).toContainText("Pi goes on without an answer in");
  await expect(question(page)).toHaveCount(0);
  await answered(page, "timeout", "timeout");
});

test("the list names a session that asks, and what the person typed stays while another one is open", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await send(page, "input");
  await page.getByPlaceholder("a name").fill("Ada");
  await startSession(page);
  const row = page.getByRole("navigation").getByRole("button", { name: "input" });
  await expect(row).toContainText("Asks a question");
  await expect(question(page)).toHaveCount(0);
  m.network.delay = 300;
  await row.click();
  await expect(status(page)).toHaveText("Asks a question");
  await expect(page.getByPlaceholder("a name")).toHaveValue("Ada");
  await expect(page.getByPlaceholder("a name")).toBeFocused();
  await page.keyboard.press("Enter"); // the app is still connecting to the session again
  await expectTimeline(page, ["user: input", "assistant: Ada"]);
  await expect(row).toContainText("Ready");
});

test("the text of an answer that waits for the connection stays in its question until pi has it", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await startSession(page);
  await send(page, "input");
  await page.getByPlaceholder("a name").fill("Ada");
  await startSession(page);
  await send(page, "other");
  await expectTimeline(page, ["user: other", "assistant: Fine."]);
  const row = (name: string) => page.getByRole("navigation").getByRole("button", { name });
  m.network.delay = 1000;
  await row("input").click();
  await expect(page.getByPlaceholder("a name")).toBeFocused();
  await page.keyboard.press("Enter");
  await row("other").click();
  await expect(question(page)).toHaveCount(0);
  await row("input").click();
  await expect(page.getByPlaceholder("a name")).toHaveValue("Ada");
  m.network.breakOff();
  await expect(page.getByText("The connection to the session ended")).toBeVisible();
  await expect(page.getByPlaceholder("a name")).toHaveValue("Ada");
  m.network.delay = 0;
  m.network.restore();
  await expect(async () => {
    await page.getByPlaceholder("a name").press("Enter", { timeout: 1000 });
    await expect(question(page)).toHaveCount(0, { timeout: 1000 });
  }).toPass({ timeout: 30_000 });
  await expectTimeline(page, ["user: input", "assistant: Ada"]);
});

test("an answer that waited for the connection comes back if the question has ended meanwhile", async ({ machine }) => {
  const m = machine({ default: ask({ method: "input", title: "Name?", timeout: 5000 }) });
  const page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await question(page).getByRole("textbox").fill("Ada");
  await startSession(page);
  const row = page.getByRole("navigation").getByRole("button", { name: "hello" });
  await expect(row).toContainText("Asks a question");
  await expect(row).toContainText("Ready", { timeout: 10_000 });
  m.network.delay = 300;
  await row.click();
  await expect(question(page).getByRole("textbox")).toBeFocused(); // what the app saw last
  await page.keyboard.press("Enter");
  await expect(page.getByText("You had typed: Ada")).toBeVisible();
  await expect(question(page)).toHaveCount(0);
  await expectTimeline(page, ["user: hello", "assistant: timeout"]);
});

test("the rest of an answer does not go to pi as a message if the question ends meanwhile", async ({ machine }) => {
  const m = machine({ default: ask({ method: "input", title: "Name?", timeout: 3000 }) });
  const page = await m.open();
  await startSession(page);
  await send(page, "hello");
  await expect(question(page).getByRole("textbox")).toBeFocused();
  await page.keyboard.type("Ada");
  await expect(question(page)).toHaveCount(0);
  await page.keyboard.type(" Lovelace");
  await page.keyboard.press("Enter");
  await expect(page.getByText("You had typed: Ada")).toBeVisible();
  await expect(message(page)).toHaveText("");
  await expectTimeline(page, ["user: hello", "assistant: timeout"]);
  expect(m.prompts()).toEqual(["hello"]);
});
