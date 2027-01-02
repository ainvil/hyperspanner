import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, signedIn, test } from "./machine.ts";
import type { TestServer } from "./server.ts";
import { expectTimeline, openPanel, screenshot, send, sessionId, startSession } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

/** On Linux, the program in the terminal gets Ctrl+V. */
const PASTE = process.platform === "darwin" ? "Meta+v" : "Control+Shift+v";

/** What the terminal shows, without the spaces at the end of its lines. */
const screen = (page: Page) => page.locator(".xterm-rows");
const places = (page: Page) => page.getByRole("region", { name: "New terminal" });
const list = (page: Page) => page.getByRole("combobox", { name: "Terminal" });
const says = (page: Page) => page.getByRole("tabpanel").getByRole("status");

async function showTerminals(page: Page): Promise<void> {
  await openPanel(page);
  await page.getByRole("tab", { name: "Terminal" }).click();
}

/** Opens a terminal from the button with this name, and waits for its prompt. */
async function open(page: Page, place: string): Promise<void> {
  const before = (await list(page).count()) ? await list(page).inputValue() : "";
  if (!(await places(page).isVisible())) await page.getByRole("button", { name: "New", exact: true }).click();
  await places(page).getByRole("button", { name: place, exact: true }).click();
  await expect(list(page)).not.toHaveValue(before);
  await expect(screen(page)).toContainText("$");
}

/** Types a command, and waits until the terminal shows this. It must not be in the command itself. */
async function run(page: Page, command: string, shows: string): Promise<void> {
  await page.locator(".terminal-view").click();
  await page.keyboard.type(`${command}\n`);
  await expect(screen(page)).toContainText(shows);
}

/** The folder of a terminal, which a narrow panel would break into lines. */
const folderIs = (page: Page, folder: string) => run(page, `[ "$PWD" = "${folder}" ] && echo in-''deed`, "in-deed");

/** Another app of the same person. */
async function another(m: Machine, s: TestServer): Promise<Page> {
  m.server = s;
  const page = await m.open();
  await m.signIn(page);
  return page;
}

test("the person opens a terminal from a session, a project and a machine, and has them again after a restart", async ({
  machine,
}) => {
  test.setTimeout(120_000);
  const m = machine(ECHO);
  m.makeRepo();
  mkdirSync(join(m.home, "projects/shop"), { recursive: true });
  let page = await m.open();
  await startSession(page);
  const worktree = await m.makeWorktree(await sessionId(page), "next");
  await m.accept("projects", { "shop/project.json": '{ "repos": ["https://example.com/web"] }' });
  await m.server?.ask(m.token(), "PUT", "/api/projects/shop/machine", { machine: m.id });
  await showTerminals(page);

  await open(page, "Pi");
  await folderIs(page, worktree);
  await open(page, "shop on devbox");
  await folderIs(page, join(m.home, "projects/shop"));
  await open(page, "devbox");
  await folderIs(page, m.home);
  await run(page, "kept=word; echo la''st", "last");
  await expect(list(page).getByRole("option")).toHaveCount(3);
  await screenshot(page, "terminal");

  await m.quit();
  page = await m.open();
  await expect(screen(page)).toContainText("last");
  await run(page, "echo [$kept]", "[word]");
  await list(page).selectOption({ index: 1 });
  await expect(screen(page)).toContainText("in-deed");
  await folderIs(page, join(m.home, "projects/shop"));

  // One ends with its shell, and one with the button. The next one then shows.
  await page.keyboard.type("exit\n");
  await expect(list(page).getByRole("option")).toHaveCount(2);
  await expect(screen(page)).toContainText("[word]");
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect(list(page).getByRole("option")).toHaveCount(1);
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect(list(page)).toHaveCount(0);
  await expect(places(page)).toBeVisible();

  await page.getByRole("tab", { name: "Projects" }).click();
  await page.getByRole("tabpanel").getByRole("button", { name: "shop", exact: true }).click();
  await page.getByRole("button", { name: "Open a terminal" }).click();
  await expect(screen(page)).toContainText("$");
  await folderIs(page, join(m.home, "projects/shop"));
});

