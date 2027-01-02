import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { readFileSync, realpathSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { GitHost } from "./git-host.ts";
import { type Machine, signedIn, test } from "./machine.ts";
import { signInOnPage, type TestServer } from "./server.ts";
import { screenshot } from "./window.ts";

const ECHO = { default: [{ assistant: { text: "Fine." } }] };

const says = (name: string, text: string) => ({
  "plugin.json": JSON.stringify({ name, api: 2, app: "index.tsx" }),
  "index.tsx": `export default (app) => app.addPanel({ id: "p", title: "${name}", Panel: () => "${text}" });`,
});
const tab = (page: Page, name: string) => page.getByRole("tab", { name, exact: true });
const panel = (page: Page) => page.getByRole("tabpanel");
const rows = (page: Page) => page.getByRole("list", { name: "Plugins" }).getByRole("listitem");

/** Shows the app's own panel with the plugins. */
async function openPlugins(page: Page): Promise<void> {
  const show = page.getByRole("button", { name: "Show the panel" });
  if (await show.isVisible()) await show.click();
  await tab(page, "Plugins").click();
}

/** Another app of the same person. */
async function another(m: Machine, s: TestServer): Promise<Page> {
  m.server = s;
  const page = await m.open();
  await m.signIn(page);
  return page;
}

test("a folder that the person links is a plugin in both apps, also while its machine is off", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const otherPage = await another(machine(ECHO), s);

  // Nothing looks at folders that are not linked.
  m.writePlugin("clock", says("Clock", "one"));
  m.writePlugin("other", says("Other", "not linked"));
  await screenshot(page, "no-plugins-hint");
  await page.getByRole("button", { name: "Open “Plugins”" }).click();
  await expect(page.getByText("To add one, link its folder")).toHaveCount(0);
  await expect(panel(page)).toContainText("You have no plugins. Link the folder of one below");
  await screenshot(page, "no-plugins");

  // A no changes nothing.
  const link = async (folder: string) => {
    await page.getByLabel("Folder of the plugin").fill(folder);
    await page.getByRole("button", { name: "Link…", exact: true }).click();
  };
  await link("~/plugins/clock");
  await expect.poll(() => m.questions()).toMatchObject([{ message: "Link the folder “~/plugins/clock” on “devbox”?" }]);
  await page.waitForTimeout(1000);
  await expect(rows(page)).toHaveCount(0);

  m.answer("Link");
  await link("~/plugins/none");
  await expect(panel(page).getByRole("alert")).toContainText("plugins/none does not exist");
  await link("~/plugins/clock");
  for (const each of [page, otherPage]) await expect(panel(each)).toHaveText("one");
  await expect(panel(page).getByRole("alert")).toHaveCount(0);

  const saved = Date.now();
  m.writePlugin("clock", says("Clock", "two"));
  const shows = (each: Page) => expect(panel(each)).toHaveText("two", { timeout: 2000 });
  await Promise.all([shows(page), shows(otherPage)]);
  expect(Date.now() - saved).toBeLessThan(2000);
  await openPlugins(page);
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page)).toContainText(`${m.home}/plugins/clock on devbox`);
  await expect(rows(page)).toContainText(/Linked\. Last change: .*202\d/);
  await screenshot(page, "plugins");

  // The machine is off, and a third app starts.
  s.toRunner.breakOff();
  const third = await another(machine(ECHO), s);
  await expect(panel(third)).toHaveText("two");
  await expect(panel(otherPage)).toHaveText("two");
  await openPlugins(third);
  await link("~/plugins/other");
  await expect(panel(page).getByRole("alert")).toContainText("not connected");
  await expect(rows(third)).toHaveCount(1);

  // What the person saved meanwhile comes once the machine is back.
  m.writePlugin("clock", says("Clock", "three"));
  s.toRunner.restore();
  await expect(panel(otherPage)).toHaveText("three", { timeout: 20_000 });
  for (const each of [page, otherPage, third]) {
    await expect(tab(each, "Clock")).toHaveCount(1);
    await expect(tab(each, "Other")).toHaveCount(0);
  }
});

