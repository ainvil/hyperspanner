// Lets the agent go on in the worktrees that the tool create_worktree makes for its session, and guards the main checkouts.
// The section "Worktrees" in host/docs/protocol.md says what it does.
// The host loads this extension if it knows the runner's program (src/providers/pi/adapter.ts).
import { execFile } from "node:child_process";
import { existsSync, lstatSync, readFileSync, realpathSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { createBashToolDefinition, getAgentDir, SettingsManager } from "@earendil-works/pi-coding-agent";
import { agentPath } from "../src/workdir.ts";

/** What this extension reads of the runner's file about the session (runner/docs/protocol.md, "Files in the state folder"). */
type Session = {
  dir?: string;
  worktrees?: { checkout: string; path: string; made: boolean }[]; // oldest first
  variables?: Record<string, string>;
  guardOff?: boolean;
};

/** The output of git, or null if it answers with an error, such as outside a repo. It throws if git gives no answer, such as after the timeout. */
function git(folder: string, ...args: string[]): Promise<string | null> {
  const opts = { timeout: 10_000, maxBuffer: 64 * 1024 * 1024 };
  return new Promise((done, fail) => {
    // Without the option, `git status` takes the lock of the index, and another git at the same time fails.
    execFile("git", ["--no-optional-locks", "-C", folder, ...args], opts, (err, stdout) => {
      if (!err) done(stdout);
      // A number is git's exit code. Without git, there are no checkouts.
      else if (typeof err.code === "number" || err.code === "ENOENT") done(null);
      else fail(err);
    });
  });
}

/** The nearest folder at or above this path that exists. */
function existingFolder(path: string): string {
  while (!existsSync(path)) path = dirname(path);
  return path;
}

/** The path without symlinks, also for a file that does not exist yet. */
function realPath(path: string): string {
  const exists = existingFolder(path);
  return join(realpathSync(exists), relative(exists, path));
}

/** The top of the repo that the folder is in, if that is a main checkout, and not a worktree. */
async function mainCheckout(folder: string): Promise<string | null> {
  const show = ["--show-toplevel", "--git-dir", "--git-common-dir", "--show-superproject-working-tree"];
  const out = await git(folder, "rev-parse", "--path-format=absolute", ...show);
  if (out === null) return null; // not in a repo
  const [top, gitDir, commonDir, superproject] = out.split("\n");
  // A submodule's own folders do not say whether it is in a worktree.
  if (superproject) return (await mainCheckout(superproject)) && top!;
  return gitDir === commonDir ? top! : null;
}

/** Whether the nearest `.hyperspanner/settings.json` turns the worktrees off. It is looked up as the scripts are (runner/internal/runner/script.go). */
function turnedOff(checkout: string): boolean {
  for (let folder = checkout; ; folder = dirname(folder)) {
    const path = join(folder, ".hyperspanner", "settings.json");
    const owner = statSync(path, { throwIfNoEntry: false })?.uid;
    // Anybody can write in a folder such as /tmp, which can be above a repo.
    if (owner === 0 || owner === process.getuid!()) {
      try {
        return JSON.parse(readFileSync(path, "utf8"))?.worktrees === false;
      } catch (e) {
        throw new Error(`Could not read ${path}: ${e instanceof Error ? e.message : e}`);
      }
    }
    if (folder === dirname(folder)) return false;
  }
}

/** What a checkout has: its commit, and a text for each file that differs from it, which changes with the file. */
type Snapshot = { commit: string; files: Map<string, string> };

/** The snapshot leaves out the files in the folder `except`. Without a commit, there is none. If it fails, it is the error. */
async function snapshot(checkout: string, except?: string): Promise<Snapshot | Error | null> {
  try {
    return await readCheckout(checkout, except);
  } catch (e) {
    return e as Error;
  }
}

async function readCheckout(checkout: string, except?: string): Promise<Snapshot | null> {
  const [commit, status] = await Promise.all([
    git(checkout, "rev-parse", "--verify", "HEAD"),
    git(checkout, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all"),
  ]);
  if (commit === null) return null;
  if (status === null) throw new Error("git status failed");
  const files = new Map<string, string>();
  for (const entry of status.split("\0").filter(Boolean)) {
    const path = entry.slice(3);
    if (except && join(checkout, path).startsWith(`${except}/`)) continue;
    const file = lstatSync(join(checkout, path), { throwIfNoEntry: false });
    files.set(path, `${entry.slice(0, 2)} ${file?.mtimeMs} ${file?.size}`);
  }
  return { commit: commit.trim(), files };
}

/** The files that changed between two snapshots. */
async function changedFiles(checkout: string, a: Snapshot, b: Snapshot): Promise<string[]> {
  const changed = new Set<string>();
  for (const path of [...a.files.keys(), ...b.files.keys()])
    if (a.files.get(path) !== b.files.get(path)) changed.add(path);
  if (a.commit !== b.commit) {
    const diff = await git(checkout, "diff", "--name-only", "-z", "--no-renames", a.commit, b.commit);
    if (diff === null) throw new Error("git diff failed");
    for (const path of diff.split("\0").filter(Boolean)) changed.add(path);
  }
  return [...changed].sort();
}

export default function hyperspannerWorktrees(pi: ExtensionAPI) {
  const { HYPERSPANNER_RUNNER, HYPERSPANNER_START_VARIABLES, PI_CHAT_ID, PI_CHAT_STATE_DIR } = process.env;
  // Without the tool create_worktree, an agent could not do what the guard asks for (hyperspanner-mcp.ts).
  if (!HYPERSPANNER_RUNNER || !PI_CHAT_ID || !PI_CHAT_STATE_DIR || !pi.registerMcpServer) return;

  /** The names of the variables that the script `start` has set for this Pi: they replace those of `setup`. */
  const fromStart = new Set(HYPERSPANNER_START_VARIABLES?.split(","));
  let session: Session = {};
  /** Reads the session's file. Pi, its subagents and its background processes give `process.env` to their commands. */
  const readSession = () => {
    try {
      session = JSON.parse(readFileSync(join(PI_CHAT_STATE_DIR, "sessions", `${PI_CHAT_ID}.json`), "utf8"));
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT") throw e; // a host that the runner did not start has none
    }
    for (const [name, value] of Object.entries(session.variables ?? {}))
      if (!fromStart.has(name)) process.env[name] = value;
  };
  readSession();

  /** The session's own folder, in which the agent can do what it wants. */
  const ownFolder = () => (session.dir ? realPath(session.dir) : undefined);
  /** The worktrees that are there, newest first. */
  const worktrees = () => (session.worktrees ?? []).filter((w) => w.made && existsSync(w.path)).reverse();

  pi.on("session_start", (_event, ctx) => {
    // Another extension can have a tool `bash` of its own, such as one that runs the commands elsewhere.
    if (pi.getAllTools().find((t) => t.name === "bash")?.sourceInfo.source !== "builtin") return;
    const settings = SettingsManager.create(ctx.cwd, getAgentDir(), { projectTrusted: ctx.isProjectTrusted() });
    pi.registerTool({
      ...createBashToolDefinition(ctx.cwd, {
        commandPrefix: settings.getShellCommandPrefix(),
        shellPath: settings.getShellPath(),
        spawnHook: (spawn) => ({ ...spawn, cwd: worktrees()[0]?.path ?? spawn.cwd }),
      }),
      defaultActive: pi.getActiveTools().includes("bash"),
    });
  });

  // ---------------------------------------------------------------- the guard

  const guards = (checkout: string) => !session.guardOff && !turnedOff(checkout);
  /** The main checkouts that the guard has refused an edit in. The agent can try again with a shell command. */
  const refused = new Set<string>();

  /** Why the agent may not change this file, or null if it may. */
  async function refusal(file: string): Promise<string | null> {
    const path = realPath(file);
    // What the agent has cloned into the session's folder belongs to the session.
    if (path.startsWith(`${ownFolder()}/`)) return null;
    const folder = existingFolder(dirname(path));
    const checkout = await mainCheckout(folder);
    if (!checkout || !guards(checkout)) return null;
    // It succeeds if Git ignores the file, and does not track it.
    if ((await git(folder, "check-ignore", "--quiet", path)) !== null) return null;
    // A worktree needs a commit to start from.
    if ((await git(checkout, "rev-parse", "--verify", "HEAD")) === null) return null;
    refused.add(checkout);
    const own = worktrees().find((w) => w.checkout === checkout);
    return (
      `This file is in the repo's main checkout ${checkout}, in which other sessions and the person work too. ` +
      (own
        ? `Change ${join(own.path, relative(checkout, path))} instead: your session has the worktree ${own.path} of this repo.`
        : `Call the tool mcp__hyperspanner__create_worktree with the repo ${checkout} and a branch, and change the file in the new worktree.`)
    );
  }

  // ---------------------------------------------------------------- the check after each run

  /** The main checkouts as they were before the run. */
  let before = new Map<string, Promise<Snapshot | Error | null>>();
  /** The check after the last run. */
  let checking: Promise<void> = Promise.resolve();

  /** Takes a snapshot of each main checkout that the session knows and that has none yet. */
  async function takeSnapshots(cwd: string): Promise<void> {
    const into = before;
    const own = await mainCheckout(cwd);
    const known = [...(own ? [own] : []), ...(session.worktrees ?? []).map((w) => w.checkout), ...refused];
    for (const checkout of known) if (!into.has(checkout)) into.set(checkout, snapshot(checkout, ownFolder()));
    await Promise.all(into.values());
  }

  /** The notice about a main checkout, or null if nothing changed there. */
  async function check(
    checkout: string,
    was: Promise<Snapshot | Error | null>,
    now: typeof was,
  ): Promise<string | null> {
    try {
      // Before the snapshots are there: by then, the next message may have changed the setting.
      if (!guards(checkout)) return null;
      const [a, b] = await Promise.all([was, now]);
      if (!a || !b) return null;
      if (a instanceof Error) throw a;
      if (b instanceof Error) throw b;
      const files = await changedFiles(checkout, a, b);
      if (!files.length) return null;
      const more = files.length > 5 ? ` and ${files.length - 5} more` : "";
      // Another program can have changed them, so this does not blame the agent.
      return `While the agent worked, files changed in the main checkout ${checkout}: ${files.slice(0, 5).join(", ")}${more}`;
    } catch (e) {
      return `Could not check whether files changed in the main checkout ${checkout}: ${e instanceof Error ? e.message : e}`;
    }
  }

  async function checkAll(was: typeof before, now: typeof before, ctx: ExtensionContext): Promise<void> {
    const texts = await Promise.all([...was].map(([checkout, first]) => check(checkout, first, now.get(checkout)!)));
    try {
      for (const text of texts) if (text) ctx.ui.notify(text, "warning");
    } catch {} // Pi has gone on to another session
  }

  // Background subagents go on between two runs, and the end of one starts a run without a message.
  // The snapshots from after the last run then stay, so that the check also finds what the subagents did in between.
  const subagents = new Set<string>();
  const idOf = (info: unknown) => (info as { id: string }).id;
  pi.events.on("subagents:started", (info) => subagents.add(idOf(info)));
  for (const end of ["completed", "failed"]) pi.events.on(`subagents:${end}`, (info) => subagents.delete(idOf(info)));
  pi.on("input", (event, ctx) => {
    if (event.streamingBehavior || event.source === "extension" || subagents.size) return;
    readSession();
    before = new Map();
    takeSnapshots(ctx.cwd).catch(() => {}); // the first tool call tries again
  });
  pi.on("agent_settled", (_event, ctx) => {
    readSession();
    const was = before;
    before = new Map([...was.keys()].map((checkout) => [checkout, snapshot(checkout, ownFolder())]));
    checking = checkAll(was, before, ctx);
  });

  pi.on("tool_call", async (event, ctx) => {
    readSession(); // also for a create_worktree whose answer did not come, as after a stop
    await checking;
    await takeSnapshots(ctx.cwd);
    if (event.toolName !== "edit" && event.toolName !== "write") return;
    const reason = await refusal(agentPath(ctx.cwd, String(event.input.path)));
    if (reason) return { block: true, reason };
  });
  // A background subagent can start its next command before the agent calls another tool.
  pi.on("tool_result", () => readSession());
}