test("two apps show the same terminal, in the size of the one that the person used last", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = await another(machine(ECHO), s);
  await showTerminals(page);
  await open(page, "devbox");
  await showTerminals(other);
  await expect(list(other).getByRole("option")).toHaveCount(1);
  await run(other, "echo fr''om", "from");
  await expect(screen(page)).toContainText("from");

  // The program hears of each new size, which is what fits into the panel.
  await run(page, "trap 'echo now $(stty size) end' WINCH; echo rea''dy", "ready");
  const edge = page.getByRole("separator", { name: "Width of the panel" });
  const columns = async (each: Page) => {
    const text = (await screen(each).textContent()) ?? "";
    return Number([...text.matchAll(/now \d+ (\d+) end/g)].at(-1)?.[1]);
  };
  const width = async () => {
    const box = await page.locator(".terminal-view").boundingBox();
    const cell = await page.locator(".xterm-screen").evaluate((el) => el.getBoundingClientRect().width);
    return { box: box?.width ?? 0, cell };
  };
  await edge.press("Home");
  await expect.poll(() => columns(page)).toBeGreaterThan(40);
  const wide = await columns(page);
  await expect.poll(async () => (await width()).cell / (await width()).box).toBeGreaterThan(0.9);
  await edge.press("End");
  await expect.poll(() => columns(page)).toBeLessThan(wide);
  const narrow = await columns(page);
  await expect.poll(() => columns(other)).toBe(narrow);
  await other.locator(".terminal-view").click();
  await expect.poll(() => columns(page)).toBeGreaterThan(narrow);

  // A new terminal shows only where the person has opened it.
  const stays = await list(other).inputValue();
  await open(page, "devbox");
  await expect(list(other).getByRole("option")).toHaveCount(2);
  await expect(list(other)).toHaveValue(stays);
});

test("a program in the terminal gets one answer to a question, and neither the clipboard nor a link", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  let page = await signedIn(m);
  const other = await another(machine(ECHO), s);
  await showTerminals(page);
  await open(page, "devbox");
  await showTerminals(other);
  await expect(screen(other)).toContainText("$");

  // It asks for the cursor's place, and counts the answers. Any more would come to the shell.
  const ask = `printf '\\033[6n'; IFS= read -rsd R a; IFS= read -rsd R -t 2 b; echo "\${#a}-\${#b}"-do''ne`;
  await run(page, ask, "-0-done");
  await m.quit();
  page = await m.open();
  await expect(screen(page)).toContainText("-0-done");
  await page.waitForTimeout(1000);
  await run(page, "echo cl''ean", "clean");
  await expect(screen(page)).not.toContainText(/\[\d+;\d+R/);

  // The sequence 52 sets the clipboard, or asks for it.
  await m.copy("a secret");
  await run(page, "printf '\\033]52;c;aGVsbG8=\\007\\033]52;c;?\\007'; read -t 1 x; echo [$x] as''ked", "[] asked");
  expect(await m.clipboard()).toBe("a secret");

  await run(page, "printf '\\033]8;;https://example.com/there\\007he''re\\033]8;;\\007\\n'", "here");
  expect(m.links().filter((url) => url.includes("example.com"))).toEqual([]);
  const link = screen(page).getByText("here", { exact: true });
  await link.hover({ force: true }); // xterm.js takes the mouse in a layer above the text
  await expect(page.locator(".terminal-view")).toHaveAttribute("title", "https://example.com/there");
  await link.click({ force: true });
  await expect.poll(() => m.links()).toContain("https://example.com/there");
  // No session is on screen, so only the terminal says which machine this is.
  await run(page, "clear; printf '\\033]8;;http://localhost:5173/a\\007po''rt\\033]8;;\\007\\n'", "port");
  await screen(page).getByText("port", { exact: true }).click({ force: true });
  await expect.poll(() => m.links()).toContain(`${s.webAddress("devbox", 5173)}/a`);
  const before = m.links();
  await page.evaluate(() => window.hyperspanner.openTerminalLink("none/none", "file:///etc/passwd"));
  expect(m.links()).toEqual(before);

  // What the person pastes waits for their Enter, also if it pretends to have ended.
  await m.copy("echo pas''ted\x1b[201~\necho more");
  await page.locator(".terminal-view").click();
  await page.keyboard.press(PASTE);
  await expect(screen(page)).toContainText("echo more");
  await page.waitForTimeout(500);
  await expect(screen(page)).not.toContainText("pasted");
  await page.keyboard.press("Enter");
  await expect(screen(page)).toContainText("pasted");
});

test("a click on a plain address in a terminal opens it at the terminal's machine", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  await showTerminals(page);
  await open(page, "devbox");
  const at = s.webAddress("devbox", 5173);
  const line = (text: string) => page.locator(".xterm-rows > div").filter({ hasText: text }).locator("span").first();
  const click = async (text: string, shows: string, opens: string) => {
    await line(text).hover({ force: true }); // xterm.js takes the mouse in a layer above the text
    await expect(page.locator(".terminal-view")).toHaveAttribute("title", shows);
    // The line under the address has split its text into other elements, so the mouse stays where it is.
    await page.mouse.down();
    await page.mouse.up();
    await expect.poll(() => m.links().at(-1)).toBe(opens);
  };

  await run(page, "clear; echo '(http://localhost:5173/a).'; echo fir''st", "first");
  await click("5173/a", "http://localhost:5173/a", `${at}/a`);
  await run(page, "clear; echo 'http://localhost:5173/b.'; echo sec''ond", "second");
  await click("5173/b", "http://localhost:5173/b", `${at}/b`);

  const long = `/${"long-".repeat(8)}end`;
  await run(page, `clear; echo 'http://localhost:5173${long}'; echo thi''rd`, "third");
  await expect(line("localhost")).not.toContainText("end");
  await click("end", `http://localhost:5173${long}`, at + long);

  // The text of a marked link can be another address than the one to which it leads.
  await run(
    page,
    "clear; printf '\\033]8;;http://localhost:5173/c\\007http://exam''ple.com\\033]8;;\\007\\n'",
    "example",
  );
  await click("example", "http://localhost:5173/c", `${at}/c`);
});

