import { useState } from "react";
import type { ClientState, Session } from "../../shared/api.ts";
import { machineOf, report, sleeps, useApp, useChat } from "../store.ts";
import { Timeline } from "../timeline/Timeline.tsx";
import { Composer } from "./Composer.tsx";
import { InUse } from "./InUse.tsx";
import { Question } from "./Question.tsx";
import { Queue } from "./Queue.tsx";
import { RunLimit } from "./RunLimit.tsx";
import { SessionHeader } from "./SessionHeader.tsx";
import { SessionNote } from "./SessionNote.tsx";
import { SetupNote } from "./SetupNote.tsx";
import { StatusLine } from "./StatusLine.tsx";
import { OtherVersion, Stopped } from "./Stopped.tsx";
import { WayOut } from "./WayOut.tsx";
import { Widgets } from "./Widgets.tsx";

export function SessionView({ session }: { session: Session }) {
  const chat = useChat(session.id);
  const machine = useApp((s) => machineOf(s, session.machine));
  const asleep = sleeps(machine);
  const { running } = session;
  // While the machine sleeps, the person can still write, or answer what is on screen, which wakes it.
  const live = running || (chat.state !== null && (asleep ? session.open : !!session.opening));
  /** What the person does here keeps the machine awake. */
  const use = () => void window.hyperspanner.use(session.id);
  const error = chat.unreachable ? `The app cannot reach this session: ${chat.unreachable}` : chat.state?.error;
  // The conflict that the host checks again. Until it has an answer, it reports none.
  const [checking, setChecking] = useState<ClientState["conflict"]>(null);
  const conflict = chat.state?.conflict ?? checking;
  const [checked, setChecked] = useState(false);
  const check = async () => {
    if (checking) return;
    setChecking(conflict);
    try {
      await window.hyperspanner.hostOp(session.id, "resume");
    } catch (e) {
      report(e);
    } finally {
      setChecked(true);
      setChecking(null);
    }
  };
  return (
    <section className="chat" aria-label="Chat" onKeyDownCapture={use} onPointerDownCapture={use} onWheelCapture={use}>
      <SessionHeader session={session} />
      <SessionNote session={session.id} />
      <SetupNote session={session} />
      {running && chat.refused ? (
        <OtherVersion session={session} />
      ) : (
        <>
          <Timeline session={session} chat={chat} />
          {live ? (
            <>
              {error && running && (
                <p className="error chat-error" role="alert">
                  {error}
                </p>
              )}
              <Question session={session.id} />
              <Queue session={session.id} queue={chat.state?.queue} />
              {conflict ? (
                <InUse
                  session={session.id}
                  conflict={conflict}
                  checking={checking !== null}
                  checked={checked}
                  onCheck={() => void check()}
                />
              ) : (
                <>
                  <Widgets widgets={chat.state?.widgets} placement="aboveEditor" />
                  <RunLimit session={session.id} />
                  <WayOut session={session} />
                  <Composer session={session} />
                  <Widgets widgets={chat.state?.widgets} placement="belowEditor" />
                  <StatusLine session={session.id} />
                </>
              )}
            </>
          ) : (
            <Stopped session={session} machine={machine} />
          )}
        </>
      )}
    </section>
  );
}
