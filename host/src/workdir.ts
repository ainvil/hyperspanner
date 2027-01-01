// The folder that the agent works in: the top of the repo that it last wrote a file in. The chat's state names the
// branch of that repo (git.ts). Pi keeps its own folder, the chat's; a path that the agent names is relative to that
// one. After a file outside any repo, the last folder stays, and a folder that is gone (a removed worktree) gives way
// to the chat's folder.
import { existsSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { git } from "./git.ts";

async function repoTop(dir: string): Promise<string | null> {
  if (!existsSync(dir)) return null;
  return (await git(dir, ["rev-parse", "--show-toplevel"])) || null;
}

/** A path as Pi reads it (its resolveToCwd): `@` dropped, `~` and `file://` expanded, relative to the chat's folder. */
export function agentPath(cwd: string, path: string): string {
  const p = path.startsWith("@") ? path.slice(1) : path;
  const t = p === "~" ? homedir() : p.startsWith("~/") ? homedir() + p.slice(1) : p;
  return resolve(cwd, t.startsWith("file://") ? fileURLToPath(t) : t);
}

export class WorkDir {
  /** The chat's folder: Pi's own, and the one to go back to. */
  private home: string;
  private current: string;
  private onMove: (dir: string) => void;
  /** Goes up with each move or lookup: an older lookup that ends late changes nothing. */
  private seq = 0;

  constructor(home: string, onMove: (dir: string) => void) {
    this.home = home;
    this.current = home;
    this.onMove = onMove;
  }

  /** The agent wrote `path` (as it named it): moves to that file's repo, if it is in one. */
  follow(path: string): Promise<void> {
    return this.followLast([path]);
  }

  /**
   * The files that a session wrote, oldest first: moves to the repo of the last one that is in one.
   * A session that wrote into no repo changes nothing.
   */
  async followLast(paths: string[]): Promise<void> {
    const seq = ++this.seq;
    // One lookup per folder, newest first.
    const newestFirst = [...new Set(paths.map((p) => dirname(agentPath(this.home, p))).reverse())];
    for (const dir of newestFirst) {
      const top = await repoTop(dir);
      if (seq !== this.seq) return;
      if (top) return this.move(top);
    }
    this.check();
  }

  /** Back home if the folder is gone. */
  check(): void {
    if (this.current !== this.home && !existsSync(this.current)) {
      this.seq++;
      this.move(this.home);
    }
  }

  private move(dir: string): void {
    if (dir === this.current) return;
    this.current = dir;
    this.onMove(dir);
  }
}
