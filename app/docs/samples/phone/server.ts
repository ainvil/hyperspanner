import { listSessions, onEvent, type Program, readSession, type Session, store } from "hyperspanner/program";

// The address of a topic, such as https://ntfy.sh/<a long random name>, and a token if the topic needs one.
// Both are variables of the plugin host, and not in the store: whoever knows the topic can read the messages.
const { NTFY_URL, NTFY_TOKEN } = process.env;

type Counts = NonNullable<Session["runs"]>;
/**
 * What the messages have covered so far, by the ID of the session. It is null while nobody counts the session's runs.
 * Nobody repeats an event that the plugin has missed, so it compares these counts with those of the sessions. So it also
 * sends one message for a question if it starts again in between.
 */
type Covered = Record<string, Counts | null>;

async function look(): Promise<void> {
  const before = await store.get<Covered>("covered");
  const sessions = await listSessions();
  const covered: Covered = { ...before };
  for (const session of sessions) {
    const isNew = before && !(session.id in before) && session.runs;
    covered[session.id] ??= isNew ? NOTHING : allButTheQuestion(session);
  }
  // An archived session can come back, so its counts stay for a while. The first ones here are the oldest.
  const listed = new Set(sessions.map(({ id }) => id));
  const archived = Object.keys(covered).filter((id) => !listed.has(id));
  for (const id of archived.slice(0, -1000)) delete covered[id];
  await store.set("covered", covered);

  for (const session of sessions) {
    const last = covered[session.id];
    if (!session.runs || !last || same(last, session.runs)) continue;
    const message = await messageFor(session, session.runs, last);
    if (message) await send(message);
    // If this fails, or the plugin ends right here, the message comes twice. The other order could lose a question.
    covered[session.id] = session.runs;
    await store.set("covered", covered);
  }
}

const NOTHING: Counts = { finished: 0, failed: 0, questions: 0 };

/** For what was there before the plugin: only a question that waits now is worth a message. */
function allButTheQuestion({ runs, asks }: Session): Counts | null {
  return runs && { ...runs, questions: runs.questions - (asks ? 1 : 0) };
}

const same = (a: Counts, b: Counts) =>
  a.finished === b.finished && a.failed === b.failed && a.questions === b.questions;

type Message = { title: string; message: string; priority: number };

async function messageFor(session: Session, now: Counts, last: Counts): Promise<Message | null> {
  const title = session.title ?? "A session without a title";
  if (now.questions > last.questions && session.asks) {
    try {
      const { question } = await readSession(session.id);
      if (question) return { title: `${title} asks`, message: question.slice(0, 1000), priority: 4 };
      // Somebody has answered it meanwhile, so what remains is the end of a run.
    } catch {
      return { title: `${title} asks`, message: "Open the app to see the question.", priority: 4 };
    }
  }
  if (now.failed > last.failed) return { title, message: "The agent has stopped with an error.", priority: 3 };
  if (now.finished > last.finished) return { title, message: "The agent is done.", priority: 3 };
  return null;
}

async function send(message: Message): Promise<void> {
  // The text of an error goes into the log, so it does not say what the variable holds.
  if (!NTFY_URL || !URL.canParse(NTFY_URL))
    throw new Error("The plugin host needs a variable NTFY_URL with the address of a topic");
  const topic = new URL(NTFY_URL);
  const res = await fetch(new URL(".", topic), {
    method: "POST",
    headers: NTFY_TOKEN ? { Authorization: `Bearer ${NTFY_TOKEN}` } : {},
    body: JSON.stringify({ topic: topic.pathname.split("/").at(-1), ...message }),
    signal: AbortSignal.timeout(10_000),
  });
  if (!res.ok) throw new Error(`ntfy refuses the message: ${res.status}`);
}

let looking = false;
let again = false;
let retry: NodeJS.Timeout | undefined;

/** Looks now, or once more after the look that goes on: two at the same time would send a message twice. */
async function lookSoon(): Promise<void> {
  again = true;
  if (looking) return;
  looking = true;
  clearTimeout(retry);
  while (again) {
    again = false;
    try {
      await look();
    } catch (error) {
      console.error(error);
      clearTimeout(retry);
      retry = setTimeout(lookSoon, 60_000);
    }
  }
  looking = false;
}

export default (() => {
  onEvent(({ type }) => {
    if (type.startsWith("session_") || type === "events_missed") return lookSoon();
  });
  void lookSoon();
}) satisfies Program;
