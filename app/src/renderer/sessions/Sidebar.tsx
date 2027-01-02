import type { Session } from "../../shared/api.ts";
import { isConnected, isReachable, machineOf, select, useApp } from "../store.ts";
import { Archived } from "./Archived.tsx";
import { LostMachines } from "./LostMachines.tsx";
import { NewSession } from "./NewSession.tsx";
import { asksNow, folderName, sessionTitle, useMachineLabel, useSessionStatus } from "./names.ts";
import { Resume } from "./Resume.tsx";
import { SessionLink } from "./SessionLink.tsx";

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
      <Archived />
      <LostMachines />
    </nav>
  );
}

function SessionRow({ session, selected }: { session: Session; selected: boolean }) {
  const machineLabel = useMachineLabel(session);
  const status = useSessionStatus(session);
  const connected = useApp((s) => isConnected(s, session.machine));
  const asks = useApp((s) => isReachable(machineOf(s, session.machine))) && asksNow(session);
  return (
    <li>
      <button
        type="button"
        className="session"
        aria-current={selected || undefined}
        data-phase={connected && session.running ? session.phase : "stopped"}
        data-asks={asks || undefined}
        onClick={() => select(session.id)}
      >
        <span className="session-title">{sessionTitle(session)}</span>
        <span className="session-folder" title={session.folder}>
          {folderName(session.folder)}
          {machineLabel}
        </span>
        <span className="session-status">{status}</span>
      </button>
      {session.startedBy && (
        <p className="started-by">
          Started by <SessionLink session={session.startedBy} />
        </p>
      )}
    </li>
  );
}
