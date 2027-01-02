// Errors of pi and of its providers, in words for the person.

/** Why pi cannot use a login. "missing": it has none. "expired": it has one that does not work any more. */
export type LoginProblem = "missing" | "expired";
/** The field `raw` holds the whole error, if `text` leaves something of it out. */
export type Explained = { text: string; raw?: string; login?: LoginProblem };

type Rec = Record<string, unknown>;

/** Pi's own texts (pi 1.12.0: `core/auth-guidance.js`). They advise `/login`, which only pi's terminal UI has. */
const NO_LOGIN = /^(?:No API key(?: found)? for (.+?)\.?(?:\n|$)|No models? (?:available|selected)\.)/;
/** Pi's texts about a login that it has (`core/agent-session.js` there, and `auth/` in pi-ai). */
const LOGIN_FAILS =
  /\b(?:use|run) ?[`'"]?\/login\b|\bOAuth (?:refresh|auth derivation) failed\b|\btoken refresh (?:unauthorized|failed|error|request failed)\b/i;
const PROVIDER =
  /^(?:Authentication failed for|OAuth (?:refresh|auth derivation) failed for) "?([\w.-]+?)"?(?:\.\s|[.:]?$)/;

const STATUS = /^(?:(?:API |HTTP )?error:? )?(?:HTTP )?([45]\d\d)\b[:\s]*/i;
/** What stands in the place of a message, and says nothing. */
const NO_MESSAGE = /^(?:error|status code|\(no body\)|status code \(no body\))?[.:]?$/i;

/** Returns an error of pi as it is, unless it is about a login, or the answer of a provider. */
export function explainError(error: string): Explained {
  const all = error.trim();
  const missing = NO_LOGIN.exec(all);
  if (missing) {
    const provider = missing[1] && missing[1] !== "the selected model" ? ` for ${missing[1].replaceAll('"', "")}` : "";
    return { text: `Pi has no login${provider} on this machine.`, login: "missing" };
  }

  const answer = readAnswer(all);
  const is = (status: number[], name: RegExp) => status.includes(answer.status ?? 0) || name.test(answer.names);
  if (is([401], /\b(?:authentication_error|invalid_api_key|UNAUTHENTICATED)\b/))
    return { text: "The provider did not accept pi's login, which may have expired.", raw: all, login: "expired" };
  if (LOGIN_FAILS.test(all)) {
    const provider = PROVIDER.exec(all)?.[1];
    return {
      text: `Pi could not use its login${provider ? ` for ${provider}` : ""}. It may have expired, or the machine has no network.`,
      raw: all,
      login: "expired",
    };
  }
  if (!answer.status && !answer.isJson) return { text: error };

  const { message, status = 0 } = answer;
  const say = (what: string, without = `${what}.`) => ({
    text: message ? sentence(`${what}: ${message}`) : without,
    raw: all,
  });
  if (is([429], /\b(?:rate_limit\w*|RESOURCE_EXHAUSTED|insufficient_quota|usage_limit\w*)\b/))
    return say("The limit of the provider is reached", "The limit of the provider is reached. Try again later.");
  if (is([503, 529], /\b(?:overloaded\w*|UNAVAILABLE)\b/))
    return say("The provider is overloaded", "The provider is overloaded. Try again later.");
  if (status >= 500) return say("The provider has a problem");
  if (status) return say("The provider refused the request");
  return { text: message ? sentence(message) : "The provider answered with an error.", raw: all };
}

type Answer = { status?: number; names: string; message: string | null; isJson: boolean };

/** Reads the answer of a provider, as its library puts it into the text of an error: `429 {"error":{"message":"…"}}`. */
function readAnswer(text: string): Answer {
  const found = STATUS.exec(text);
  const rest = found ? text.slice(found[0].length) : text;
  const status = found ? { status: Number(found[1]) } : {};
  const json = answerIn(rest);
  if (!json) return { ...status, names: "", message: isMessage(rest) ? rest.trim() : null, isJson: false };

  const inner = typeof json.error === "object" && json.error ? (json.error as Rec) : json;
  const code = [inner.code, inner.status, json.code, json.status].find(
    (c) => typeof c === "number" && c >= 400 && c < 600,
  );
  const names = [inner.type, inner.code, inner.status, json.type].filter((n) => typeof n === "string").join(" ");
  const message = [inner.message, json.error, json.message, json.detail].find((m) => typeof m === "string") as
    | string
    | undefined;
  // Some providers pass on the answer of another one as their message.
  const nested = message && answerIn(message) ? readAnswer(message) : null;
  return {
    ...(typeof code === "number" ? { status: code } : {}),
    ...status,
    names: [names, nested?.names].filter(Boolean).join(" "),
    message: nested ? nested.message : message && isMessage(message) ? message.trim() : null,
    isJson: true,
  };
}

const isMessage = (text: string) =>
  !NO_MESSAGE.test(text.trim()) && !/^overloaded[.!]?$/i.test(text.trim()) && !/<(?:!doctype|html)\b/i.test(text);

/**
 * The JSON of a provider's answer: an object with an error, or any that is the whole text. Another one in a text, such as
 * the schema that a message quotes, is a part of what the text says.
 */
function answerIn(text: string): Rec | null {
  const at = text.indexOf("{");
  if (at < 0) return null;
  try {
    const value: unknown = JSON.parse(text.slice(at, text.lastIndexOf("}") + 1));
    if (typeof value !== "object" || !value) return null;
    return "error" in value || ("type" in value && value.type === "error") || at === text.search(/\S/)
      ? (value as Rec)
      : null;
  } catch {
    return null;
  }
}

const sentence = (text: string) => {
  const t = text[0]!.toUpperCase() + text.slice(1);
  return /[.!?…)”"]$/.test(t) ? t : `${t}.`;
};