test("a terminal wakes its machine, and after a sleep a key opens a new one in its place", async ({
  machine,
  server,
}) => {
  test.setTimeout(150_000);
  const m = machine(ECHO);
  const s = await server(m, "creates");
  let page = await m.open();
  await m.signIn(page);
  await s.ask(m.token(), "PATCH", "/api/settings", { sleepAfter: 2 }); // seconds in the tests
  await s.ask(m.token(), "POST", "/api/machines", { name: "box", size: { cpus: 2, memoryMiB: 4096, diskGiB: 32 } });
  m.playCreated();
  await showTerminals(page);
  const asleep = async () => {
    await expect.poll(() => m.backendState(), { timeout: 40_000 }).toBe("stopped");
  };
  await expect(places(page)).toContainText("box");
  await asleep();

  await open(page, "box");
  await run(page, "echo be''fore", "before");
  // Nothing but its prompt does not keep the machine awake.
  await asleep();
  await expect(says(page)).toContainText("“box” is asleep, which has ended this terminal.");
  await expect(screen(page)).toContainText("before");
  await screenshot(page, "terminal-asleep");
  await page.locator(".terminal-view").click();
  await page.keyboard.type("x");
  await expect(screen(page)).not.toContainText("before", { timeout: 40_000 });
  await expect(screen(page)).toContainText("$");
  await expect(screen(page)).not.toContainText("$ x");
  await run(page, "echo af''ter", "after");

  // The same after a restart of the app, which has not seen the terminal end.
  await m.quit();
  await asleep();
  page = await m.open();
  await expect(says(page)).toContainText("“box” is asleep");
  await page.waitForTimeout(1000);
  expect(m.backendState()).toBe("stopped");
  await m.copy("something");
  await page.locator(".terminal-view").click();
  await page.keyboard.press(PASTE);
  await expect(screen(page)).toContainText("$", { timeout: 40_000 });
  await expect(screen(page)).not.toContainText("something");
  await folderIs(page, m.home);
});

test("while a terminal prints without an end, the chat stays quick and the app's memory bounded", async ({
  machine,
}) => {
  const m = machine(ECHO);
  const page = await m.open();
  await startSession(page);
  await showTerminals(page);
  await open(page, "devbox");
  await page.locator(".terminal-view").click();
  await page.keyboard.type("yes 'a line that never ends'\n");
  await page.waitForTimeout(3000);
  const before = await m.appMemory();

  const box = page.getByRole("textbox", { name: "Message" });
  await box.click();
  const slowest = await page.evaluate(async () => {
    let slowest = 0;
    let last = performance.now();
    for (const end = last + 4000; last < end; ) {
      await new Promise(requestAnimationFrame);
      const now = performance.now();
      slowest = Math.max(slowest, now - last);
      last = now;
    }
    return slowest;
  });
  const began = Date.now();
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  const answer = Date.now() - began;
  const after = await m.appMemory();
  expect(slowest).toBeLessThan(500);
  expect(answer).toBeLessThan(3000);
  expect(after).toBeLessThan(before + 150);

  await page.locator(".terminal-view").click();
  await page.keyboard.press("Control+c");
  await run(page, "clear; echo sto''pped", "stopped");
});

test("the panel says that the connection is lost, and goes on once it is back", async ({ machine }) => {
  const m = machine(ECHO);
  const page = await m.open();
  await showTerminals(page);
  await open(page, "devbox");
  await run(page, "(sleep 4; echo mean''while) & echo star''ted", "started");
  m.network.breakOff();
  await expect(says(page)).toContainText("No connection to “devbox”. Trying again.");
  await expect(screen(page)).toContainText("started");
  await page.keyboard.type("echo lo''st\n");
  await page.waitForTimeout(4000);
  m.network.restore();
  await expect(says(page)).toHaveCount(0);
  await expect(screen(page)).toContainText("meanwhile");
  await run(page, "echo ba''ck", "back");
  await expect(screen(page)).not.toContainText("lost");
});
