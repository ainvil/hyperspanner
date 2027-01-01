import { type State, select, useApp } from "../store.ts";
import { sessionTitle } from "./names.ts";

type Props = {
  /** The session's `id`. */
  session: string;
  /** What to call the session. Without it, that is its title. */
  name?: string;
};

/** Names a session, and opens it with a click. If that is not possible, it says why. */
export function SessionLink({ session, name }: Props) {
  const found = useApp((s) => s.sessions?.find((x) => x.id === session));
  const why = useApp((s) => whyMissing(s, session));
  if (!found)
    return (
      <span className="session-link-missing">
        {name ? `${name} (${why})` : `${why === "removed" ? "a" : "an"} ${why} session`}
      </span>
    );
  const title = sessionTitle(found);
  return (
    <button type="button" className="session-link" title={`Open “${title}”`} onClick={() => select(session)}>
      {name ?? title}
    </button>
  );
}

/** Why a session is not in the list. It counts as removed if its machine is connected, or gone itself. */
export function whyMissing({ machines }: Pick<State, "machines">, session: string): "removed" | "unreachable" {
  const machine = machines?.find((m) => session.startsWith(`${m.id}/`));
  return !machines || (machine && machine.connection.state !== "connected") ? "unreachable" : "removed";
}
