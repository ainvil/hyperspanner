import type { Session } from "../../shared/api.ts";

export function folderName(folder: string): string {
  return folder.split("/").findLast(Boolean) ?? folder;
}

export function sessionTitle(session: Session): string {
  return session.title ?? "New session";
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
