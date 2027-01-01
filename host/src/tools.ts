// The tool classifier: (tool name, args, result) → card title and ToolDetail.
// Names that aren't in PI_TOOLS become a generic card, never an error.
import { isAbsolute, relative } from "node:path";
import { PI_TOOLS } from "./providers/pi/tools.ts";
import type { SessionRef } from "./sender.ts";
import type { ToolDetail } from "./timeline.ts";

export const ARGS_LIMIT = 4 * 1024;
export const CONTENT_LIMIT = 16 * 1024;

type Rec = Record<string, any>;

export type ToolKind = "bash" | "read" | "edit" | "write" | "search";
export type Presented = { title: string; detail: ToolDetail };

export function str(v: unknown): string | undefined {
  return typeof v === "string" ? v : undefined;
}
export function num(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

export function firstLine(s: string, max = 200): string {
  const line = s.split("\n")[0] ?? "";
  const more = s.includes("\n") ? " …" : "";
  return (line.length > max ? line.slice(0, max) + "…" : line) + more;
}

export function prettyArgs(args: unknown): string {
  if (args === undefined || args === null) return "";
  let s: string;
  try {
    s = typeof args === "string" ? args : (JSON.stringify(args, null, 2) ?? "");
  } catch {
    s = String(args);
  }
  return s.length > ARGS_LIMIT ? s.slice(0, ARGS_LIMIT) + "\n…" : s;
}

/** A unified diff from edit args (`edits[]`, or one old/new pair), for when the result has no patch yet. */
export function diffFromEdits(path: string, args: Rec): string | null {
  const one = (e: Rec) => ({ oldText: e.oldText ?? e.old_string, newText: e.newText ?? e.new_string });
  const edits: { oldText?: string; newText?: string }[] = Array.isArray(args.edits)
    ? args.edits.map(one)
    : typeof args.oldText === "string" || typeof args.old_string === "string"
      ? [one(args)]
      : [];
  if (!edits.length) return null;
  const out = [`--- ${path}`, `+++ ${path}`];
  for (const e of edits) {
    const a = String(e.oldText ?? "")
      .replace(/\n$/, "")
      .split("\n");
    const b = String(e.newText ?? "")
      .replace(/\n$/, "")
      .split("\n");
    out.push(`@@ -? +? @@`); // positions unknown until the result's patch arrives
    for (const l of a) out.push(`-${l}`);
    for (const l of b) out.push(`+${l}`);
  }
  return out.join("\n") + "\n";
}

export function presentTool(name: string, args: unknown, cwd: string): Presented {
  const a: Rec = args && typeof args === "object" ? (args as Rec) : {};
  const rel = (p: string) => {
    if (!p) return p;
    if (isAbsolute(p) && cwd) {
      const r = relative(cwd, p);
      if (!r.startsWith("..") && !isAbsolute(r)) return r || ".";
    }
    return p;
  };
  const path = str(a.path) ?? str(a.file_path) ?? "";
  const lower = name.toLowerCase();
  switch (PI_TOOLS[lower]) {
    case "bash": {
      const command = str(a.command) ?? "";
      return { title: `$ ${firstLine(command)}`, detail: { type: "bash", command } };
    }
    case "read": {
      const offset = num(a.offset);
      const limit = num(a.limit);
      let range = "";
      if (offset !== undefined && limit !== undefined) range = `:${offset}-${offset + limit - 1}`;
      else if (offset !== undefined) range = `:${offset}`;
      else if (limit !== undefined) range = `:1-${limit}`;
      const d: ToolDetail = {
        type: "read",
        path,
        ...(offset !== undefined ? { offset } : {}),
        ...(limit !== undefined ? { limit } : {}),
      };
      return { title: `Read ${rel(path)}${range}`, detail: d };
    }
    case "edit":
      return { title: `Edit ${rel(path)}`, detail: { type: "edit", path, diff: diffFromEdits(rel(path), a) } };
    case "write": {
      const content = str(a.content);
      return {
        title: `Write ${rel(path)}`,
        detail: {
          type: "write",
          path,
          ...(content !== undefined
            ? { bytes: Buffer.byteLength(content), content: content.slice(0, CONTENT_LIMIT) }
            : {}),
        },
      };
    }
    case "search": {
      const query = str(a.pattern) ?? str(a.query);
      const p = str(a.path);
      const verb = lower === "grep" ? "Grep" : lower === "find" || lower === "glob" ? "Find" : "List";
      const title = lower === "ls" ? `List ${rel(p ?? ".")}` : `${verb} ${query ?? ""}${p ? ` in ${rel(p)}` : ""}`;
      return {
        title: title.trim(),
        detail: {
          type: "search",
          tool: lower,
          ...(query !== undefined ? { query } : {}),
          ...(p !== undefined ? { path: p } : {}),
        },
      };
    }
  }
  const mcp = /^mcp__([^_]+(?:_[^_]+)*?)__(.+)$/.exec(name);
  if (mcp) {
    const [, server, tool] = mcp as unknown as [string, string, string];
    const session = server === OWN_SERVER ? sessionIn(a) : null;
    const detail: ToolDetail = { type: "generic", server, tool, ...(session ? { session } : {}) };
    return { title: `mcp ${server} · ${tool}`, detail };
  }
  if (lower === "mcp" && (str(a.tool) || str(a.server))) {
    const server = str(a.server);
    const tool = str(a.tool) ?? "";
    return {
      title: `mcp ${server ? server + " · " : ""}${tool}`.trim(),
      detail: { type: "generic", ...(server ? { server } : {}), tool: tool || name },
    };
  }
  const summary = Object.values(a).find((v) => typeof v === "string" && v.length > 0) as string | undefined;
  return { title: summary ? `${name} ${firstLine(summary, 80)}` : name, detail: { type: "generic", tool: name } };
}

/** The MCP server with the tools for sessions, `hyperspanner-runner mcp`. */
const OWN_SERVER = "hyperspanner";

/** The session that the arguments or the result of one of its tools name. Without a `machine`, it is on the host's own. */
function sessionIn(v: Rec): SessionRef | null {
  const session = str(v.session);
  return session ? { machine: str(v.machine) ?? "", session } : null;
}

/** The session that `start_session` has made. Pi's session file keeps only the text of the result, which is JSON. */
function startedSession(output: string): SessionRef | null {
  try {
    const v = JSON.parse(output);
    return v && typeof v === "object" ? sessionIn(v) : null;
  } catch {
    return null;
  }
}

function exitCode(result: unknown, isError: boolean, output: string): number | null {
  const r: Rec = result && typeof result === "object" ? (result as Rec) : {};
  const sc = r.structuredContent;
  if (sc && typeof sc === "object") {
    if ("exit_code" in sc) return num((sc as Rec).exit_code) ?? null;
    if ("exitCode" in sc) return num((sc as Rec).exitCode) ?? null;
  }
  const d = r.details;
  if (d && typeof d === "object" && "exitCode" in d) return num((d as Rec).exitCode) ?? null;
  const m = /Command exited with code (\d+)\s*$/.exec(output);
  if (m) return Number(m[1]);
  if (/Command aborted\s*$/.test(output)) return null;
  return isError ? null : 0;
}

/**
 * The question and the answer in a result of extension/ask-user/pi-chat-ask-user.ts, where null means that the person skipped it.
 * The `ask_user` of another extension has a result of another shape, and its card stays generic.
 */
function questionOf(result: unknown): ToolDetail | null {
  const d = (result as Rec | null | undefined)?.details;
  if (typeof d?.question !== "string" || (d.answer !== null && typeof d.answer !== "string")) return null;
  return { type: "question", question: d.question, answer: d.answer };
}

/** Updates a tool card's detail from the tool's native result: the exit code for shells, the real patch for edits, a question's answer, the session that a call has started. */
export function applyResult(detail: ToolDetail, result: unknown, isError: boolean, output: string): ToolDetail {
  if (detail.type === "generic" && detail.tool === "ask_user" && !isError) return questionOf(result) ?? detail;
  if (detail.type === "generic" && detail.server === OWN_SERVER && detail.tool === "start_session" && !isError) {
    const session = startedSession(output);
    return session ? { ...detail, session } : detail;
  }
  if (detail.type === "edit") {
    const patch = str((result as Rec | null | undefined)?.details?.patch);
    if (patch) detail.diff = patch;
  }
  if (detail.type === "bash") detail.exitCode = exitCode(result, isError, output);
  return detail;
}
