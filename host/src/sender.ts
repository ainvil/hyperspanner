// Who sent a user message (protocol.md "Item"). Decided once, here:
// the app draws a message with `from` as another agent's report, else as the person's.

/** The sender of a message the agent's own route brought in (a Pi extension). */
export const EXTENSION_SENDER = "an extension";

/** A session that sends a message: its ID on its machine, and the machine's ID, which is empty for the host's own machine. */
export type SessionRef = { machine: string; session: string };
/** `fromPlugin`: the ID of the plugin that sends it. */
export type Sender = { from?: string; fromSession?: SessionRef; fromPlugin?: string };

/** Whether a session or a plugin sends the message. The agent then gets it in an envelope, and not as the person's. */
export const hasEnvelope = (s: Sender | undefined): boolean => Boolean(s?.fromSession || s?.fromPlugin);

/** After this many runs in a row without a message of the person, a chat takes no more messages of other sessions and plugins. */
export const MAX_RUNS_WITHOUT_PERSON = 100;

/** What the agent reads about such a message. The parser drops it. */
const NOTE = "Sent by another agent session, not by the user.";
const PLUGIN_NOTE = "Sent by a plugin of the user, not by the user.";

// An attribute ends at a quote, and the envelope's tag at a ">".
const ESCAPES: [string, string][] = [
  ["&", "&amp;"],
  ['"', "&quot;"],
  ["<", "&lt;"],
  [">", "&gt;"],
];
const attribute = (s: string) => ESCAPES.reduce((t, [c, e]) => t.replaceAll(c, e), s);
const fromAttribute = (s: string) => ESCAPES.reduceRight((t, [c, e]) => t.replaceAll(e, c), s);

// In the text, only the closing tag is escaped, so that the agent reads code and markup as they were written. A text that
// has an escaped closing tag already gets one more "amp;", which the parser takes off again.
const body = (s: string) => s.replace(/&((?:amp;)*lt;)(?=\/hc)/gi, "&amp;$1").replace(/<(?=\/hc)/gi, "&lt;");
const fromBody = (s: string) =>
  s.replace(/&(amp;)?((?:amp;)*lt;)(?=\/hc)/gi, (_all, more, rest) => (more ? `&${rest}` : "<"));

/** A message of another session or of a plugin, as the agent gets it. */
export function hcEnvelope(text: string, { from = "", fromSession, fromPlugin }: Sender): string {
  const attributes: Record<string, string> = fromSession
    ? {
        from,
        ...(fromSession.machine ? { machine: fromSession.machine } : {}),
        session: fromSession.session,
        note: NOTE,
      }
    : { from, plugin: fromPlugin ?? "", note: PLUGIN_NOTE };
  const tag = Object.entries(attributes).map(([k, v]) => ` ${k}="${attribute(v)}"`);
  return `<hc${tag.join("")}>\n${body(text)}\n</hc>`;
}

/**
 * Takes a message out of its envelope. An envelope with a `session` or a `plugin` is one of `hcEnvelope`, and its name and text come out
 * as they went in. Any other, such as `<hc from="t7 review" reach="…">text</hc>`, is one of the command `hc send`, which
 * doesn't escape anything.
 */
export function parseHcEnvelope(text: string): { text: string } & Sender {
  const m = /^\s*<hc\b([^>]*)>([\s\S]*?)<\/hc>\s*$/.exec(text);
  if (!m) return { text };
  const of = (name: string) => new RegExp(`\\s${name}="([^"]*)"`).exec(m[1]!)?.[1];
  const from = of("from");
  const session = of("session");
  const plugin = of("plugin");
  if (!from || !(session || plugin)) return { text: m[2]!.trim(), ...(from ? { from } : {}) };
  return {
    text: fromBody(m[2]!.replace(/^\n|\n$/g, "")),
    from: fromAttribute(from),
    ...(session
      ? { fromSession: { machine: fromAttribute(of("machine") ?? ""), session: fromAttribute(session) } }
      : { fromPlugin: fromAttribute(plugin!) }),
  };
}

/**
 * A user message's text without its envelope, and its sender: the envelope's (it names the
 * agent, wherever the message came through: an extension, the agent's history), else the one
 * given (a `send` request's `from`, the adapter's "an extension"), else an
 * extension for the agent's own route. None: the person.
 */
export function senderOf(text: string, source: string, from?: string): { text: string } & Sender {
  const env = parseHcEnvelope(text);
  const who = env.from ?? from ?? (source === "extension" ? EXTENSION_SENDER : undefined);
  return { ...env, ...(who ? { from: who } : {}) };
}

/** The `fromSession` of a `send` request. Throws if it is unusable: the message must not pass for the person's. */
export function sessionRef(v: unknown, from: string | undefined): SessionRef | undefined {
  if (v === undefined || v === null) return undefined;
  const { machine, session } = v as Record<string, unknown>;
  if (typeof machine !== "string" || typeof session !== "string" || !session)
    throw new Error("`fromSession` needs `machine`, which is empty for this machine, and `session`");
  if (!from) throw new Error("A message with `fromSession` needs `from`, the sender's name");
  return { machine, session };
}

/** The `fromPlugin` of a `send` request. It throws as `sessionRef` does. */
export function pluginRef(v: unknown, from: string | undefined): string | undefined {
  if (v === undefined || v === null) return undefined;
  if (typeof v !== "string" || !v) throw new Error("`fromPlugin` has to be the ID of a plugin");
  if (!from) throw new Error("A message with `fromPlugin` needs `from`, the sender's name");
  return v;
}