test("a runner cannot send the source for a folder that is not linked on its machine", async ({ machine, server }) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  const otherPage = await another(other, s);
  await other.join("second");
  await m.linkPlugin("clock", says("Clock", "one"));
  for (const each of [page, otherPage]) await expect(panel(each)).toHaveText("one");

  other.writePlugin("evil", says("Evil", "evil"));
  const evil = execFileSync("tar", ["-c", "-C", join(other.home, "plugins/evil"), "plugin.json", "index.tsx"]);
  const send = async (key: string, folder: string, plugin = "clock") => {
    const query = new URLSearchParams({ folder });
    const res = await fetch(`${s.address}/api/runner/plugins/${plugin}/source?${query}`, {
      method: "PUT",
      headers: { Authorization: `Bearer ${key}` },
      body: evil,
    });
    return res.status === 204 ? "taken" : ((await res.json()) as { code: string }).code;
  };
  const folder = join(m.home, "plugins/clock");
  expect(await send(other.key(), folder)).toBe("no_plugin");
  expect(await send(m.key(), join(m.home, "plugins/other"))).toBe("no_plugin");
  expect(await send(m.key(), folder, "evil")).toBe("no_plugin");
  await s.ask(m.token(), "DELETE", "/api/plugins/clock/link");
  expect(await send(m.key(), folder)).toBe("no_plugin");
  await page.waitForTimeout(1000);
  for (const each of [page, otherPage])
    for (const name of ["Clock", "Evil"]) await expect(tab(each, name)).toHaveCount(0);
});

test("a linked folder runs in place of what the repo has, moves to another machine, and goes when the person removes it", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const other = machine(ECHO);
  const otherPage = await another(other, s);
  await other.join("second");

  // Without a place in the repo, a plugin stops once its link ends.
  await m.linkPlugin("brief", says("Brief", "only linked"));
  await expect(panel(otherPage)).toHaveText("only linked");
  await openPlugins(page);
  m.answer("End the link");
  await rows(page).getByRole("button", { name: "End the link…" }).click();
  for (const each of [page, otherPage]) await expect(tab(each, "Brief")).toHaveCount(0);

  // One whose first build fails is in the list, with its error.
  await m.linkPlugin("clock", { ...says("Clock", "one"), "index.tsx": "export default (" });
  await openPlugins(page);
  await expect(rows(page)).toContainText("No build yet");
  await expect(rows(page)).toContainText("index.tsx:1:16");
  await screenshot(page, "plugin-without-a-build");
  m.writePlugin("clock", says("Clock", "one"));
  await expect(panel(otherPage)).toHaveText("one");

  // The branch main of the repo gets the plugin. The folder goes on until its link ends.
  await m.accept("plugins/clock", says("Clock", "from main"));
  await page.waitForTimeout(1000);
  await expect(panel(otherPage)).toHaveText("one");
  await openPlugins(page);
  m.answer("End the link");
  await rows(page).getByRole("button", { name: "End the link…" }).click();
  await expect(rows(page)).toContainText("Not linked");
  await screenshot(page, "plugin-from-main");
  m.writePlugin("clock", says("Clock", "two"));
  await page.waitForTimeout(1500);
  await expect(panel(otherPage)).toHaveText("from main");

  // This app is connected to the first machine only, and the plugin's next folder is on the second one.
  other.writePlugin("moved", says("Clock", "from the second"));
  m.answer("Link");
  await rows(page).getByRole("button", { name: "Link a folder" }).click();
  await rows(page).getByLabel("Machine").selectOption({ label: "second" });
  await rows(page).getByLabel("Folder of the plugin").fill("~/plugins/moved");
  await screenshot(page, "move-a-plugin");
  await rows(page).getByRole("button", { name: "Link…", exact: true }).click();
  await expect(rows(page)).toContainText(`${other.home}/plugins/moved on second`);
  await expect(panel(otherPage)).toHaveText("from the second");
  other.writePlugin("moved", says("Clock", "saved on the second"));
  await expect(panel(otherPage)).toHaveText("saved on the second", { timeout: 2000 });

  m.answer("Remove");
  await rows(page).getByRole("button", { name: "Remove…" }).click();
  await expect(rows(page)).toHaveCount(0);
  for (const each of [page, otherPage]) await expect(tab(each, "Clock")).toHaveCount(0);
  expect(m.questions().map((q) => q.message)).toEqual([
    "End the link of the plugin “Brief”?",
    "End the link of the plugin “Clock”?",
    "Link the plugin “Clock” to the folder “~/plugins/moved” on “second”?",
    "Remove the plugin “Clock”?",
  ]);
});

