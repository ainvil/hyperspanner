// The panels of the larger samples in docs/samples. The Go tests of the server check what their other parts do.

import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, utimesSync, writeFileSync } from "node:fs";
import { createServer, type RequestListener } from "node:http";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, signedIn, test } from "./machine.ts";
import { startPluginHost } from "./plugin-host.ts";
import { ownPort } from "./port.ts";
import type { TestServer } from "./server.ts";
import { screenshot } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };
const panel = (page: Page) => page.getByRole("tabpanel");

/** Links a sample as it is, and says yes to its other part. */
async function install(m: Machine, s: TestServer, name: string, part: "server" | "machine"): Promise<void> {
  const folder = join(import.meta.dirname, "../../docs/samples", name);
  const files = readdirSync(folder).map((file) => [file, readFileSync(join(folder, file), "utf8")]);
  await m.linkPlugin(name, Object.fromEntries(files));
  const place = { machine: m.id, folder: join(m.home, "plugins", name) };
  await expect(() => s.ask(m.token(), "POST", `/api/plugins/${name}/${part}`, place)).toPass(); // once it is built
}

/** A service that the plugins reach at this address. */
async function fakeService(answer: RequestListener): Promise<{ address: string; stop: () => void }> {
  const { port, release } = await ownPort();
  const service = createServer(answer).listen(port, "127.0.0.1");
  const stop = () => {
    service.close();
    service.closeAllConnections();
    release();
  };
  return { address: `http://127.0.0.1:${port}`, stop };
}

test("the sample lists the issues of a repo, and starts a session for one", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const open = Array.from({ length: 120 }, (_, i) => ({
    number: 120 - i,
    title: `The issue ${120 - i}`,
    html_url: `https://github.example.com/acme/shop/issues/${120 - i}`,
    ...(i % 2 && { pull_request: {} }),
  }));
  const github = await fakeService((req, res) => {
    const url = new URL(req.url ?? "", "http://github");
    const first = (Number(url.searchParams.get("page")) - 1) * 100;
    const known = url.pathname === "/repos/acme/shop/issues" && url.searchParams.get("state") === "open";
    const allowed = known && req.headers.authorization === "Bearer the-github-token";
    res.statusCode = allowed ? 200 : 404;
    res.end(JSON.stringify(allowed ? open.slice(first, first + 100) : { message: "Not Found" }));
  });
  const stop = startPluginHost(m, s, { GITHUB_API_URL: github.address, GITHUB_TOKEN: "the-github-token" });
  try {
    await install(m, s, "github-issues", "server");
    const save = async (repo: string) => {
      await page.getByLabel("Repo").fill(repo);
      await page.getByLabel("Folder there").fill("~/project");
      await page.getByRole("button", { name: "Save" }).click();
    };
    await save("acme");
    await expect(panel(page).getByRole("alert")).toHaveText("A repo is written as owner/name.");
    await save("acme/other");
    await expect(panel(page).getByRole("alert")).toContainText("GitHub has no repo acme/other");
    await page.getByRole("button", { name: "Settings" }).click();
    await expect(page.getByLabel("Repo")).toHaveValue("acme/other");
    await save("acme/shop");
    const issues = page.getByRole("list", { name: "Issues" }).getByRole("listitem");
    await expect(issues).toHaveCount(60); // without the pull requests
    await expect(panel(page).getByRole("alert")).toHaveCount(0);

    const issue = issues.filter({ hasText: "The issue 118" });
    await issue.getByRole("link").click();
    await expect.poll(() => m.links().at(-1)).toBe("https://github.example.com/acme/shop/issues/118");
    // A second click while the session starts does not start another one.
    await issue.getByRole("button", { name: "Start a session" }).evaluate((button: HTMLElement) => {
      button.click();
      button.click();
    });
    await issue.getByRole("button", { name: "Its session" }).click();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("The issue 118");
    await expect(page.getByRole("region", { name: "Message of a plugin" })).toContainText(
      "Work on the issue #118 of acme/shop: “The issue 118”",
    );
    await screenshot(page, "sample-github-issues");
    await expect(page.getByText("Started by the plugin “GitHub issues”")).toHaveCount(2); // in the list and the chat

    // It still knows the session after the window has loaded again.
    await page.reload();
    await expect(issues.getByRole("button", { name: "Its session" })).toHaveCount(1);
    expect(await page.content()).not.toContain("the-github-token");
  } finally {
    await stop();
    github.stop();
  }
});

