import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import react from "@vitejs/plugin-react";
import { build, type PreviewServer, preview } from "vite";
import { alias } from "../../electron.vite.config.ts";
import { test } from "./machine.ts";
import { send, startSession, status, widths } from "./window.ts";

const ANSWER = `## What I did

I made \`greet\` **polite**. See [the docs](https://example.com/greet) &amp; the table:

| Name | Greeting |
| --- | --- |
| \`Ada\` | Hello |

1. Changed the function
2. Ran the tests
   - [x] all of them

\`\`\`ts
export const greeting: string = greet("Ada");
\`\`\`
`;

const PATCH = `--- src/greet.ts
+++ src/greet.ts
@@ -40,4 +40,5 @@
 export function greet(name: string) {
-  return "Hey " + name;
+  // Be polite.
+  return greeting(name);
 }
 
`;

const call = (name: string, args: object, result: object) => [
  { assistant: { tools: [{ name, args }] } },
  { tool: { name, ...result } },
];

const lines = (n: number) => Array.from({ length: n }, (_, i) => `test ${i + 1} passed`).join("\n");

/** `ms`: how long the edit takes, and how long the command runs after its first lines. */
const work = (ms: number) => ({
  default: [
    { assistant: { thinking: "The greeting should be *polite*." } },
    ...call(
      "read",
      { path: "src/greet.ts", offset: 40 },
      { output: 'export function greet(name: string) {\n  return "Hey " + name;\n}\n' },
    ),
    ...call(
      "edit",
      {
        path: "src/greet.ts",
        edits: [{ oldText: '  return "Hey " + name;\n', newText: "  // Be polite.\n  return greeting(name);\n" }],
      },
      { duration: ms, output: "Successfully replaced 1 block(s).", details: { patch: PATCH } },
    ),
    ...call(
      "write",
      { path: "NOTES.md", content: "# Notes\n\nGreet people politely.\n" },
      { output: "Successfully wrote 33 bytes" },
    ),
    ...call("grep", { pattern: "greet", path: "src" }, { output: "src/greet.ts:40: export function greet\n" }),
    ...call(
      "bash",
      { command: "npm test -- --color" },
      {
        updates: ["\u001b[1mRunning the tests\u001b[0m\n", "."],
        every: ms,
        output: `\u001b[1mRunning the tests\u001b[0m\n${lines(40)}\n\u001b[32m40 passed\u001b[0m\n`,
      },
    ),
    ...call("bash", { command: "false" }, { output: "Command exited with code 1", isError: true, exitCode: 1 }),
    ...call("mcp__figma__get_file", { fileKey: "abc123" }, { output: '{"pages":3}' }),
    { assistant: { text: ANSWER } },
  ],
});

const card = (page: Page, title: string) =>
  page.locator(".card").filter({ has: page.getByTitle(title, { exact: true }) });

/** Where the tests put screenshots, if the person who runs them asks for some. */
async function screenshot(page: Page, name: string): Promise<void> {
  const folder = process.env.SCREENSHOTS;
  if (!folder) return;
  mkdirSync(folder, { recursive: true });
  await page.screenshot({ path: join(folder, `${name}.png`) });
}

const colours = (page: Page, text: string) =>
  page
    .getByText(text, { exact: true })
    .first()
    .evaluate((e) => [getComputedStyle(e).color, getComputedStyle(document.body).color]);

/** The answer as it stays: while the run goes on, and after the app is opened again. */
async function expectAnswer(page: Page): Promise<void> {
  await expect(page.getByRole("heading", { name: "What I did" })).toBeVisible();
  await expect(page.getByText("I made greet polite. See the docs & the table:")).toBeVisible();
  await expect(page.getByRole("cell", { name: "Hello" })).toBeVisible();
  await expect(page.getByRole("checkbox")).toBeChecked();
  const [keyword, text] = await colours(page, "export");
  expect(keyword).not.toBe(text);
  const shell = card(page, "$ npm test -- --color");
  await expect(shell.getByText("40 passed", { exact: true })).toBeVisible();
  await expect(shell.getByText("test 1 passed")).toHaveCount(0);
}

test("shows the work of a run with its cards, while it streams and after the app is opened again", async ({
  machine,
}) => {
  const m = machine(work(2500));
  let page = await m.open();
  await startSession(page);
  await send(page, "Make the greeting polite");

  // The host does not know yet where in the file the lines are.
  const edit = card(page, "Edit src/greet.ts");
  await expect(edit.getByText("Running")).toBeVisible();
  await expect(edit.getByText("// Be polite.")).toBeVisible();
  await expect(edit.getByText("+2")).toBeVisible();
  await expect(edit.getByText("41", { exact: true })).toHaveCount(0);
  await screenshot(page, "running");
  await expect(edit.getByText("41", { exact: true }).first()).toBeVisible();

  const shell = card(page, "$ npm test -- --color");
  await expect(shell.getByText("Running the tests")).toBeVisible();
  await expect(shell.getByText("Running", { exact: true })).toBeVisible();
  await expect(status(page)).toHaveText("Ready");
  await expectAnswer(page);
  await screenshot(page, "answer");

  await m.quit();
  page = await m.open();
  await expectAnswer(page);
  await page.emulateMedia({ colorScheme: "dark" });
  await screenshot(page, "dark");
  const again = card(page, "$ npm test -- --color");
  await again.getByRole("button", { name: "Show all 42 lines" }).click();
  await expect(again.getByText("test 1 passed")).toBeVisible();

  // Rows that are off screen lose their components, but not what the person opened.
  await page.locator(".timeline").evaluate((e) => e.scrollTo(0, 0));
  await expect(card(page, "Edit src/greet.ts").getByText("41", { exact: true }).first()).toBeVisible();
  await screenshot(page, "dark-diff");
  await page.locator(".timeline").evaluate((e) => e.scrollTo(0, e.scrollHeight));
  await expect(again.getByText("test 1 passed")).toBeAttached();
});

