import type { Session } from "../../shared/api.ts";
import { isConnected, machineOf, useApp } from "../store.ts";

export function folderName(folder: string): string {
  return folder.split("/").findLast(Boolean) ?? folder;
}

export function sessionTitle(session: Pick<Session, "title">): string {
  return session.title ?? "New session";
}

/** What follows the folder of a session if the person has more than one machine. */
export function useMachineLabel(session: Pick<Session, "machine">): string {
  return useApp((s) => (s.machines && s.machines.length > 1 ? ` on ${machineOf(s, session.machine)?.name}` : ""));
}

/** A worktree as its repo and its branch. */
export const worktreeName = ({ checkout, branch }: { checkout: string; branch: string }) =>
  `${folderName(checkout)}: ${branch || "no branch"}`;

/** When a saved session last changed: the time if that was today, else the day. */
export function savedTime(ms: number): string {
  const now = new Date();
  const t = new Date(ms);
  if (t.toDateString() === now.toDateString()) return t.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  const year = t.getFullYear() === now.getFullYear() ? undefined : "numeric";
  return t.toLocaleDateString([], { day: "numeric", month: "short", year });
}

const PHASES: Record<string, string> = {
  starting: "Starting",
  idle: "Ready",
  working: "Working",
  compacting: "Compacting",
  exited: "Pi has stopped",
  error: "Error",
  conflict: "Open in another program",
};

const BUSY = { archiving: "Archiving", restoring: "Restoring", deleting: "Deleting" };

/** What the session does, in a word or a few. The app does not know it while it is not connected to the machine. */
export function useSessionStatus(session: Session): string {
  return useApp((s) => {
    if (!isConnected(s, session.machine)) return "Not connected";
    const busy = s.busy[session.id];
    return busy ? BUSY[busy] : sessionStatus(session);
  });
}

function sessionStatus(session: Session): string {
  if (!session.running) return session.open ? "Not running" : "Closed";
  if (session.asks) return "Asks a question";
  return PHASES[session.phase ?? "starting"] ?? session.phase ?? "";
}