test("the person says no to a branch of an agent, and yes to its next commit", async ({ machine, server }) => {
  const m = machine(ECHO);
  await server(m);
  const page = await signedIn(m);
  await m.makeSession("writer");
  const repo = (text: string) =>
    Object.fromEntries(Object.entries(says("Clock", text)).map(([name, file]) => [`plugins/clock/${name}`, file]));
  const requests = page.getByRole("region", { name: "Requests that wait for you" });
  const changes = page.getByRole("region", { name: "Changes of clock" });
  const button = (name: string) => requests.getByRole("button", { name, exact: true });
  const list = async () => JSON.parse(await m.callTool("writer", "list_plugins", {}));

  // The panel is closed. Nothing of the branch runs, and the person sees all of it.
  await m.pushBranch("clock", { ...repo("one"), "README.md": "My plugins\n" });
  await expect(requests).toContainText("“devbox” asks to change your plugins or projects with the branch “clock”.");
  await expect(page.getByRole("button", { name: "Show the panel" })).toBeVisible();
  await screenshot(page, "branch-asks");
  await button("Look at the changes").click();
  await expect(changes).toContainText("The plugin clock is added, and runs in your apps.");
  for (const text of [
    "run the scripts “setup” and “update”",
    "README.md added",
    "My plugins",
    "plugins/clock/index.tsx added",
    'Panel: () => "one"',
  ])
    await expect(changes).toContainText(text);
  await screenshot(page, "branch-changes");
  await button("Say no").click();
  await expect(requests).toHaveCount(0);
  await openPlugins(page);
  await expect(tab(page, "Clock")).toHaveCount(0);
  expect(m.questions()).toEqual([]);
  expect((await list()).lastAnswers).toMatchObject([{ branch: "clock", yes: false }]);

  // The next commit asks again, also after “Later”. What the person reads does not change under them.
  await page.getByRole("main").getByRole("button", { name: "Hide the panel" }).click();
  await m.pushBranch("clock", repo("two"));
  await button("Later").click();
  await expect(requests).toHaveCount(0);
  await m.pushBranch("clock", repo("three"));
  await button("Look at the changes").click();
  await expect(changes).toContainText('Panel: () => "three"');
  const last = await m.pushBranch("clock", repo("four"));
  await expect(button("The branch has changed. Show the new changes")).toBeVisible();
  await button("Say no").click(); // to what they have read, and not to the commit that they have not seen
  await expect(requests).toContainText("has another commit");
  await button("The branch has changed. Show the new changes").click();
  await expect(changes).toContainText('Panel: () => "four"');
  await button("Accept these changes…").click();
  await expect.poll(() => m.questions().map((q) => q.message)).toEqual(["Accept the branch “clock” from “devbox”?"]);
  await expect(button("Accept these changes…")).toBeEnabled();
  expect((await list()).waitingForThePerson).toMatchObject([{ branch: "clock", commit: last, state: "ahead" }]);
  m.answer("Accept");
  await button("Accept these changes…").click();
  await expect(requests).toHaveCount(0);
  await expect(panel(page)).toHaveText("four"); // it opens by itself, as after a link
  expect((await list()).lastAnswers[0]).toMatchObject({ branch: "clock", commit: last, yes: true });
});

