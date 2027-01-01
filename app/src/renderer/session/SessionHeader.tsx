import type { Session } from "../../shared/api.ts";
import { PanelButton } from "../panel/PanelButton.tsx";
import { sessionTitle, useMachineLabel, useSessionStatus, worktreeName } from "../sessions/names.ts";
import { SessionLink } from "../sessions/SessionLink.tsx";
import { SessionMenu } from "./SessionMenu.tsx";

export function SessionHeader({ session }: { session: Session }) {
  const machineLabel = useMachineLabel(session);
  const status = useSessionStatus(session);
  return (
    <header className="chat-header">
      <div className="chat-names">
        <h1 className="chat-title">{sessionTitle(session)}</h1>
        <span className="chat-folder">
          {session.folder}
          {machineLabel}
        </span>
        {!!session.worktrees?.length && (
          <ul className="worktrees" aria-label="Worktrees">
            {session.worktrees.map((w) => (
              <li key={w.path} title={w.path}>
                {worktreeName(w)}
              </li>
            ))}
          </ul>
        )}
        {session.startedBy && (
          <span className="started-by">
            Started by <SessionLink session={session.startedBy} />
          </span>
        )}
      </div>
      <span className="chat-status" role="status">
        {status}
      </span>
      <PanelButton />
      <SessionMenu session={session} />
    </header>
  );
}
