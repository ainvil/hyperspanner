import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, test } from "./machine.ts";
import { screenshot, sessions, startSession, status } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

const dialog = (page: Page) => page.getByRole("dialog");
const field = (page: Page, name: string) => dialog(page).getByLabel(name, { exact: true });
const startButton = (page: Page) => dialog(page).getByRole("button", { name: "Start", exact: true });
const folderOnScreen = (page: Page) => page.locator(".chat-folder");

/** Each group in the list: its title, and the folder of each of its sessions. */
const groups = (page: Page) =>
  page
    .getByRole("navigation")
    .locator("section")
    .evaluateAll((all) =>
      all.map((group) => [
        group.querySelector("h2")?.textContent,
        ...[...group.querySelectorAll(".session-folder")].map((folder) => folder.textContent),
      ]),
    );

/** Makes the folders that the setup of the two projects with a machine makes. */
function makeFolders(m: Machine): void {
  for (const repo of ["shop/web", "shop/shop-api", "blog/site"])
    mkdirSync(join(m.home, "projects", repo), { recursive: true });
}

async function startInProject(page: Page, project: string, repo?: string): Promise<void> {
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await field(page, "Project").selectOption(project);
  await expect(field(page, "Machine")).toHaveCount(0);
  await expect(field(page, "Folder on the machine")).toHaveCount(0);
  if (repo) await field(page, "Repo").selectOption({ label: repo });
  else await expect(field(page, "Repo")).toHaveCount(0);
  await startButton(page).click();
  await expect(dialog(page)).toHaveCount(0);
  await expect(status(page)).toHaveText("Ready");
}

test("the sessions are grouped by project, also after it has moved, and one starts in a project", async ({
  machine,
}) => {
  test.setTimeout(180_000);
  const [first, second] = [machine(ECHO), machine(ECHO)];
  for (const m of [first, second]) makeFolders(m);
  const page = await first.open();
  await second.joinBeside(first, "workshop");
  await startSession(page, "~/project", "devbox");
  await expect.poll(() => groups(page)).toEqual([["On devbox", "project"]]);

  await first.accept("projects", {
    "blog/project.json": '{ "repos": ["https://example.com/site.git"] }',
    "idea/project.json": '{ "repos": ["https://127.0.0.1:1/idea.git"] }',
    "shop/project.json": '{ "repos": ["https://example.com/web", "git@example.com:ada/shop-api.git"] }',
  });
  const ask = (method: string, project: string, machine?: Machine) =>
    first.server?.ask(first.token(), method, `/api/projects/${project}/machine`, machine && { machine: machine.id });
  await ask("PUT", "blog", first);
  await ask("PUT", "shop", first);

  await startInProject(page, "blog");
  await expect(folderOnScreen(page)).toHaveText(`${first.home}/projects/blog/site on devbox`);
  await startInProject(page, "shop", "web");
  await expect(folderOnScreen(page)).toHaveText(`${first.home}/projects/shop/web on devbox`);
  await startInProject(page, "shop", "shop-api");
  await startInProject(page, "shop", "All of them, in the project’s folder");
  await expect(folderOnScreen(page)).toHaveText(`${first.home}/projects/shop on devbox`);
  await startSession(page, "~/project", "workshop", "No project");
  await startSession(page, "~/projects/shop/web", "workshop", "No project"); // where the project has never been
  const others = [
    ["On devbox", "project"],
    ["On workshop", "web", "project"],
  ];
  const blog = ["blog", "site on devbox"];
  const shop = ["shop on devbox", "shop-api on devbox", "web on devbox"];
  await expect.poll(() => groups(page)).toEqual([blog, ["shop", ...shop], ...others]);

  // The dialog begins with the project of the session on screen, and says why none can start in a project without a machine.
  await sessions(page).filter({ hasText: "shop-api" }).click();
  await page.getByRole("button", { name: "New session", exact: true }).click();
  await expect(field(page, "Project")).toHaveValue("shop");
  await screenshot(page, "session-in-project");
  await field(page, "Project").selectOption("idea");
  await expect(dialog(page)).toContainText("“idea” is on no machine");
  await expect(startButton(page)).toBeDisabled();
  await ask("PUT", "idea", first); // where nobody can clone its repo
  await expect(dialog(page)).toContainText("The setup of “idea” has failed");
  await field(page, "Repo").selectOption("idea");
  await startButton(page).click();
  await expect(dialog(page).getByRole("alert")).toContainText("does not exist");
  await page.keyboard.press("Escape");

  await first.server?.ask(first.token(), "POST", "/api/projects/shop/leaving", {});
  await expect(async () => ask("PUT", "shop", second)).toPass(); // once it is off the first one
  await startInProject(page, "shop", "web");
  await expect(folderOnScreen(page)).toHaveText(`${second.home}/projects/shop/web on workshop`);
  // The one that began there without the project belongs to it now too.
  const moved = ["shop", "web on workshop", "web on workshop", ...shop];
  const expected = [blog, moved, ["On devbox", "project"], ["On workshop", "project"]];
  await expect.poll(() => groups(page)).toEqual(expected);
  await screenshot(page, "sessions-by-project");

  await first.quit();
  const again = await first.open();
  await expect.poll(() => groups(again)).toEqual(expected);
});