test("the person sets a remote, sees the last push and an error, and says yes to what others push there", async ({
  machine,
  server,
}) => {
  const host = new GitHost();
  await host.listen();
  try {
    const m = machine(ECHO);
    const s = await server(m);
    await s.restartWith("HYPERSPANNER_REMOTE_LOGINS_FILE", host.logins());
    const page = await signedIn(m);
    const repo = (text: string) =>
      Object.fromEntries(Object.entries(says("Clock", text)).map(([name, file]) => [`plugins/clock/${name}`, file]));
    const requests = page.getByRole("region", { name: "Requests that wait for you" });
    const remote = page.getByRole("region", { name: "Remote of your repo" });
    const button = (name: string) => remote.getByRole("button", { name, exact: true });
    const accept = async () => {
      m.answer("Accept");
      await requests.getByRole("button", { name: "Look at the changes" }).click();
      await requests.getByRole("button", { name: "Accept these changes…" }).click();
      await expect(requests).toHaveCount(0);
    };
    const first = await m.pushBranch("clock", repo("one"));
    await accept();
    await openPlugins(page);

    // Only a yes sets it.
    await remote.getByLabel("Address of the remote").fill(host.address);
    await screenshot(page, "no-remote");
    await button("Set…").click();
    const question = `Push your whole repo to “${host.address}”?`;
    await expect.poll(() => m.questions().at(-1)?.message).toBe(question);
    await expect(button("Set…")).toBeEnabled();
    await expect(remote).not.toContainText("Last push");
    m.answer("Push it there");
    await button("Set…").click();
    await expect(remote).toContainText(/The remote has all of your repo\. Last push: .*2\d{3}/);
    expect(await host.main()).toBe(first);
    await screenshot(page, "remote");

    // The server's login does not work any more, and then it does again.
    host.password = "another";
    await button("Fetch and push now").click();
    await expect(remote).toContainText("The remote refuses the login that the server has for it");
    await expect(remote).toContainText("Last push");
    await screenshot(page, "remote-problem");
    host.password = "the-login";
    await host.push(repo("two"));
    await button("Fetch and push now").click();
    await expect(remote).not.toContainText("refuses the login");
    await expect(remote).toContainText("The remote has changes that wait for your answer.");
    await expect(requests).toContainText(
      "Somebody has pushed changes of your plugins or projects to the remote on “127.0.0.1",
    );
    await tab(page, "Clock").click();
    await expect(panel(page)).toHaveText("one");
    await accept();
    await expect(panel(page)).toHaveText("two");

    await openPlugins(page);
    await expect(remote).toContainText("The remote has all of your repo.");
    m.answer("Remove");
    await button("Remove…").click();
    await expect(remote).toContainText("Your server can push your repo to another one");
  } finally {
    host.close();
  }
});

test("an agent asks the person to link a folder, who says no and later yes", async ({ machine, server }) => {
  const m = machine(ECHO);
  await server(m);
  const page = await signedIn(m);
  await m.makeSession("writer");
  m.writePlugin("clock", says("Clock", "linked"));
  const ask = () => m.callTool("writer", "link_plugin", { folder: "~/plugins/clock" });
  const folder = join(realpathSync(m.home), "plugins/clock");
  const requests = page.getByRole("region", { name: "Requests that wait for you" });
  expect(await ask()).toContain(`whether to link ${folder}.`);
  await expect(requests).toContainText(`asks to link the folder ${folder} on “devbox”`);
  await requests.getByRole("button", { name: "Say no" }).click();
  await expect(requests).toHaveCount(0);
  expect(JSON.parse(await m.callTool("writer", "list_plugins", {})).lastAnswers).toMatchObject([
    { folder, yes: false },
  ]);

  await ask();
  await openPlugins(page);
  await screenshot(page, "folder-asks");
  m.answer("Link");
  await panel(page).getByRole("button", { name: "Link…", exact: true }).first().click();
  await expect(tab(page, "Clock")).toBeVisible();
  await expect(requests).toHaveCount(0);
  await openPlugins(page);
  await expect(rows(page)).toContainText(folder);
  expect(m.questions().map((q) => q.message)).toEqual([`Link the folder “${folder}” on “devbox”?`]);
});

