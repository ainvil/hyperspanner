import type { Session } from "../../shared/api.ts";
import { isConnected, isReachable, machineOf, select, useApp } from "../store.ts";
import { Archived } from "./Archived.tsx";
import { LostMachines } from "./LostMachines.tsx";
import { NewSession } from "./NewSession.tsx";
import { asksNow, folderName, sessionTitle, useMachineLabel, useSessionStatus } from "./names.ts";
import { type Group, groupSessions } from "./projects.ts";
import { Resume } from "./Resume.tsx";
import { SessionLink } from "./SessionLink.tsx";

export function Sidebar() {
  const sessions = useApp((s) => s.sessions);
  const projects = useApp((s) => s.projects);
  const machines = useApp((s) => s.machines);
  return (
    <nav className="sidebar" aria-label="Sessions">
      <div className="new-session-buttons">
        <NewSession />
        <Resume />
      </div>
      <div className="sessions">
        {groupSessions(sessions ?? [], projects, machines ?? []).map((group) => (
          <SessionGroup key={`${group.isProject} ${group.id}`} {...group} />
        ))}
      </div>
      <Archived />
      <LostMachines />
    </nav>
  );
}

function SessionGroup({ isProject, name, sessions }: Group) {
  const selected = useApp((s) => s.selected);
  const title = isProject ? name : `On ${name}`;
  return (
    <section aria-label={title}>
      <h2 className="session-group" title={title}>
        {title}
      </h2>
      <ul>
        {sessions.map((s) => (
          <SessionRow key={s.id} session={s} selected={s.id === selected} inProject={isProject} />
        ))}
      </ul>
    </section>
  );
}

/** `inProject`: the title of the group does not name the machine. */
function SessionRow({ session, selected, inProject }: { session: Session; selected: boolean; inProject: boolean }) {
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
          {inProject && machineLabel}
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