test("the sample removes the old worktrees that the person chooses, and keeps those with work", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  m.makeRepo();
  mkdirSync(join(m.home, "projects"));
  m.git("", "clone", "--quiet", join(m.home, "remote.git"), "projects/shop");
  const path = (name: string) => join(m.home, "worktrees", name);
  const ages = (name: string) => {
    const own = m.git(`worktrees/${name}`, "rev-parse", "--absolute-git-dir");
    const then = Date.now() / 1000 - 30 * 86_400;
    for (const file of [path(name), `${own}/HEAD`, `${own}/index`, `${own}/logs/HEAD`]) utimesSync(file, then, then);
  };
  for (const name of ["done", "other", "work", "late", "new"]) {
    m.git("projects/shop", "worktree", "add", "--quiet", "-b", name, path(name));
    if (name === "work") writeFileSync(join(path(name), "notes"), "mine");
    if (name !== "new") ages(name);
  }

  await install(m, s, "old-worktrees", "machine");
  // The panel has asked before the yes to the part, so the person asks again.
  const box = page.getByRole("region", { name: "devbox" });
  await expect(async () => {
    await box.getByRole("button", { name: "Look again" }).click({ timeout: 1000 });
    await expect(box.getByRole("listitem")).toHaveCount(4, { timeout: 5000 });
  }).toPass();
  const row = (name: string) => box.getByRole("listitem").filter({ hasText: path(name) });
  await expect(row("done")).toContainText("unused for 30 days");
  await expect(row("work")).toContainText("It stays: Files with changes that are not committed: 1.");
  await expect(row("work").getByRole("checkbox")).toBeDisabled();
  await row("done").getByRole("checkbox").check();
  await row("late").getByRole("checkbox").check();
  await screenshot(page, "sample-old-worktrees");

  // Somebody begins to work in one of them meanwhile.
  writeFileSync(join(path("late"), "notes"), "mine");
  ages("late");
  await box.getByRole("button", { name: "Remove 2 worktrees" }).click();
  await expect(box.getByRole("alert")).toHaveText(
    `${path("late")} was not removed. Files with changes that are not committed: 1`,
  );
  await expect(box.getByRole("listitem")).toHaveCount(3);
  expect(readdirSync(join(m.home, "worktrees")).sort()).toEqual(["late", "new", "other", "work"]);
  expect(existsSync(join(path("late"), "notes"))).toBe(true);
});

test("the sample shows whether the plugins can read their secret, and nothing of it", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const key = join(m.home, "identity.pem");
  execFileSync("openssl", ["genpkey", "-algorithm", "RSA", "-out", key], { stdio: "ignore" });
  await s.restartWith("HYPERSPANNER_IDENTITY_KEY_FILE", key);
  const page = await signedIn(m);
  let allowed = true;
  const bao = await fakeService((req, res) => {
    const login = req.url === "/v1/auth/hyperspanner/login";
    res.statusCode = login || allowed ? 200 : 403;
    const secret = { data: { data: { token: "the-secret" } } };
    res.end(JSON.stringify(login ? { auth: { client_token: "the-login" } } : secret));
  });
  const stop = startPluginHost(m, s, { BAO_ADDR: bao.address });
  try {
    await install(m, s, "openbao", "server");
    const again = page.getByRole("button", { name: "Check again" });
    await expect(async () => {
      await again.click();
      await expect(panel(page)).toContainText("The plugins can read secret/data/plugins.", { timeout: 2000 });
    }).toPass();
    expect(await page.content()).not.toMatch(/the-secret|the-login/);
    await screenshot(page, "sample-openbao");
    allowed = false;
    await again.click();
    await expect(panel(page)).toContainText("OpenBao does not give out secret/data/plugins: 403");
  } finally {
    await stop();
    bao.stop();
  }
});
