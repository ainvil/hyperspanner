import { execFile } from "node:child_process";
import { existsSync } from "node:fs";
import { readdir, readlink, realpath, stat } from "node:fs/promises";
import { homedir } from "node:os";
import { join, sep } from "node:path";
import { addFunction, listMachines, listSessions, type Program } from "hyperspanner/program";

/** Where the repos are: in this folder, and in the folders in it. */
const PROJECTS = join(homedir(), "projects");
/** A worktree is old if nobody has committed, switched or staged anything there for so many days. */
const OLD_DAYS = 14;
/** So many worktrees are checked at the same time. */
const AT_ONCE = 4;

export type Found = {
  path: string;
  /** The repo's main checkout. */
  repo: string;
  /** Empty if the worktree is on no branch. */
  branch: string;
  days: number;
  /** Why it has to stay, or null if nothing would be lost with it. */
  keep: string | null;
  /** What Git ignores there, such as `node_modules/`. It goes with the worktree. */
  ignored: string[];
};

function run(program: string, args: string[], input = "", timeout = 30_000): Promise<string> {
  return new Promise((resolve, reject) => {
    // Without the locks, `git status` does not write to the worktree, which would make it look used.
    const env = { ...process.env, GIT_OPTIONAL_LOCKS: "0", GIT_TERMINAL_PROMPT: "0" };
    const options = { env, timeout, maxBuffer: 64 << 20 };
    const child = execFile(program, args, options, (error, stdout, stderr) =>
      error
        ? reject(new Error(`${program} ${args.join(" ")} failed: ${stderr.trim() || error.message}`))
        : resolve(stdout),
    );
    child.stdin?.on("error", () => {}); // git has ended before it has read all
    child.stdin?.end(input);
  });
}

const git = (folder: string, args: string[], input?: string, timeout?: number) =>
  run("git", ["-C", folder, ...args], input, timeout);

/** Splits what Git prints with `-z`. */
const split = (text: string) => text.split("\0").filter(Boolean);
const isIn = (path: string, folder: string) => path === folder || path.startsWith(folder + sep);

async function repos(): Promise<string[]> {
  const foldersIn = async (folder: string) =>
    (await readdir(folder, { withFileTypes: true }))
      .filter((entry) => entry.isDirectory() && !entry.name.startsWith("."))
      .map(({ name }) => join(folder, name));
  // In a worktree, `.git` is a file, so these are the main checkouts.
  const isRepo = (folder: string) =>
    stat(join(folder, ".git")).then(
      (info) => info.isDirectory(),
      () => false,
    );
  if (!existsSync(PROJECTS)) return [];
  // A folder that this user may not read has no repo that the cleaner could work on.
  const found: string[] = [];
  for (const folder of await foldersIn(PROJECTS)) {
    if (await isRepo(folder)) found.push(folder);
    else for (const inside of await foldersIn(folder).catch(() => [])) if (await isRepo(inside)) found.push(inside);
  }
  return found;
}

/** What `git worktree list` says about the worktrees whose folders are there, without the main checkout. */
async function worktrees(repo: string): Promise<{ path: string; branch: string; locked: boolean }[]> {
  const list = (await git(repo, ["worktree", "list", "--porcelain", "-z"])).split("\0\0").slice(1);
  const found = [];
  for (const lines of list.map(split)) {
    const value = (name: string) => lines.find((line) => line.startsWith(`${name} `))?.slice(name.length + 1);
    const path = value("worktree");
    if (!path || !existsSync(path)) continue;
    const locked = lines.some((line) => line === "locked" || line.startsWith("locked "));
    found.push({ path: await realpath(path), branch: value("branch")?.replace("refs/heads/", "") ?? "", locked });
  }
  return found;
}

