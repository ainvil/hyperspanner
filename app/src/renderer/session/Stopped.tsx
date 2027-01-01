import { useState } from "react";
import type { Session, SessionOp } from "../../shared/api.ts";
import { openSession, report, useApp } from "../store.ts";

/** Below the timeline of a session whose host does not run. */
export function Stopped({ session }: { session: Session }) {
  const busy = useApp((s) => s.busy[session.id]);
  if (busy)
    return (
      <div className="stopped">
        <p>The app is {busy} this session, which can take minutes.</p>
      </div>
    );
  return (
    <SessionButton session={session} label="Open" ops={["open"]}>
      {session.open ? "This session is not running." : "This session is closed."}
    </SessionButton>
  );
}

/** In place of a session whose host speaks another version of the protocol. */
export function OtherVersion({ session }: { session: Session }) {
  return (
    <SessionButton session={session} label="Restart the session" ops={["close", "open"]}>
      This session still runs the version that it started with, which this app cannot show. A restart keeps the
      conversation, but stops what pi is doing now.
    </SessionButton>
  );
}

type Props = { session: Session; label: string; ops: SessionOp[]; children: React.ReactNode };

function SessionButton({ session, label, ops, children }: Props) {
  const [busy, setBusy] = useState(false);
  const run = async () => {
    setBusy(true);
    try {
      for (const op of ops)
        if (op === "open") await openSession(session.id);
        else await window.hyperspanner.sessionOp(op, session.id);
    } catch (e) {
      report(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="stopped">
      <p>{children}</p>
      <button type="button" className="button primary" disabled={busy} onClick={run}>
        {label}
      </button>
    </div>
  );
}
