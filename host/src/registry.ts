// The chat registry (<stateDir>/chats/<chat>.json) and the session lock
// (<sessionFile>.herdr-chat.lock).
import { chmodSync, linkSync, mkdirSync, readFileSync, renameSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import type { Phase } from "./chat.ts";
import { commandLine, startStamp } from "./process.ts";
import type { Question } from "./questions.ts";

/**
 * What the runs of a chat have come to since its first host. The runner puts the first three into its list, where the
 * server finds out what is new, so they never go down.
 */
export type Runs = {
  /** The runs that ended without an error. One that was stopped counts neither here nor in `failed`. */
  finished: number;
  failed: number;
  /** The questions that runs have asked the person. */
  questions: number;
  /** A run goes on, or has left a question open. If the host has ended without a question, this run has failed. */
  active: boolean;
};

/** What the runner and the clients read about a chat: which process serves it, and where. */
export type RegistryEntry = {
  v: 1;
  chat: string;
  /** The host's process and its Unix socket (protocol.md "Transport"), or null after a clean end. After a crash, they still name the dead host. */
  pid: number | null;
  socket: string | null;
  cwd: string;
  /** Pi's session. It changes if an extension's command puts Pi on another one. */
  sessionFile: string | null;
  agentVersion: string | null;
  /** The chat's title: the session's name, else an extension's title, else the first message, else "Pi". Null until the host knows it. */
  title: string | null;
  /**
   * The chat's phase, and once the host has ended, the last one that it had. If that is "working" or "compacting", the
   * chat's next host says that the run was interrupted.
   */
  phase: Phase | null;
  /** An extension's question waits for an answer. */
  asks: boolean;
  /** Whether the host does something that its end would cut off (chat.ts). An older host doesn't write this and the next two. */
  works?: boolean;
  /** How many subagents and background processes the session's extensions run. */
  subagents?: number;
  processes?: number;
  /** When the person last sent a message from this chat, in ms, or 0 if they haven't since the host started. For extension/pi-chat-subagents-processes.ts. */
  lastMessageAt: number;
  /** How many runs there were in a row without a message of the person (chat.ts). An older host doesn't write it. */
  runsWithoutPerson?: number;
  /** The host can tell a message of a plugin from one of the person. An older host doesn't write it. */
  takesPlugins?: boolean;
  /** An older host doesn't write it. */
  runs?: Runs;
  /** The open questions of a run, for the chat's next host (questions.ts). An older host doesn't write them. */
  questions?: Question[];
};

export function registryPath(stateDir: string, chat: string): string {
  return join(stateDir, "chats", `${chat}.json`);
}

export function atomicWrite(path: string, text: string, mode = 0o600): void {
  mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
  const tmp = `${path}.${process.pid}.${Date.now().toString(36)}.tmp`;
  writeFileSync(tmp, text, { mode });
  chmodSync(tmp, mode);
  renameSync(tmp, path);
}

export function writeRegistry(stateDir: string, entry: RegistryEntry): void {
  atomicWrite(registryPath(stateDir, entry.chat), JSON.stringify(entry, null, 2) + "\n");
}

export function readRegistry(stateDir: string, chat: string): RegistryEntry | null {
  try {
    return JSON.parse(readFileSync(registryPath(stateDir, chat), "utf8"));
  } catch {
    return null;
  }
}

/**
 * The `chat` is null when Pi has the session open outside a chat, where an extension of pi-chat takes the lock. The
 * `terminal` is the holder's, or null: this host always writes null. The `stamp` is the holder's processStamp: null when `ps` couldn't say, and
 * absent in a lock that an old herdr-chat wrote.
 */
export type LockInfo = {
  pid: number;
  chat: string | null;
  terminal: string | null;
  startedAt: number;
  stamp?: string | null;
};

/**
 * The session's lock. The hosts of herdr-chat and pi-chat write the same file, and so does pi-chat's extension for Pi in a
 * terminal. The name must stay: none of them may open a session that another one has open.
 */
export function lockPath(sessionFile: string): string {
  return `${sessionFile}.herdr-chat.lock`;
}

export function pidAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (e) {
    return (e as NodeJS.ErrnoException).code === "EPERM";
  }
}

/**
 * Who `pid` is: its start time as `ps -o lstart` prints it (in UTC, so every caller prints the
 * same; to the second), which a pid reused by another process doesn't share. "gone": no such
 * process. null: `ps` couldn't say (it didn't run).
 */
export function processStamp(pid: number): string | "gone" | null {
  // This process's never changes: read once (claim.ts reads it at start, chat.ts for each session the chat opens).
  if (pid === process.pid) return (ownStamp ??= startStamp(pid));
  return startStamp(pid);
}
let ownStamp: string | "gone" | null | undefined;

/**
 * Whether the process `pid` that recorded `stamp` (its processStamp then) still runs: the pid is
 * alive and has that start time. No stamp recorded, or `ps` couldn't say: the pid alone decides.
 */
export function processRuns(pid: number, stamp: string | null | undefined): boolean {
  if (!Number.isInteger(pid) || pid <= 0 || !pidAlive(pid)) return false;
  if (!stamp) return true;
  const now = processStamp(pid);
  return now === null || now === stamp;
}