/** The commits that the remotes of a repo have right now, as input for `git rev-list` that leaves them out. */
async function pushed(repo: string): Promise<string> {
  let commits = "";
  for (const remote of (await git(repo, ["remote"])).split("\n").filter(Boolean)) {
    const lines = (await git(repo, ["ls-remote", "--quiet", remote])).split("\n").filter(Boolean);
    const refs = lines.map((line) => line.split("\t") as [commit: string, name: string]);
    // The repo may not know the newest commits of the branches yet, so this gets them by their IDs. A plain fetch would
    // also move `origin/…`, by which `git push --force-with-lease` knows what the person has seen.
    const tips = refs.filter(([, name]) => name.startsWith("refs/heads/")).map(([commit]) => `${commit}\n`);
    const known = await git(repo, ["cat-file", "--batch-check"], tips.join(""));
    const missing = known.split("\n").filter((line) => line.endsWith(" missing"));
    const fetch = [
      "fetch",
      "--quiet",
      "--no-tags",
      "--no-write-fetch-head",
      "--no-recurse-submodules",
      "--stdin",
      remote,
    ];
    if (missing.length) await git(repo, fetch, missing.map((line) => `${line.split(" ")[0]}\n`).join(""));
    for (const [commit] of refs) commits += `^${commit}\n`;
  }
  return commits;
}

/** `by`: who uses the folder, as a reason for the person. */
type Used = { folder: string; by: string };

/** The folders that the sessions of this machine use. Closed sessions can go on, so they count. */
async function usedBySessions(): Promise<Used[]> {
  const self = (await listMachines()).find((machine) => machine.self);
  if (!self) throw new Error("The server does not know this machine.");
  const used = [];
  for (const { title, folder, worktrees } of await listSessions({ machine: self.id })) {
    if (!worktrees) throw new Error("The runner is too old to say which worktrees its sessions have.");
    for (const path of [folder, ...worktrees.map((w) => w.path)])
      used.push({
        folder: await realpath(path).catch(() => path),
        by: `The session “${title ?? "New session"}” uses it`,
      });
  }
  return used;
}

/** The working directories of all programs of this user. */
async function usedByPrograms(): Promise<Used[]> {
  const ids = (await readdir("/proc")).filter((name) => /^\d+$/.test(name));
  const folders = await Promise.all(ids.map((id) => readlink(`/proc/${id}/cwd`).catch(() => "")));
  return folders.map((folder) => ({ folder, by: "A program runs in it" }));
}

/** What the checks of all worktrees of a repo need. */
type Known = { pushed: string; branchLogs: string; stashes: string[]; used: Used[] };

async function whatIsKnown(repo: string): Promise<Known> {
  return {
    pushed: await pushed(repo),
    // Where the branches have been, such as before `git commit --amend`. These logs stay in the repo.
    branchLogs: await git(repo, ["log", "--walk-reflogs", "--branches", "--format=^%H"]),
    stashes: split(await git(repo, ["stash", "list", "-z", "--format=%gs"])),
    used: [...(await usedBySessions()), ...(await usedByPrograms())],
  };
}

/** Why a worktree has to stay. Each doubt counts as a reason, since nobody can bring the files back. */
async function reasonToKeep(
  { path, branch, locked }: { path: string; branch: string; locked: boolean },
  { pushed, branchLogs, stashes, used }: Known,
  changes: string[],
): Promise<string | null> {
  if (locked) return "It is locked";
  const use = used.find(({ folder }) => isIn(folder, path));
  if (use) return use.by;

  const own = await gitFolder(path);
  const begun = ["rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"];
  if (begun.some((name) => existsSync(join(own, name)))) return "A merge, a rebase or the like is not finished";

  const files = split(await git(path, ["ls-files", "-v", "--stage", "-z"]));
  const inner = await run("find", [path, "-mindepth", "2", "-name", ".git", "-print", "-quit"]);
  if (inner || files.some((file) => file.slice(2).startsWith("160000 "))) return "There is another repo in it";

  const count = async (args: string[], input: string) =>
    (await git(path, ["rev-list", "--ignore-missing", "--stdin", ...args], input)).split("\n").filter(Boolean).length;
  const unpushed = await count(["HEAD"], pushed);
  if (unpushed) return `Commits that no remote has: ${unpushed}`;
  // Commits that were made on no branch and left behind are only in the worktree's own log, which goes with it.
  const log = await git(path, ["log", "--walk-reflogs", "--format=%H", "HEAD"]);
  const left = await count(["--not", "--branches", "--tags"], log + pushed + branchLogs);
  if (left) return `Commits that are on no branch: ${left}`;

  // All worktrees of a repo share its stashes, which say on which branch they were made. Without a branch, each could be from here.
  for (const stash of stashes) {
    const on = /^(?:WIP on|On) (.+?): /.exec(stash)?.[1];
    if (!on || !branch || on === branch) return "There is a stash that can be from here";
  }

  // With `assume-unchanged` (a small letter) or `skip-worktree` (S), Git does not look for changes in a file.
  if (files.some((file) => /^[a-zS] /.test(file) && existsSync(join(path, file.slice(file.indexOf("\t") + 1)))))
    return "Git was told not to look at some of its files";
  if (changes.length) return `Files with changes that are not committed: ${changes.length}`;
  return null;
}

