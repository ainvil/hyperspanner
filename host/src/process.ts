// Processes, as the host reads and stops them: `ps` and process groups.
import { spawnSync } from "node:child_process";

/** Whether the process group that `pid` leads (a child spawned detached) still runs anything. */
export function groupAlive(pid: number): boolean {
  try {
    process.kill(-pid, 0);
    return true;
  } catch {
    return false;
  }
}

/** Signals that group; one that is gone is fine. */
export function killGroup(pid: number, sig: NodeJS.Signals): void {
  try {
    process.kill(-pid, sig);
  } catch {}
}

/** Who `pid` is: its start time, which a reused pid doesn't share. "gone": no such process; null: couldn't say. */
export function startStamp(pid: number): string | "gone" | null {
  const r = spawnSync("ps", ["-o", "lstart=", "-p", String(pid)], {
    encoding: "utf8",
    timeout: 5000,
    env: { ...process.env, LC_ALL: "C", TZ: "UTC" },
  });
  if (r.error || r.status === null) return null;
  const out = r.stdout.trim();
  return out || (r.status !== 0 ? "gone" : null);
}

/** The process's command line, split at spaces, or null when it can't be read (or it's gone). */
export function commandLine(pid: number): string[] | null {
  const r = spawnSync("ps", ["-o", "args=", "-p", String(pid)], { encoding: "utf8", timeout: 5000 });
  return r.status === 0 ? r.stdout.trim().split(/\s+/).filter(Boolean) : null;
}