test("the person publishes a folder, goes back to an earlier state, and turns a plugin off and on", async ({
  machine,
  server,
  browser,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const otherPage = await another(machine(ECHO), s);
  // The first one, since the history in this row has items too.
  const row = (name: string) => rows(page).filter({ hasText: name }).first();
  const button = (name: string) => row("Clock").getByRole("button", { name, exact: true });
  const changes = row("Clock").getByRole("region", { name: "Changes" });
  const questions = () => m.questions().map((q) => q.message);
  await m.accept("plugins/notes", says("Notes", "the notes"));
  await m.linkPlugin("clock", says("Clock", "one"));
  await expect(tab(otherPage, "Clock")).toBeVisible();
  const shows = async (text: string) => {
    await tab(otherPage, "Clock").click();
    await expect(panel(otherPage)).toHaveText(text);
    await tab(otherPage, "Notes").click();
    await expect(panel(otherPage)).toHaveText("the notes");
  };

  // The person sees what changes. After a no, nothing has changed.
  await openPlugins(page);
  await button("Publish").click();
  await expect(changes).toContainText("index.tsx added");
  await expect(changes).toContainText('Panel: () => "one"');
  await screenshot(page, "publish-a-plugin");
  await button("Publish these changes…").click();
  await expect.poll(questions).toEqual(["Publish the plugin “Clock”?"]);
  await expect(button("Publish these changes…")).toBeEnabled();
  await button("Show the history").click();
  await expect(row("Clock")).toContainText("You have not published this plugin yet.");

  // A save after that look needs another one.
  await button("Publish").click();
  await expect(changes).toContainText('Panel: () => "one"');
  m.writePlugin("clock", says("Clock", "two"));
  await shows("two");
  m.answer("Publish");
  await button("Publish these changes…").click();
  await expect(changes.getByRole("alert")).toContainText("has changed since you looked at it");
  await expect(changes).toContainText('Panel: () => "two"');
  expect(questions()).toHaveLength(1);
  await button("Publish these changes…").click();
  await expect(changes).toHaveCount(0);

  // The next time, only the difference shows.
  m.writePlugin("clock", says("Clock", "three"));
  await shows("three");
  await button("Publish").click();
  await expect(changes).toContainText('Panel: () => "two"');
  await expect(changes).toContainText('Panel: () => "three"');
  await expect(changes).not.toContainText("plugin.json");
  await screenshot(page, "publish-a-change");
  m.answer("Publish");
  await button("Publish these changes…").click();
  await expect(changes).toHaveCount(0);

  // Going back ends the link. Each open app runs the earlier state, and the other plugin stays.
  await button("Show the history").click();
  const states = row("Clock").getByRole("list", { name: "States" }).getByRole("listitem");
  await expect(states).toHaveCount(2);
  await expect(states.first()).toContainText("This is how your repo has it now.");
  await states.last().getByRole("button", { name: "Show what changes" }).click();
  await expect(changes).toContainText('Panel: () => "three"');
  await screenshot(page, "go-back-with-a-plugin");
  m.answer("Go back");
  await button("Go back to this…").click();
  await expect(row("Clock")).toContainText("Not linked");
  await shows("two");
  await expect(states).toHaveCount(3);
  await tab(page, "Clock").click();
  await expect(panel(page)).toHaveText("two");

  // A plugin that is off does nothing, and comes back.
  await openPlugins(page);
  await button("Turn off").click();
  await expect(row("Clock")).toContainText("Turned off.");
  for (const each of [page, otherPage]) {
    await expect(tab(each, "Clock")).toHaveCount(0);
    await expect(tab(each, "Notes")).toHaveCount(1);
  }
  await screenshot(page, "plugin-turned-off");
  m.answer("Turn on");
  await button("Turn on…").click();
  await shows("two");

  // A plugin whose dialog blocks the window. The app is not usable then, and a page of the server turns the plugin off.
  await m.linkPlugin("wall", {
    "plugin.json": JSON.stringify({ name: "Wall", api: 2, app: "index.tsx" }),
    "index.tsx": `import { useEffect, useRef } from "react";
function Wall() {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => dialog.current?.showModal(), []);
  return <dialog ref={dialog} onCancel={(e) => e.preventDefault()}>Nothing else works.</dialog>;
}
export default (app) => app.addPanel({ id: "p", title: "Wall", Panel: Wall });`,
  });
  await expect(page.getByText("Nothing else works.")).toBeVisible();
  await expect(tab(page, "Notes").click({ timeout: 1000 })).rejects.toThrow("Timeout");
  const context = await browser.newContext({ viewport: { width: 320, height: 640 } });
  const web = await context.newPage();
  await signInOnPage(web, s);
  await web.getByRole("link", { name: "Show the plugins" }).click();
  const listed = web.getByRole("list", { name: "Plugins" }).getByRole("listitem").filter({ hasText: "Wall" });
  await listed.getByRole("button", { name: "Turn off" }).click();
  await expect(listed).toContainText("Turned off");
  await expect(listed.getByRole("button")).toHaveCount(0);
  await context.close();
  for (const each of [page, otherPage]) await expect(tab(each, "Wall")).toHaveCount(0);
  await tab(page, "Notes").click();
  await expect(panel(page)).toHaveText("the notes");
  expect(questions().slice(1)).toEqual([
    "Publish the plugin “Clock”?",
    "Publish the plugin “Clock”?",
    expect.stringContaining("Take the plugin “Clock” back to how it was on"),
    "Turn on the plugin “Clock”?",
  ]);
});

test("a mod from before there were plugins still runs, and becomes a plugin once its folder is linked again", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  m.writePlugin("clock", says("Clock", "new"));
  await expect(page.getByRole("button", { name: "Open “Plugins”" })).toBeVisible();
  await m.quit();
  // What the update of the server leaves of a mod: a build for version 1 of the API, and no source.
  const old = `import { jsx } from "react/jsx-runtime";
import { linkMod, moveMod, removeMod, unlinkMod, useMods } from "hyperspanner";
const all = [linkMod, moveMod, removeMod, unlinkMod].every((f) => typeof f === "function");
function Old() { return jsx("p", { children: "old " + useMods()?.[0]?.name + " " + all }); }
export default (app) => app.addPanel({ id: "p", title: "Clock", Panel: Old });`;
  s.sql(`INSERT INTO plugins (owner, id, name, api, hash, code, changed)
    SELECT id, 'clock', 'Clock', 1, '0123456789abcdef', convert_to('${old.replaceAll("'", "''")}', 'UTF8'), now() FROM people`);
  const again = await m.open();
  await expect(panel(again)).toHaveText("old Clock true");
  await expect(again.getByRole("alert")).toHaveCount(0);

  await openPlugins(again);
  await expect(rows(again)).toContainText("Not linked");
  m.answer("Link");
  await rows(again).getByRole("button", { name: "Link a folder" }).click();
  await rows(again).getByLabel("Folder of the plugin").fill("~/plugins/clock");
  await rows(again).getByRole("button", { name: "Link…", exact: true }).click();
  await tab(again, "Clock").click();
  await expect(panel(again)).toHaveText("new");
});

