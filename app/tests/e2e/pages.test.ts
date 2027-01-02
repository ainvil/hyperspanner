// The server's own pages, in a browser with the size of a phone.

import { once } from "node:events";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import path from "node:path";
import { expect, type Page } from "@playwright/test";
import { test as base, type Machine } from "./machine.ts";
import { TestServer } from "./server.ts";

/** Has the runner of `m` join, which may have just started. */
async function join(m: Machine, token: string, server: TestServer): Promise<void> {
  await expect.poll(() => existsSync(path.join(m.state, "sockets/runner.sock"))).toBe(true);
  await m.joinWith(token, server.runnerAddress);
}

/** A server with a backend, whose machines are files in this folder (server/tests/fake-backend/main.go). */
class Backend {
  private constructor(
    readonly server: TestServer,
    readonly folder: string,
  ) {}

  static async create(folder: string): Promise<Backend> {
    mkdirSync(folder, { recursive: true });
    return new Backend(await TestServer.create(folder), folder);
  }

  /** Has the runner of `m` join as the machine with this ID, as the service on a new machine does. */
  async boot(m: Machine, id: string): Promise<void> {
    const file = path.join(this.folder, `${id}.token`);
    await expect.poll(() => existsSync(file)).toBe(true);
    await join(m, readFileSync(file, "utf8").split("\n")[1] ?? "", this.server);
  }

  /** Whether the backend still has the machine. */
  has(id: string): boolean {
    return existsSync(path.join(this.folder, `${id}.json`));
  }
}

const test = base.extend<{ backend: Backend }>({
  // biome-ignore lint/correctness/noEmptyPattern: Playwright reads the names of the fixtures from this pattern
  backend: async ({}, use, info) => {
    const backend = await Backend.create(info.outputPath("backend"));
    await use(backend);
    await backend.server.end();
  },
});

test.use({ viewport: { width: 320, height: 640 }, isMobile: true, hasTouch: true });

async function signIn(page: Page, server: TestServer, sub = "ada"): Promise<void> {
  await page.goto(server.address);
  await page.getByRole("link", { name: "Sign in" }).click();
  await page.getByLabel("sub").fill(sub);
  await page.getByRole("button", { name: "Sign in" }).click();
}

/** Nothing on the page is wider than the screen. */
async function fits(page: Page): Promise<void> {
  const [wide, screen] = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
  expect(wide, page.url()).toBeLessThanOrEqual(screen ?? 0);
  expect(screen).toBe(320);
}

const open = async (page: Page, link: string) => {
  await page.getByRole("link", { name: link }).click();
  await fits(page);
};
const press = (page: Page, button: string) => page.getByRole("button", { name: button, exact: true }).click();

test("a person creates, stops, starts and deletes a machine", async ({ page, machine, backend }) => {
  test.setTimeout(120_000);
  // The tests' server counts a minute as a second. So the machine must not follow the usual 30 minutes here, and its own time below is longer than this test can last.
  await backend.server.ask(await backend.server.signInApp(), "PATCH", "/api/settings", { sleepAfter: "never" });
  await signIn(page, backend.server);
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();
  await fits(page);
  await open(page, "Add a machine");
  const form = page.locator("form").filter({ hasText: "Processors" });
  await form.getByLabel("Name").fill("devbox");
  await form.getByLabel("Memory in GiB").fill("2");
  await form.getByRole("button").click();

  // The page follows the machine by itself.
  await expect(page.getByRole("status")).toHaveText("Is created, and has yet to join");
  await fits(page);
  const id = page.url().split("/").at(-1) ?? "";
  const m = machine({});
  m.makeRepo();
  await backend.boot(m, id);
  await expect(page.getByRole("status")).toHaveText("Running");
  await expect(page.getByText("2048 MiB of memory")).toBeVisible();

  await open(page, "Settings");
  await page.getByRole("radio", { name: "After this many minutes" }).check();
  await page.getByLabel("Minutes", { exact: true }).fill("300");
  await press(page, "Save");
  await expect(page.getByText("After 300 minutes without use.")).toBeVisible();

  await press(page, "Stop");
  await expect(page.getByRole("status")).toHaveText("Stopped");
  await press(page, "Start");
  await expect(page.getByRole("status")).toHaveText("Running");
  await open(page, "Back");
  await expect(page.getByRole("list", { name: "Machines" }).getByRole("listitem")).toHaveText(/devbox\s*Running/);
  await open(page, "Change when machines sleep");
  await open(page, "Back");

  // Its work would be lost, so the server shows that first.
  const long = `${"a-long-name-".repeat(15)}.txt`;
  writeFileSync(path.join(m.home, "project", long), "");
  await open(page, "devbox");
  await open(page, "Delete…");
  await page.getByLabel("To go on, type the name").fill("another");
  await press(page, "Delete");
  await expect(page.getByRole("alert")).toHaveText("That is not the name of the machine, so nothing has changed.");
  await open(page, "Back");
  await page.getByLabel("To go on, type the name").fill("devbox");
  await press(page, "Delete");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Delete “devbox” and lose this?", {
    timeout: 30_000,
  });
  await expect(page.getByText(long)).toBeVisible();
  await fits(page);
  expect(backend.has(id)).toBe(true);
  await page.getByLabel("To go on, type the name").fill("devbox");
  await press(page, "Delete and lose this");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("This machine is not in your list", {
    timeout: 30_000,
  });
  expect(backend.has(id)).toBe(false);
  await open(page, "Back");
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();
});

