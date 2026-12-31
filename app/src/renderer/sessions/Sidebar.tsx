import type { Session } from "../../shared/api.ts";
import { select, useApp } from "../store.ts";
import { NewSession } from "./NewSession.tsx";
import { folderName, sessionStatus, sessionTitle } from "./names.ts";
import { Resume } from "./Resume.tsx";

export function Sidebar() {
  const sessions = useApp((s) => s.sessions);
  const selected = useApp((s) => s.selected);
  return (
    <nav className="sidebar" aria-label="Sessions">
      <div className="new-session-buttons">
        <NewSession />
        <Resume />
      </div>
      <ul className="sessions">
        {sessions?.toReversed().map((s) => (
          <SessionRow key={s.id} session={s} selected={s.id === selected} />
        ))}
      </ul>
    </nav>
  );
}

function SessionRow({ session, selected }: { session: Session; selected: boolean }) {
  return (
    <li>
      <button
        type="button"
        className="session"
        aria-current={selected || undefined}
        data-phase={session.running ? session.phase : "stopped"}
        data-asks={session.asks || undefined}
        onClick={() => select(session.id)}
      >
        <span className="session-title">{sessionTitle(session)}</span>
        <span className="session-folder" title={session.folder}>
          {folderName(session.folder)}
        </span>
        <span className="session-status">{sessionStatus(session)}</span>
      </button>
    </li>
  );
}
