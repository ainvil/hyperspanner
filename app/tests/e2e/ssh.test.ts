// SSH from the person's computer to a machine: the real ssh, scp and sftp, the app and the server, and the runner's sshd.

import { execFile, execFileSync, spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { expect, type Page } from "@playwright/test";
import { type Machine, signedIn, test } from "./machine.ts";
import { openPanel, screenshot } from "./window.ts";

const OWN = "Host *\n  User root\n  ConnectTimeout 5";

const config = (m: Machine) => join(m.home, ".ssh/config");
const rows = (page: Page) => page.getByRole("list", { name: "Machines", exact: true }).getByRole("listitem");

/** Programs of OpenSSH look for `~/.ssh` without regard to `HOME`, so each gets the test's own file. */
function options(m: Machine) {
  const server = m.server?.address ?? "";
  const env = {
    ...process.env,
    HOME: m.home,
    HYPERSPANNER_SERVER: server,
    SSH_AUTH_SOCK: join(m.home, "agent"), // never the one of whoever runs the tests
  };
  return { args: ["-F", config(m), "-o", "BatchMode=yes"], env };
}

async function run(m: Machine, program: "ssh" | "scp" | "sftp", ...more: string[]): Promise<string> {
  const { args, env } = options(m);
  return (await promisify(execFile)(program, [...args, ...more], { env })).stdout.trim();
}

/** Sets SSH up in the panel, beside settings of the person's own. */
async function setUp(m: Machine, page: Page): Promise<void> {
  mkdirSync(join(m.home, ".ssh"), { recursive: true });
  writeFileSync(config(m), OWN);
  m.answer("Add the line");
  await page.getByRole("button", { name: "Set up SSH…" }).click();
  await expect(
    rows(page)
      .getByText(/^ssh .+\.hyperspanner$/)
      .first(),
  ).toBeVisible();
}

test("each machine has a name for ssh, scp and sftp, until the person undoes it", async ({ machine }) => {
  const m = machine({});
  const page = await m.open();
  await openPanel(page);
  // Without an answer set, the stand-in for the dialog says no.
  await page.getByRole("button", { name: "Set up SSH…" }).click();
  await expect.poll(() => m.questions()).toHaveLength(1);
  expect(existsSync(join(m.home, ".ssh"))).toBe(false);

  await setUp(m, page);
  const line = `Include "${m.home}/app/ssh/config"`;
  expect(m.questions()[1]?.detail).toContain(line);
  expect(readFileSync(config(m), "utf8")).toBe(`${line}\n${OWN}`);
  await screenshot(page, "ssh");

  expect(await run(m, "ssh", "devbox.hyperspanner", 'echo "$HOME"')).toBe(m.home);
  const big = randomBytes(20 << 20);
  writeFileSync(join(m.home, "big"), big);
  await run(m, "scp", join(m.home, "big"), `devbox.hyperspanner:${m.home}/there`);
  await run(m, "scp", `devbox.hyperspanner:${m.home}/there`, join(m.home, "back"));
  for (const name of ["there", "back"]) expect(readFileSync(join(m.home, name)).equals(big)).toBe(true);
  writeFileSync(join(m.home, "batch"), `ls ${m.home}\n`);
  expect(await run(m, "sftp", "-b", join(m.home, "batch"), "devbox.hyperspanner")).toContain(`${m.home}/there`);

  // The person's own keys do not get in the way, and `ssh -A` hands them on. An `sshd` takes six tries at most.
  const agent = spawn("ssh-agent", ["-D", "-a", join(m.home, "agent")], { stdio: "ignore" });
  try {
    await expect.poll(() => existsSync(join(m.home, "agent"))).toBe(true);
    for (let i = 0; i < 7; i++) {
      const key = join(m.home, `key${i}`);
      execFileSync("ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-C", `own-${i}`, "-f", key]);
      execFileSync("ssh-add", ["-q", key], { env: options(m).env });
    }
    const keys = await run(m, "ssh", "-A", "devbox.hyperspanner", "ssh-add -l");
    expect(keys.match(/own-\d/g)).toHaveLength(7);
  } finally {
    agent.kill();
  }

  // The connection ends with its program, and the programs never have the app's token.
  const { args, env } = options(m);
  const open = spawn("ssh", [...args, "-N", "devbox.hyperspanner"], { env, stdio: "ignore" });
  const ssh = `${m.home}/app/ssh`;
  const commands = async () =>
    (await promisify(execFile)("ps", ["-eo", "args"])).stdout.split("\n").filter((text) => text.includes(ssh));
  await expect.poll(commands).not.toEqual([]);
  expect((await commands()).join("\n")).not.toContain(m.token());
  for (const name of readdirSync(ssh, { recursive: true, withFileTypes: true }).filter((it) => it.isFile()))
    expect(readFileSync(join(name.parentPath, name.name), "utf8")).not.toContain(m.token());
  open.kill();
  await expect.poll(commands).toEqual([]);

  m.answer("Remove the line");
  await page.getByRole("button", { name: "Undo the setup of SSH…" }).click();
  await expect(page.getByRole("button", { name: "Set up SSH…" })).toBeVisible();
  expect(readFileSync(config(m), "utf8")).toBe(OWN);
  expect(existsSync(ssh)).toBe(false);
});