/** Whether `pid` runs `serve` for `chat` (its command line); false when `ps` can't say. */
function servesChat(pid: number, chat: string): boolean {
  const args = commandLine(pid) ?? [];
  const at = args.indexOf("--chat");
  return args.includes("serve") && at >= 0 && args[at + 1] === chat;
}

export function readLock(sessionFile: string): LockInfo | null {
  try {
    return JSON.parse(readFileSync(lockPath(sessionFile), "utf8"));
  } catch {
    return null;
  }
}

/**
 * Whether another live process holds the lock `l`, as a host of `chat` sees it: its pid runs, with the start time
 * the lock recorded (a host that died leaves its lock; its pid may go to another process). One of this
 * same chat counts too: a chat has one host (claim.ts), so a live one that isn't this process is
 * a second writer. This host didn't see its claim, because it's
 * in another state folder or somebody deleted it. If such a lock records no start time (`ps`
 * couldn't say), its pid must still run this chat's host (its command line).
 * Pi outside a chat asks with null.
 */
function heldByOther(l: LockInfo, chat: string | null): boolean {
  if (l.pid === process.pid || !processRuns(l.pid, l.stamp)) return false;
  return chat === null || l.chat !== chat || !!l.stamp || servesChat(l.pid, chat);
}

/** The session's lock if another live process holds it, as a host of `chat` sees it. Pi outside a chat asks with null. */
export function lockHolder(sessionFile: string, chat: string | null): LockInfo | null {
  const l = readLock(sessionFile);
  return l && heldByOther(l, chat) ? l : null;
}

/**
 * Takes the lock for this process, unless another live process holds it: returns that one's lock and leaves it in place.
 * Of several processes that take a lock at the same moment, exactly one gets it, if the file system has hard links.
 * Throws if this process can't write the lock: a chat must not open the session without it.
 */
export function takeLock(sessionFile: string, chat: string | null): LockInfo | null {
  const path = lockPath(sessionFile);
  const stamp = processStamp(process.pid);
  const info: LockInfo = {
    pid: process.pid,
    chat,
    terminal: null,
    startedAt: Date.now(),
    stamp: stamp === "gone" ? null : stamp,
  };
  const mine = `${path}.${process.pid}.mine`;
  atomicWrite(mine, JSON.stringify(info) + "\n", 0o644);
  try {
    return linkLock(path, mine, chat);
  } catch (e) {
    if ((e as NodeJS.ErrnoException).syscall !== "link") throw e;
    // The file system has no hard links. Without them, two processes that look at the same moment can both find the
    // lock free and take it.
    const other = lockHolder(sessionFile, chat);
    if (!other) renameSync(mine, path);
    return other;
  } finally {
    rmSync(mine, { force: true });
  }
}

/**
 * Links `mine`, this process's lock, to `path`. If another live process has its lock there, returns that one instead.
 *
 * A link fails if `path` exists, so only one process gets a free lock. A dead process's lock has to be replaced, and
 * deleting it first would let two processes through: the slower one would delete the lock that the faster one has just
 * linked. So a process first takes `<path>.next` in this same way, and only the one that has it may replace the lock.
 * It renames `.next` over the lock, which frees `.next` in the same step. A process that dies before that leaves a
 * `.next` that is a dead process's lock too.
 *
 * A chat's claim (claim.ts) is a folder of numbered files instead. The session's lock has to stay one file, since
 * herdr-chat reads and writes it too.
 */
function linkLock(path: string, mine: string, chat: string | null): LockInfo | null {
  const next = `${path}.next`;
  const until = Date.now() + 2000;
  for (;;) {
    try {
      linkSync(mine, path);
      return null;
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "EEXIST") throw e;
    }
    const found = readText(path);
    if (found === null) continue; // its process has just let go of it
    let l: LockInfo | null = null; // stays null if the file is empty, as it can be after the server has lost power
    try {
      l = JSON.parse(found);
    } catch {}
    if (l && heldByOther(l, chat)) return l;
    const other = linkLock(next, mine, chat);
    if (other) {
      // That process is replacing the lock, which takes it a moment. After that, the lock names the process that has it.
      if (Date.now() < until) continue;
      return other; // it's stuck: suspended, say
    }
    // It's still the lock found above. No other process can replace it now, because that takes `.next`. (Only
    // herdr-chat's host can: it overwrites a dead process's lock.) Asking again whether the lock's process runs
    // wouldn't do: that one can let go of the lock and end just before the answer, and a third process can take the
    // free lock.
    if (readText(path) === found) {
      renameSync(next, path);
      return null;
    }
    unlinkSync(next);
  }
}

/** The file's text, or null if there is no file. */
function readText(path: string): string | null {
  try {
    return readFileSync(path, "utf8");
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw e;
  }
}

/** Removes the lock only if this process holds it. */
export function releaseLock(sessionFile: string, pid = process.pid): void {
  if (readLock(sessionFile)?.pid !== pid) return;
  try {
    unlinkSync(lockPath(sessionFile));
  } catch {}
}