/** Where Git keeps what belongs to this worktree only. */
const gitFolder = async (path: string) => (await git(path, ["rev-parse", "--absolute-git-dir"])).trimEnd();

const status = async (path: string) =>
  split(
    await git(path, [
      "status",
      "--porcelain",
      "-z",
      "--no-renames",
      "--untracked-files=all",
      "--ignored=matching",
      "--ignore-submodules=none",
    ]),
  );

async function daysWithoutUse(path: string): Promise<number> {
  const own = await gitFolder(path).catch(() => null); // if it is broken, the check says why
  const files = [path, ...(own ? ["HEAD", "index", "logs/HEAD"].map((name) => join(own, name)) : [])];
  const times = await Promise.all(
    files.map((file) =>
      stat(file).then(
        (info) => info.mtimeMs,
        () => 0,
      ),
    ),
  );
  return Math.floor((Date.now() - Math.max(...times)) / 86_400_000);
}

/** Finds the old worktrees of a repo, or only the one with this path. */
async function find(repo: string, only?: string): Promise<Found[]> {
  const old: { path: string; branch: string; locked: boolean; days: number }[] = [];
  for (const worktree of await worktrees(repo)) {
    if (only && worktree.path !== only) continue;
    const days = await daysWithoutUse(worktree.path);
    if (days >= OLD_DAYS) old.push({ ...worktree, days });
  }
  if (!old.length) return [];
  const known = await whatIsKnown(repo).catch((error: Error) => error);
  const found: Found[] = [];
  const check = async () => {
    for (let worktree = old.shift(); worktree; worktree = old.shift()) {
      const { path, branch, days } = worktree;
      const row: Found = { path, repo, branch, days, keep: null, ignored: [] };
      found.push(row);
      try {
        if (known instanceof Error) throw known;
        const lines = await status(path);
        const isIgnored = (line: string) => line.startsWith("!! ");
        row.ignored = lines.filter(isIgnored).map((line) => line.slice(3));
        row.keep = await reasonToKeep(
          worktree,
          known,
          lines.filter((line) => !isIgnored(line)),
        );
      } catch (error) {
        row.keep = (error as Error).message;
      }
    }
  };
  await Promise.all(Array.from({ length: AT_ONCE }, check));
  return found.sort((a, b) => b.days - a.days || a.path.localeCompare(b.path));
}

/** Looks again right before it removes the worktree, since the list can be old by now. Its branch stays. */
async function remove(repo: string, path: string): Promise<void> {
  const [found] = await find(repo, path);
  if (!found) throw new Error("There is no old worktree at this path any more");
  if (found.keep) throw new Error(found.keep);
  // Without `--force`, Git looks once more itself. By its own setting, it could pass over new files.
  // It gets all the time that it needs, since something that stops it halfway leaves a broken worktree.
  await git(repo, ["-c", "status.showUntrackedFiles=all", "worktree", "remove", path], "", 0);
}

export default (() => {
  addFunction("repos", repos);
  // The app asks for one repo at a time: a call has a minute, and one repo that fails does not hide the others.
  addFunction("find", (repo: string) => find(repo));
  addFunction("remove", remove);
}) satisfies Program;