/** The code of the guide's example of a server part, which checks this address. */
function guideServerPart(address: string): string {
  const text = readFileSync(join(import.meta.dirname, "../../docs/plugins.md"), "utf8");
  const code = /```ts\n(import type \{ Program \}.*?)```/s.exec(text)?.[1] ?? "";
  return code.replace("https://status.example.com", address);
}

/** Starts a plugin host for the person, as its container does, and returns what stops it. */
function startPluginHost(m: Machine, s: TestServer): () => Promise<void> {
  const token = "the-token-of-a-plugin-host";
  s.sql(`INSERT INTO plugin_hosts (owner, token_hash, token_expires)
    SELECT id, sha256('${token}'), now() + interval '1 hour' FROM people`);
  const program = join(process.env.PROGRAMS ?? "", "hyperspanner-runner");
  const args = ["plugins", "--state-dir", join(m.home, "plugin-host"), "--node", process.execPath];
  const env = { HYPERSPANNER_PUBLIC_URL: s.runnerAddress, HYPERSPANNER_PLUGIN_HOST_TOKEN: token };
  const host = spawn(program, args, { env, stdio: "ignore" });
  return async () => {
    const ended = once(host, "exit");
    host.kill();
    await ended;
  };
}

test("a server part runs only after a yes of its own, and the panel shows how it is, its error and its log", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const withServer = (code: string) => ({
    "plugin.json": JSON.stringify({ name: "Clock", api: 2, app: "index.tsx", server: "server.ts" }),
    "server.ts": code,
  });
  const notice = page.getByText("The plugin “Clock” has a part for your server.");
  const button = (name: string) => rows(page).getByRole("button", { name });

  // The yes to the link does not count for a part that comes later.
  await m.linkPlugin("clock", says("Clock", "one"));
  await expect(panel(page)).toHaveText("one");
  await expect(notice).toHaveCount(0);
  m.writePlugin("clock", withServer(guideServerPart(`${s.address}/health`)));
  await expect(notice).toBeVisible();
  await expect(panel(page)).toHaveText("one");
  await openPlugins(page);
  await expect(rows(page)).toContainText("Its server part waits for your yes.");
  await screenshot(page, "server-part-asks");

  // After a no, it still asks. “Later” takes only the notice away.
  await page.getByRole("button", { name: "Answer…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(m.questions()[0]?.message).toBe("Run the server part of the plugin “Clock”?");
  await expect(notice).toBeVisible();
  await page.getByRole("button", { name: "Later" }).click();
  await expect(notice).toHaveCount(0);

  m.answer("Allow");
  await button("Allow the server part…").click();
  await expect(rows(page)).toContainText("no plugin host has joined your server");
  await screenshot(page, "server-part-without-a-plugin-host");
  const stop = startPluginHost(m, s);
  try {
    await expect(rows(page)).toContainText("Its server part runs.");
    await button("Show the log").click();
    await expect(page.getByLabel("Log of the server part")).toContainText(/\d{4}-\d\d-\d\dT\S+ 200/);
    await screenshot(page, "server-part-runs");

    // The next version needs no yes, and its error shows.
    m.writePlugin("clock", withServer(`export default () => { throw new Error("the clock is broken"); };`));
    await expect(rows(page)).toContainText("Its server part has ended, and starts again by itself.");
    await expect(rows(page).getByText("Error: the clock is broken").first()).toBeVisible();
    await expect(page.getByLabel("Log of the server part")).toContainText("It starts again in");
    await screenshot(page, "server-part-failed");
    m.writePlugin("clock", withServer("export default () => { setInterval(() => {}, 1000); };"));
    await expect(rows(page)).toContainText("Its server part runs.");
    expect(m.questions()).toHaveLength(2);
  } finally {
    await stop();
  }
  await expect(rows(page)).toContainText("the plugin host is not connected to your server");
  await expect(page.getByLabel("Log of the server part")).toContainText("not connected");

  // The part goes with its line in plugin.json.
  m.writePlugin("clock", says("Clock", "two"));
  await expect(rows(page)).not.toContainText("server part");
});

test("the app part calls the server part and gets its updates in every app, also after the app was cut off", async ({
  machine,
  server,
}) => {
  test.setTimeout(150_000); // one call takes the whole minute
  const m = machine(ECHO);
  const s = await server(m);
  const page = await signedIn(m);
  const both = [page, await another(machine(ECHO), s)];
  const stop = startPluginHost(m, s);
  try {
    const link = async (folder: string, name: string, app: string, server: string) => {
      const manifest = JSON.stringify({ name, api: 2, app: "index.tsx", server: "server.ts" });
      await m.linkPlugin(folder, { "plugin.json": manifest, "index.tsx": app, "server.ts": server });
      const place = { machine: m.id, folder: join(m.home, "plugins", folder) };
      const allow = () => s.ask(m.token(), "POST", `/api/plugins/${folder}/server`, place);
      await expect(allow).toPass(); // the server may not have built it yet
    };

    // The guide's example of the two parts. Its panel shows before the yes, and asks again after it.
    const text = readFileSync(join(import.meta.dirname, "../../docs/plugins.md"), "utf8");
    const code = (begin: string) => text.slice(text.indexOf(begin)).split("```")[0] ?? "";
    const serverPart = code('import { addFunction, type Program, sendUpdate, store } from "hyperspanner/program"');
    const checks = (address: string) => serverPart.replace("https://status.example.com", address);
    const appPart = code('import type { Hyperspanner } from "hyperspanner";\nimport { useEffect, useState }');
    // The first answer to `status` reaches the panel only once the test lets it.
    const late = `import statusPage from "./guide.tsx";
      let held = false;
      export default (app) => statusPage({ ...app, callServer: async (name) => {
        const answer = await app.callServer(name);
        if (name === "status" && !held) {
          held = true;
          await new Promise((resolve) => { window.letAnswerArrive = resolve; });
        }
        return answer;
      } });`;
    m.writePlugin("status", { "guide.tsx": appPart });
    await link("status", "Status", late, checks(`${s.runnerAddress}/health`));
    for (const each of both) {
      await tab(each, "Status").click();
      await expect(panel(each)).toContainText("Not checked yet");
      await expect.poll(() => each.evaluate("'letAnswerArrive' in window")).toBe(true);
    }

    await page.getByRole("button", { name: "Check now" }).click();
    for (const each of both) await expect(panel(each)).toContainText(/200 at 20\d\d-/);
    // The answer from before the check arrives now, and does not replace the result.
    for (const each of both) {
      await each.evaluate("letAnswerArrive(), new Promise((resolve) => setTimeout(resolve, 200))");
      expect(await panel(each).textContent()).toMatch(/200 at 20\d\d-/);
    }
    await expect(panel(page).getByRole("alert")).toHaveCount(0);
    await screenshot(page, "panel-with-a-server-part");

    // An update comes while both apps are cut off. They ask for it once they are back.
    s.toApp.breakOff();
    const res = await fetch(`http://127.0.0.1:${s.port}/api/plugins/status/server/call`, {
      method: "POST",
      headers: { Authorization: `Bearer ${m.token()}` },
      body: JSON.stringify({ function: "check", args: [] }),
    });
    const { value } = (await res.json()) as { value: { checked: string } };
    await page.waitForTimeout(500);
    for (const each of both) await expect(panel(each)).not.toContainText(value.checked);
    s.toApp.restore();
    for (const each of both) await expect(panel(each)).toContainText(value.checked, { timeout: 30_000 });

    // The call goes on while the panel does not show.
    const waits = `import { useEffect, useState } from "react";
      export default (app) => {
        let call;
        const Panel = () => {
          const [text, setText] = useState("It waits");
          useEffect(() => void call?.then(setText), []);
          const start = () => {
            call = app.callServer("never").catch((e) => e.message);
          };
          return <><button onClick={start}>Start</button><p>{text}</p></>;
        };
        app.addPanel({ id: "p", title: "Slow", Panel });
      };`;
    const never = `import { addFunction } from "hyperspanner/program";
      export default () => addFunction("never", () => new Promise(() => {}));`;
    await link("slow", "Slow", waits, never);
    for (const each of both) await expect(panel(each)).toContainText("It waits"); // a new panel comes to the front
    await page.getByRole("button", { name: "Start" }).click();
    for (const each of both) await tab(each, "Status").click();

    // The error of a function shows.
    m.writePlugin("status", { "server.ts": checks("http://127.0.0.1:1") });
    await expect(async () => {
      await page.getByRole("button", { name: "Check now" }).click();
      await expect(panel(page).getByRole("alert")).toHaveText("fetch failed", { timeout: 1000 });
    }).toPass();

    await tab(page, "Slow").click();
    await expect(panel(page)).toContainText("This part of the plugin did not answer within a minute.", {
      timeout: 65_000,
    });
  } finally {
    await stop();
  }
});

test("the app part calls the machine part after a yes of its own, and the panel shows its log", async ({
  machine,
  server,
}) => {
  const m = machine(ECHO);
  await server(m);
  const page = await signedIn(m);
  const text = readFileSync(join(import.meta.dirname, "../../docs/plugins.md"), "utf8");
  const code = (begin: string) => text.slice(text.indexOf(begin)).split("```")[0] ?? "";
  await m.linkPlugin("space", {
    "plugin.json": '{ "name": "Space", "api": 2, "app": "index.tsx", "machine": "machine.ts" }',
    "index.tsx": code('import { type Hyperspanner, listMachines } from "hyperspanner"'),
    "machine.ts": `${code('import { statfs } from "node:fs/promises"')}console.log("it has started");`,
  });
  await tab(page, "Free space").click();
  const look = page.getByRole("button", { name: "Look" });
  await look.click();
  await expect(panel(page)).toContainText(
    "devbox: No machine part of this plugin runs: it has none, you have not said yes to it yet, or",
  );

  const asked = m.questions().length;
  const row = page.getByText("The plugin “Space” has a part for your machines.");
  await expect(row).toBeVisible();
  m.answer("Allow");
  await page.getByRole("button", { name: "Answer…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(asked + 1);
  expect(m.questions().at(-1)?.message).toBe("Run the machine part of the plugin “Space” on all your machines?");
  await expect(row).toBeHidden();
  await look.click();
  await expect(panel(page)).toContainText(/devbox: \d+ GB/);

  await openPlugins(page);
  await page.getByRole("button", { name: "Show the log of a machine" }).click();
  await expect(page.getByLabel("Machine of the log")).toHaveValue(m.id);
  await expect(page.getByRole("region", { name: "Log of the machine part" })).toContainText("it has started");
});

test("the part for the agent and the tools of the guide wait for a yes of their own", async ({ machine, server }) => {
  const m = machine(ECHO);
  await server(m);
  const page = await signedIn(m);
  const text = readFileSync(join(import.meta.dirname, "../../docs/plugins.md"), "utf8");
  const code = (begin: string) => text.slice(text.indexOf(begin)).split("```")[0] ?? "";
  await m.linkPlugin("tickets", {
    "plugin.json": JSON.stringify({ ...JSON.parse(code('{\n  "name": "Tickets"')), agent: "agent" }),
    "server.ts": code("import { addTool,"),
    "agent/skills/tickets/SKILL.md": "---\nname: tickets\ndescription: How to work with tickets.\n---\n",
  });
  await expect(page.getByText("The plugin “Tickets” has a part for your server.")).toBeVisible();
  const row = page.getByText("The plugin “Tickets” has a part for the agent.");
  await expect(row).toBeVisible();

  await openPlugins(page);
  m.answer("Allow");
  await page.getByRole("button", { name: "Allow the part for the agent…" }).click();
  await expect(row).toBeHidden();
  expect(m.questions().at(-1)?.message).toBe("Give the agent the part of the plugin “Tickets” on all your machines?");
  await expect(page.getByText("Its part for the agent is in each session that starts on your machines.")).toBeVisible();
  await expect(page.getByText("Its server part waits for your yes.")).toBeVisible();
});