test("a person adds a machine with a command, and removes an app", async ({ page, machine, backend }) => {
  const { server } = backend;
  const token = await server.signInApp();
  await signIn(page, server);
  await open(page, "Add a machine");
  const form = page.locator("form").filter({ hasText: "Get the command" });
  await form.getByLabel("Name").fill("old box");
  await form.getByRole("button").click();
  await fits(page);
  const command = (await page.locator("pre").textContent()) ?? "";
  expect(command).toContain(`curl -fsSL '${server.address}/install-runner.sh' | HYPERSPANNER_TOKEN=`);
  await open(page, "See whether the machine has joined");
  await expect(page.getByRole("status")).toHaveText("Not connected");
  await join(machine({}), /TOKEN=(\S+)/.exec(command)?.[1] ?? "", server);
  await expect(page.getByRole("status")).toHaveText("Connected");
  await open(page, "New command…");
  await open(page, "Back");
  await open(page, "Remove…");
  await press(page, "Remove");
  await expect(page.getByText("You have not added a machine yet.")).toBeVisible();

  const apps = page.getByRole("list", { name: "Signed-in apps" });
  await expect(apps.getByRole("listitem")).toHaveCount(2);
  await apps.getByRole("listitem").filter({ hasText: "Ada's Mac" }).getByRole("link").click();
  await fits(page);
  await press(page, "Remove");
  await expect(apps.getByRole("listitem")).toHaveCount(1);
  await expect(server.ask(token, "GET", "/api/apps")).rejects.toThrow("This app was removed on the server.");
  await open(page, "Sign out");
  await press(page, "Sign out");
  await expect(page.getByText("Sign in to manage your machines and apps.")).toBeVisible();
});

test("nobody else sees or changes anything", async ({ page, browser, backend }) => {
  const { server } = backend;
  const token = await server.signInApp();
  const { machine } = (await server.ask(token, "POST", "/api/machines", { name: "devbox" })) as {
    machine: { id: string };
  };
  const address = `${server.address}/machines/${machine.id}`;

  const stranger = await (await browser.newContext()).newPage();
  for (const url of [server.address, address, `${address}/remove`]) {
    expect((await stranger.goto(url))?.status()).toBe(401);
    await expect(stranger.getByText("devbox")).toBeHidden();
  }
  await signIn(stranger, server, "eve");
  await expect(stranger.getByText("You are not on the list")).toBeVisible();
  expect((await stranger.goto(address))?.status()).toBe(401);

  // Two pages of others: one on another site, and one of a program on the same computer. The browser sends the cookie with a request from the second one.
  await signIn(page, server);
  await page.goto(address);
  await expect(page.getByRole("heading", { name: "devbox" })).toBeVisible();
  const evil: Server = createServer((_, res) => {
    res.setHeader("Content-Type", "text/html");
    res.end(`<form method="post" action="${address}/remove"><button>Win a prize</button></form>`);
  }).listen(0, "127.0.0.1");
  await once(evil, "listening");
  const { port } = evil.address() as { port: number };
  try {
    for (const host of ["localhost", "127.0.0.1"]) {
      await page.goto(`http://${host}:${port}`);
      await press(page, "Win a prize");
      await expect(page.getByRole("alert")).toContainText("so nothing has changed");
    }
  } finally {
    evil.close();
  }
  await page.goto(address);
  await expect(page.getByRole("heading", { name: "devbox" })).toBeVisible();
});
