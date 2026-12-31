import type { Session } from "../../shared/api.ts";
import { useChat } from "../store.ts";
import { Timeline } from "../timeline/Timeline.tsx";
import { Composer } from "./Composer.tsx";
import { Queue } from "./Queue.tsx";
import { SessionHeader } from "./SessionHeader.tsx";
import { OtherVersion, Stopped } from "./Stopped.tsx";

export function SessionView({ session }: { session: Session }) {
  const chat = useChat(session.id);
  const error = chat.unreachable ? `The app cannot reach this session: ${chat.unreachable}` : chat.state?.error;
  return (
    <section className="chat" aria-label="Chat">
      <SessionHeader session={session} />
      {session.running && chat.refused ? (
        <OtherVersion session={session} />
      ) : (
        <>
          <Timeline session={session} chat={chat} />
          {session.running ? (
            <>
              {error && (
                <p className="error chat-error" role="alert">
                  {error}
                </p>
              )}
              <Queue session={session.id} queue={chat.state?.queue} />
              <Composer session={session} />
            </>
          ) : (
            <Stopped session={session} />
          )}
        </>
      )}
    </section>
  );
}
