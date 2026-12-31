import type { Session } from "../../shared/api.ts";
import { PanelButton } from "../panel/PanelButton.tsx";
import { sessionStatus, sessionTitle } from "../sessions/names.ts";
import { SessionMenu } from "./SessionMenu.tsx";

export function SessionHeader({ session }: { session: Session }) {
  return (
    <header className="chat-header">
      <div className="chat-names">
        <h1 className="chat-title">{sessionTitle(session)}</h1>
        <span className="chat-folder">{session.folder}</span>
      </div>
      <span className="chat-status" role="status">
        {sessionStatus(session)}
      </span>
      <PanelButton />
      <SessionMenu session={session} />
    </header>
  );
}
