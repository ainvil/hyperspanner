import { useState } from "react";
import type { ClientState, Session } from "../../shared/api.ts";
import { openOnMachine } from "../machines/terminals.tsx";
import { machineOf, report, useApp, useChat } from "../store.ts";

/** Above the text box, while only the person can get pi to go on: it lacks a login, or does not answer. */
export function WayOut({ session }: { session: Session }) {
  const { state } = useChat(session.id);
  return (
    <>
      {state?.signIn && <PiLogin session={session} why={state.signIn} />}
      {state?.stopUnanswered && <NoAnswer session={session.id} />}
    </>
  );
}

function PiLogin({ session, why }: { session: Session; why: NonNullable<ClientState["signIn"]> }) {
  const name = useApp((s) => machineOf(s, session.machine)?.name);
  const first = {
    missing: `Pi has no login on “${name}”.`,
    expired: `Pi’s login on “${name}” does not work any more.`,
    asked: `Pi has its logins on “${name}”, and you sign in there.`,
  }[why];
  return (
    <div className="way-out" role="status">
      <p>
        {first} Open a terminal there, run <code>pi</code>, and sign in with <code>/login</code>. Then use{" "}
        <code>/reload</code> here{why === "asked" ? "." : " and send your message again."}
      </p>
      <button type="button" className="button" onClick={() => openOnMachine(session.machine)}>
        Open a terminal
      </button>
    </div>
  );
}

function NoAnswer({ session }: { session: string }) {
  const [restarting, setRestarting] = useState(false);
  const restart = async () => {
    setRestarting(true);
    try {
      await window.hyperspanner.hostOp(session, "resume");
    } catch (e) {
      report(e);
    } finally {
      setRestarting(false);
    }
  };
  return (
    <div className="way-out" role="status">
      <p>Pi has not answered the stop for ten seconds. A restart ends what it does now, and keeps the conversation.</p>
      <button type="button" className="button" disabled={restarting} onClick={() => void restart()}>
        Restart pi
      </button>
    </div>
  );
}
