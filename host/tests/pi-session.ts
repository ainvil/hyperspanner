import { utimesSync, writeFileSync } from "node:fs";
import { basename } from "node:path";

/** A Pi session file as Pi writes it (header, then entries), last written at `t`. */
export function piSession(path: string, cwd: string, t: string, messages: object[], name?: string): void {
  const entries: object[] = messages.map((message, i) => ({
    type: "message",
    id: `m${i}`,
    parentId: i ? `m${i - 1}` : null,
    timestamp: t,
    message,
  }));
  if (name) entries.push({ type: "session_info", id: "name", parentId: `m${messages.length - 1}`, timestamp: t, name });
  const header = { type: "session", version: 3, id: basename(path), timestamp: t, cwd };
  writeFileSync(path, [header, ...entries].map((e) => `${JSON.stringify(e)}\n`).join(""));
  utimesSync(path, new Date(t), new Date(t));
}
/** A message for `piSession`. */
export const text = (role: string, t: string) => ({ role, content: [{ type: "text", text: t }], timestamp: 1 });