test("the names follow the list of machines, and a name starts the app if it does not run", async ({
  machine,
  server,
}) => {
  const m = machine({});
  const s = await server(m);
  const page = await signedIn(m);
  await openPanel(page);
  await setUp(m, page);
  const names = () => readFileSync(join(m.home, "app/ssh/config"), "utf8").match(/^Host .*/gm);
  const other = (await s.ask(m.token(), "POST", "/api/machines", { name: "My laptop" })) as { machine: { id: string } };
  await expect.poll(names).toEqual(["Host devbox.hyperspanner", "Host my-laptop.hyperspanner"]);
  await s.ask(m.token(), "PATCH", `/api/machines/${m.id}`, { name: "Workshop" });
  await s.ask(m.token(), "DELETE", `/api/machines/${other.machine.id}`);
  await expect.poll(names).toEqual(["Host devbox.hyperspanner"]);
  expect(await run(m, "ssh", "devbox.hyperspanner", "echo it works")).toBe("it works");

  // The command says why a machine cannot be reached, without the app's token.
  const fails = async () => {
    const error = await run(m, "ssh", "devbox.hyperspanner", "true").catch((e) => JSON.stringify([e, e.message]));
    expect(error).toMatch(/Hyperspanner: .*not connected/);
    expect(error).not.toContain(m.token());
  };
  m.stopRunner();
  await fails();

  await m.quit();
  expect(existsSync(join(m.home, "app/ssh/socket"))).toBe(false);
  await fails();
  expect(existsSync(join(m.home, "app/ssh/socket"))).toBe(true);
});

test("a program that connects wakes the machine, which stays awake until it ends", async ({ machine, server }) => {
  const m = machine({});
  const s = await server(m, "creates");
  const page = await m.open();
  await m.signIn(page);
  await s.ask(m.token(), "PATCH", "/api/settings", { sleepAfter: 5 });
  await s.ask(m.token(), "POST", "/api/machines", { name: "box", size: { cpus: 2, memoryMiB: 4096, diskGiB: 32 } });
  m.playCreated();
  await openPanel(page);
  await setUp(m, page);
  await expect.poll(() => m.backendState(), { timeout: 30_000 }).toBe("stopped");
  const program = run(m, "ssh", "box.hyperspanner", "sleep 8; echo done");
  await expect.poll(() => m.backendState()).toBe("running");
  await expect(rows(page)).toContainText("SSH (1)");
  expect(await program).toBe("done");
  await expect.poll(() => m.backendState(), { timeout: 30_000 }).toBe("stopped");
});
