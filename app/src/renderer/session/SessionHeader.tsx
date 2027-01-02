import type { Session } from "../../shared/api.ts";
import { PanelButton } from "../panel/PanelButton.tsx";
import { sessionTitle, useMachineLabel, useSessionStatus, worktreeName } from "../sessions/names.ts";
import { StartedBy } from "../sessions/StartedBy.tsx";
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
        <StartedBy session={session} />
      </div>
      <span className="chat-status" role="status">
        {status}
      </span>
      <PanelButton />
      <SessionMenu session={session} />
    </header>
  );
}
