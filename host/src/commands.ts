// Built-in slash commands (protocol.md "Built-in slash commands") and the merged menu.

export type Command = {
  name: string;
  description: string;
  source: "builtin" | "extension" | "prompt" | "skill";
  handler: "host" | "client";
  args?: string;
};

const B = (name: string, description: string, handler: "host" | "client", args?: string): Command => ({
  name,
  description,
  source: "builtin",
  handler,
  ...(args ? { args } : {}),
});

/** The built-ins, in menu order. The app handles those of the "client". */
export const BUILTINS: Command[] = [
  B("model", "Choose the model", "client", "[provider/id]"),
  B("thinking", "Choose the thinking level (effort)", "client", "[level]"),
  B("compact", "Compact the conversation", "host", "[instructions]"),
  B("new", "Start a new session", "client"),
  B("clear", "Start a new session (alias of /new)", "client"),
  B("name", "Name this session", "host", "<name>"),
  B("resume", "Resume another session", "client"),
  B("login", "Show how to sign pi in to a provider", "host"),
  B("reload", "Restart Pi on this session (re-reads its login, settings and extensions)", "host"),
  B("copy", "Copy the last answer", "client"),
];

/** The menu: the built-ins, then Pi's own commands. One with a built-in's name is never listed. */
export function mergeCommands(builtin: Command[], agentCommands: unknown): Command[] {
  const out = [...builtin];
  if (!Array.isArray(agentCommands)) return out;
  for (const c of agentCommands) {
    if (!c || typeof c !== "object" || typeof c.name !== "string") continue;
    if (builtin.some((b) => b.name === c.name)) continue;
    const source = c.source === "prompt" || c.source === "skill" ? c.source : "extension";
    out.push({
      name: c.name,
      description: typeof c.description === "string" ? c.description : "",
      source,
      handler: "host",
    });
  }
  return out;
}

/** "/name rest" → {name, rest} when the name is one of the offered built-ins, else null. */
export function parseBuiltin(
  text: string,
  builtin: Command[],
): { name: string; rest: string; command: Command } | null {
  const m = /^\/([A-Za-z][\w:-]*)(?:\s+([\s\S]*))?$/.exec(text.trim());
  if (!m) return null;
  const command = builtin.find((c) => c.name === m[1]);
  if (!command) return null;
  return { name: m[1]!, rest: (m[2] ?? "").trim(), command };
}