const PIXEL = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

test("a long output, a long diff, a thought and a picture", async ({ machine }) => {
  const output = Array.from({ length: 3000 }, (_, i) => `line ${i + 1}`).join("\n");
  const added = Array.from({ length: 60 }, (_, i) => `+const v${i} = ${i};\n`).join("");
  const patch = `--- a.ts\n+++ a.ts\n@@ -100,0 +100,60 @@\n${added}`;
  const picture = [{ type: "image", data: PIXEL, mimeType: "image/png" }];
  const m = machine({
    default: [
      { assistant: { thinking: "Let me *look*." } },
      ...call("bash", { command: "seq 3000" }, { output }),
      ...call("edit", { path: "a.ts", edits: [] }, { details: { patch } }),
      ...call("read", { path: "dot.png" }, { content: picture }),
      { assistant: { text: ">".repeat(3000) } },
      {
        assistant: {
          text: "See [the docs] or [the file](src/a.ts).\n\n[the docs]: https://example.com/a?b=1&amp;c=2",
          chunk: 4,
          every: 60,
        },
      },
    ],
  });
  const page = await m.open();
  await startSession(page);
  await send(page, "Go");
  await expect(page.getByText(">>>>>>>>")).toBeAttached(); // so many levels did not end the window
  await expect.poll(() => widths(page.locator(".picture img"))).toEqual([1]); // the picture itself, one pixel wide
  const link = page.getByRole("link", { name: "the docs" });
  // The address grows with the answer, and its end can show later than the status "Ready".
  await expect(link).toHaveAttribute("href", "https://example.com/a?b=1&c=2");
  const opened = await m.catchLinks();
  await link.click();
  await expect.poll(opened).toEqual(["https://example.com/a?b=1&c=2"]);
  await expect(page.getByRole("link")).toHaveCount(1); // a path leads nowhere yet

  await page.getByText("Thought").click();
  await expect(page.locator("em", { hasText: "look" })).toBeVisible();
  const edit = card(page, "Edit a.ts");
  await edit.getByRole("button", { name: "Show all 60 lines" }).click();
  await expect(edit.getByRole("button", { name: /Show all/ })).toHaveCount(0);

  await page.locator(".timeline").evaluate((e) => e.scrollTo(0, 0));
  const shell = card(page, "$ seq 3000");
  await expect(shell.getByText("line 3000")).toBeAttached();
  await shell.getByRole("button", { name: "Show all of the output" }).click();
  await expect(shell.getByText("line 1\nline 2\n")).toBeAttached();
  await shell.getByRole("button", { name: "seq 3000" }).click();
  await expect(shell.getByText("line 3000")).toHaveCount(0);
});

test("all of an output goes on growing while the command runs", async ({ machine }) => {
  const some = `first line\n${"more\n".repeat(5000)}`;
  const page = await machine({
    default: call(
      "bash",
      { command: "make" },
      { updates: [some, "half way\n", ""], every: 3000, output: `${some}done` },
    ),
  }).open();
  await startSession(page);
  await send(page, "Go");
  await page.getByRole("button", { name: "Show all of the output" }).click();
  await expect(page.getByText("first line")).toBeAttached();
  await expect(page.getByText("half way")).toBeAttached();
  await expect(page.getByText("Running", { exact: true })).toBeAttached();
  await expect(page.getByText("done")).toBeAttached();
  await expect(page.getByText("first line")).toBeAttached();
});

test.describe("with a mod whose cards throw", () => {
  let out: string;
  let server: PreviewServer;

  // Until the app loads mods from a folder, only a page of its own can have one more.
  test.beforeAll(async () => {
    out = mkdtempSync(join(tmpdir(), "hs-page-"));
    const page = { root: join(import.meta.dirname, "broken-mod"), configFile: false, logLevel: "warn" } as const;
    await build({ ...page, plugins: [react()], resolve: { alias }, build: { outDir: out, emptyOutDir: true } });
    server = await preview({ ...page, build: { outDir: out }, preview: { host: "127.0.0.1", port: 0 } });
  });
  test.afterAll(async () => {
    await server.close();
    rmSync(out, { recursive: true });
  });

  test("shows an error that names the mod, and the rest of the timeline stays usable", async ({ machine }) => {
    const { port } = server.httpServer.address() as AddressInfo;
    const page = await machine(work(1000)).open(`http://127.0.0.1:${port}/`);
    await startSession(page);
    await send(page, "Make the greeting polite");
    const errors = page.locator('[data-kind="tool"]').getByText("The mod “broken” could not draw this: no such colour");
    await expect(errors).toHaveCount(2);
    await expect(page.getByRole("heading", { name: "What I did" })).toBeVisible();
    await expect(status(page)).toHaveText("Ready");
    await screenshot(page, "broken-mod");
    await card(page, "mcp figma · get_file").getByRole("button").click();
    await expect(page.getByText("abc123")).toBeVisible();
    await page.locator(".timeline").evaluate((e) => e.scrollTo(0, 0));
    await expect(page.getByText("read is done")).toBeVisible(); // its card threw while the call ran
    await expect(card(page, "Edit src/greet.ts").getByText("// Be polite.")).toBeVisible();
    await send(page, "Thanks");
    await expect(page.locator('[data-kind="user"]', { hasText: "Thanks" })).toBeVisible();
  });
});
