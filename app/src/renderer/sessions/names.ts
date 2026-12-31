import type { Session } from "../../shared/api.ts";

export function folderName(folder: string): string {
  return folder.split("/").findLast(Boolean) ?? folder;
}

export function sessionTitle(session: Session): string {
  return session.title ?? "New session";
}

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

/** What the session does, in a word or a few. */
export function sessionStatus(session: Session): string {
  if (!session.running) return session.open ? "Not running" : "Closed";
  if (session.asks) return "Asks a question";
  return PHASES[session.phase ?? "starting"] ?? session.phase ?? "";
}
