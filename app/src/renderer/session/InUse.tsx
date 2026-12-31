import type { ClientState, Session } from "../../shared/api.ts";
import { sessionTitle } from "../sessions/names.ts";
import { useApp } from "../store.ts";

type Conflict = NonNullable<ClientState["conflict"]>;

type Props = { session: string; conflict: Conflict; checking: boolean; checked: boolean; onCheck: () => void };

/** Below the timeline of a session that another program has open. Pi would damage its file if both wrote to it. */
export function InUse({ session, conflict, checking, checked, onCheck }: Props) {
  const other = useApp((s) => s.sessions?.find((x) => x.id === conflict.chat));
  return (
    <div className="stopped">
      <p>
        This session is {checked && "still "}open in {programOf(conflict, session, other)}. Close it there, then check
        again.
      </p>
      {/* biome-ignore lint/a11y/noAutofocus: it takes the place of the text box, which had the focus */}
      <button type="button" className="button primary" aria-disabled={checking} onClick={onCheck} autoFocus>
        {checking ? "Checking…" : "Check again"}
      </button>
    </div>
  );
}

function programOf({ chat, terminal, pid }: Conflict, session: string, other: Session | undefined): string {
  if (chat === session) return `an older copy of its own chat host (process ${pid})`;
  if (other) return `“${sessionTitle(other)}”, another session of your list`;
  const where = terminal ? `terminal ${terminal}, process ${pid}` : `process ${pid}`;
  return chat ? `another chat app, such as pi-chat (${where})` : `pi in a terminal (${where})`;
}
