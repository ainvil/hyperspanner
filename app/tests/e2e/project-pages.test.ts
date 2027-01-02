// The panel with the person's projects: how they add one, see its scripts run or fail, update it, and take it off its machine.

import { existsSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { type Machine, test } from "./machine.ts";
import { openPanel, screenshot, startSession, status } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

const panel = (page: Page) => page.getByRole("complementary", { name: "Panel" });
const button = (page: Page, name: string) => panel(page).getByRole("button", { name, exact: true });
/** The field whose label begins with this. The text of a label also has the options or the script of the field in it. */
const field = (page: Page, name: string) =>
  panel(page)
    .locator("label")
    .filter({ hasText: new RegExp(`^${name}`) })
    .locator("input, select, textarea");
const note = (page: Page) => page.locator(".session-note");

/** Serves a repo with one commit, from which each address that ends in `.git` can be cloned. */
async function repos(m: Machine): Promise<string> {
  m.makeRepo();
  m.git("remote.git", "update-server-info");
  const host = createServer((req, res) => {
    const file = join(m.home, "remote.git", new URL(req.url ?? "", "http://host").pathname.replace(/^.*?\.git\//, ""));
    if (!file.startsWith(join(m.home, "remote.git")) || !existsSync(file)) res.writeHead(404).end();
    else res.end(readFileSync(file));
  });
  await new Promise<void>((done) => host.listen(0, "127.0.0.1", done));
  host.unref();
  return `http://127.0.0.1:${(host.address() as AddressInfo).port}`;
}

async function openProjects(page: Page): Promise<void> {
  await openPanel(page);
  await page.getByRole("tab", { name: "Projects" }).click();
}

const startInProject = async (page: Page, repo?: string) => {
  await page.getByRole("button", { name: "New session", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Project", { exact: true }).selectOption("shop");
  if (repo) await dialog.getByLabel("Repo", { exact: true }).selectOption(repo);
  await dialog.getByRole("button", { name: "Start", exact: true }).click();
  await expect(status(page)).toHaveText("Ready");
};

/** A script that waits until the test makes this file in the home folder. */
const waitFor = (file: string) => `while [ ! -e ~/${file} ]; do sleep 0.1; done`;
const make = (m: Machine, file: string) => writeFileSync(join(m.home, file), "");

test("the person adds a project on a new machine, sees its script run, and starts a session in it", async ({
  machine,
  server,
}) => {
  test.setTimeout(120_000);
  const m = machine(ECHO);
  await server(m, "creates");
  const page = await m.open();
  await m.signIn(page);
  const host = await repos(m);
  await openProjects(page);
  await button(page, "New project").click();
  await field(page, "Name").fill("shop");
  await field(page, "Addresses of its repos").fill(`${host}/web.git\n${host}/api.git`);
  await field(page, "Script “setup”").fill(
    `#!/bin/bash\nset -eu\necho "begun for $HYPERSPANNER_PROJECT"\n${waitFor("go")}\ntouch ~/projects/shop/web/made\n`,
  );
  await expect(field(page, "Machine")).toHaveValue("new");
  await field(page, "Processors").fill("2");
  await screenshot(page, "project-new");

  // Without an answer set, the stand-in for the dialog says no.
  await button(page, "Add…").click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  const { message, detail } = m.questions()[0] ?? { message: "", detail: "" };
  expect(message).toBe("Add the project “shop” on a new machine?");
  for (const text of [`${host}/api.git`, "touch ~/projects/shop/web/made", "2 processors, 8192 MiB", "the secrets"])
    expect(detail).toContain(text);

  // What the person has typed stays while another panel shows.
  await page.getByRole("tab", { name: "Plugins" }).click();
  await page.getByRole("tab", { name: "Projects" }).click();
  await expect(field(page, "Name")).toHaveValue("shop");
  m.answer("Add");
  await button(page, "Add…").click();
  await expect(panel(page)).toContainText("On shop (Step 2 of 2");
  m.playCreated();
  await expect(panel(page)).toContainText("The script “setup” runs");
  await expect(panel(page).getByLabel("Output of setup")).toContainText("begun for shop");
  await screenshot(page, "project-runs");
  await startInProject(page, "api");
  await expect(note(page)).toContainText("“shop” is not set up yet");

  make(m, "go");
  await expect(panel(page)).toContainText("Up to date, since");
  await expect(note(page)).toHaveCount(0);
  await startInProject(page, "web");
  await expect(page.locator(".chat-folder")).toHaveText(`${m.home}/projects/shop/web`);
  expect(existsSync(join(m.home, "projects/shop/web/made"))).toBe(true);
  await button(page, "Show the output").click();
  await expect(panel(page).getByLabel("Output of setup")).toContainText("begun for shop");
});

test("a project whose machine cannot be made is in the repo, and goes on another machine", async ({ machine }) => {
  const m = machine(ECHO); // its server has no backend
  const page = await m.open();
  const host = await repos(m);
  await openProjects(page);
  await button(page, "New project").click();
  await field(page, "Name").fill("shop");
  await field(page, "Addresses of its repos").fill(`${host}/web.git`);
  await field(page, "Machine").selectOption("new");
  m.answer("Add");
  await button(page, "Add…").click();
  await expect(panel(page)).toContainText("It is on no machine.");
  await expect(panel(page).getByRole("alert")).toContainText("Your repo has the project “shop” now");
  m.answer("Put it there");
  await button(page, "Put it there…").click();
  await expect(panel(page)).toContainText("Up to date, since");
});

test("the app shows why a script has failed, also in the session, and runs it again", async ({ machine }) => {
  test.setTimeout(120_000);
  const m = machine(ECHO);
  const page = await m.open();
  const host = await repos(m);
  await openProjects(page);
  await button(page, "New project").click();
  await field(page, "Name").fill("shop");
  await field(page, "Addresses of its repos").fill(`${host}/web.git`);
  await field(page, "Script “setup”").fill('#!/bin/sh\nset -e\necho "no compiler"\ntest -e ~/compiler\necho "built"\n');
  await expect(field(page, "Machine")).toHaveValue(m.id);
  await expect(field(page, "Processors")).toHaveCount(0);
  m.answer("Add");
  await button(page, "Add…").click();
  await expect(panel(page)).toContainText("The script “setup” has failed");
  await expect(panel(page).locator(".code")).toContainText("no compiler");

  await startInProject(page);
  await expect(page.locator(".chat-folder")).toHaveText(`${m.home}/projects/shop/web`);
  await expect(note(page)).toContainText("The setup of “shop” has failed, so something can be missing there.");
  await screenshot(page, "project-failed");
  await startSession(page, "~/project", undefined, "No project");
  await expect(note(page)).toContainText("The setup of “shop” has failed");

  make(m, "compiler");
  await button(page, "Run it again").click();
  await expect(panel(page)).toContainText("Up to date, since");
  await expect(note(page)).toHaveCount(0);
  await button(page, "Show the output").click();
  await expect(panel(page).getByLabel("Output of setup")).toContainText("built");
});

test("a session starts in a project also if what comes before its repos has failed", async ({ machine }) => {
  test.setTimeout(120_000);
  const m = machine(ECHO);
  const page = await m.open();
  const host = await repos(m);
  await m.accept("", {
    "personal/setup": '#!/bin/sh\necho "no login"\ntest -e ~/login\n',
    "projects/shop/project.json": `{ "repos": ["${host}/web.git"] }`,
  });
  await openProjects(page);
  await button(page, "shop").click();
  await expect(panel(page)).toContainText("It is on no machine.");
  await button(page, "Put it there…").click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(m.questions()[0]?.message).toBe("Put the project “shop” on “devbox”?");
  await expect(panel(page)).toContainText("It is on no machine.");
  m.answer("Put it there");
  await button(page, "Put it there…").click();
  await expect(panel(page)).toContainText("Waits for its setup");
  await expect(panel(page)).toContainText("The project waits until this has worked.");
  await expect(panel(page).locator(".code")).toContainText("no login");
  await screenshot(page, "project-waits");
  await startInProject(page);
  await expect(page.locator(".chat-folder")).toHaveText(`${m.home}/projects/shop`);
  await expect(note(page)).toContainText("The setup of “devbox” has failed");

  // Then the repo is not there.
  writeFileSync(join(m.home, ".gitconfig"), `[url "http://127.0.0.1:1/"]\n\tinsteadOf = ${host}/\n`);
  make(m, "login");
  await button(page, "Run it again").click();
  await expect(panel(page)).toContainText("The machine could not clone the repos");
  await expect(note(page)).toContainText("The setup of “shop” has failed");
  await startInProject(page);
  writeFileSync(join(m.home, ".gitconfig"), "");
  await button(page, "Run it again").click();
  await expect(panel(page)).toContainText("Up to date, since");
  await expect(note(page)).toHaveCount(0);
});

test("the person changes when projects update themselves, and updates one now", async ({ machine }) => {
  test.setTimeout(120_000);
  const m = machine(ECHO);
  const page = await m.open();
  const host = await repos(m);
  await m.accept("", {
    "personal/update": "#!/bin/sh\necho 'personal is new'\n",
    "projects/shop/project.json": `{ "repos": ["${host}/web.git"] }`,
    "projects/shop/update": `#!/bin/sh\necho 'fetching'\n${waitFor("go")}\n`,
  });
  make(m, "go"); // the first run is not what the test is about
  await m.server?.ask(m.token(), "PUT", "/api/projects/shop/machine", { machine: m.id });
  await openProjects(page);
  await expect(panel(page)).toContainText("On devbox. ");
  await field(page, "Projects update themselves").selectOption("every day");
  await expect(field(page, "Projects update themselves")).toHaveValue("1");
  await expect(field(page, "The folder “personal” updates itself")).toContainText("as all projects: every day");
  await field(page, "The folder “personal” updates itself").selectOption("never");
  await expect(field(page, "The folder “personal” updates itself")).toHaveValue("never");
  await screenshot(page, "projects");

  // The folder personal/ on this machine.
  await expect(panel(page)).toContainText("Up to date, since");
  await button(page, "Update").click();
  await button(page, "Show the output").click();
  await expect(panel(page).getByLabel("Output of update")).toContainText("personal is new");

  await button(page, "shop").click();
  await field(page, "Updates itself").selectOption("never");
  await expect(field(page, "Updates itself")).toHaveValue("never");
  const settings = (await m.server?.ask(m.token(), "GET", "/api/settings")) as object;
  expect(settings).toMatchObject({ updateEvery: 1, personalUpdateEvery: "never" });
  await expect(panel(page)).toContainText("Up to date, since");
  rmSync(join(m.home, "go"));
  await button(page, "Update").click();
  await expect(panel(page)).toContainText("The script “update” runs");
  await expect(panel(page).getByLabel("Output of update")).toContainText("fetching");
  make(m, "go");
  await expect(panel(page)).toContainText("Up to date, since");
  expect(m.questions()).toEqual([]);
});

test("before a project leaves its machine, a dialog of the system names what would be lost", async ({ machine }) => {
  test.setTimeout(180_000);
  const m = machine(ECHO);
  const second = machine(ECHO);
  const page = await m.open();
  await second.joinBeside(m, "workshop");
  const host = await repos(m);
  await m.accept("projects/shop", {
    "project.json": `{ "repos": ["${host}/web.git"] }`,
    teardown: "#!/bin/sh\necho 'the bucket is not empty'\nexit 1\n",
    setup: "#!/bin/sh\ntrue\n",
  });
  await m.server?.ask(m.token(), "PUT", "/api/projects/shop/machine", { machine: m.id });
  await openProjects(page);
  await button(page, "shop").click();
  await expect(panel(page)).toContainText("Up to date, since");
  const work = join(m.home, "projects/shop/web/idea.txt");
  writeFileSync(work, "an idea");

  await button(page, "Take it off the machine…").click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(m.questions()[0]?.message).toBe("Take the project “shop” off “devbox”?");
  m.answer("Take it off");
  await button(page, "Take it off the machine…").click();
  await expect(panel(page)).toContainText("since something would be lost");
  await screenshot(page, "project-leaves");
  await button(page, "Show what, and take it off…").click(); // the answer is not a button of this question, so it is a no
  await expect.poll(() => m.questions()).toHaveLength(3);
  expect(m.questions()[2]?.message).toBe("Take “shop” off “devbox” and lose this?");
  expect(m.questions()[2]?.detail).toContain("idea.txt");
  await button(page, "Keep it there").click();
  await expect(button(page, "Take it off the machine…")).toBeVisible();

  // The script teardown fails, so the project stays until the person takes it off without that.
  await button(page, "Take it off the machine…").click();
  await expect(panel(page)).toContainText("since something would be lost"); // so the app has asked already
  m.answer("Take it off and lose it");
  await button(page, "Show what, and take it off…").click();
  await expect(panel(page)).toContainText("It could not leave the machine");
  await expect(panel(page).locator(".code")).toContainText("the bucket is not empty");
  await screenshot(page, "project-teardown-failed");
  expect(existsSync(work)).toBe(true);
  m.answer("Take it off");
  await button(page, "Take it off without “teardown”…").click();
  await expect(button(page, "Show what, and take it off…")).toBeVisible();
  m.answer("Take it off and lose it");
  await button(page, "Show what, and take it off…").click();
  await expect(panel(page)).toContainText("It is on no machine.");
  expect(existsSync(work)).toBe(false);

  await field(page, "Machine").selectOption("workshop");
  m.answer("Put it there");
  await button(page, "Put it there…").click();
  await expect(panel(page)).toContainText("On workshop (Connected)");
  await expect(panel(page)).toContainText("Up to date, since");
  expect(existsSync(join(second.home, "projects/shop/web"))).toBe(true);
});

test("an agent asks the person to put a project on a machine, who says no and later yes", async ({ machine }) => {
  const m = machine(ECHO);
  const address = await repos(m);
  const page = await m.open();
  await m.makeSession("writer");
  const script = { "project.json": `{"repos": ["${address}/shop.git"]}`, setup: "#!/bin/sh\n" };
  const files = Object.entries(script).map(([name, text]) => [`projects/shop/${name}`, text]);
  await m.pushBranch("shop", Object.fromEntries(files));
  const requests = page.getByRole("region", { name: "Requests that wait for you" });
  await requests.getByRole("button", { name: "Look at the changes" }).click();
  await expect(requests).toContainText("The project shop is added");
  await expect(requests).toContainText("Scripts: setup (added).");
  m.answer("Accept");
  await requests.getByRole("button", { name: "Accept these changes…" }).click();
  await expect(requests).toHaveCount(0);

  const ask = () => m.callTool("writer", "place_project", { project: "shop" });
  expect(await ask()).toContain("on the machine “devbox”");
  await expect(requests).toContainText("asks to put the project shop on “devbox”");
  await requests.getByRole("button", { name: "Say no" }).click();
  await expect(requests).toHaveCount(0);
  const { projects, lastAnswers } = JSON.parse(await m.callTool("writer", "list_projects", {}));
  expect(projects).toMatchObject([{ name: "shop", machine: null }]);
  expect(lastAnswers[0]).toMatchObject({ project: "shop", yes: false });

  await ask();
  await openProjects(page);
  await screenshot(page, "project-asks");
  m.answer("Put it there");
  await panel(page).getByRole("button", { name: "Put it there…" }).click();
  await expect(requests).toHaveCount(0);
  await expect(panel(page)).toContainText("On devbox");
  expect(m.questions().at(-1)?.message).toBe("Put the project “shop” on “devbox”?");
});
