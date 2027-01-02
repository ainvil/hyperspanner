import { MAX_RUNS_WITHOUT_PERSON } from "../../../../host/src/sender.ts";
import { useChat } from "../store.ts";

/** Above the text box, while the chat host refuses the messages of other sessions and plugins (host/docs/protocol.md). */
export function RunLimit({ session }: { session: string }) {
  const { state } = useChat(session);
  if (!state?.refusesSessions) return null;
  return (
    <p className="run-limit" role="status">
      Pi had {MAX_RUNS_WITHOUT_PERSON} runs in a row here without a message from you. At this limit, the session takes
      no messages from other sessions and plugins. It takes them again once you write a message.
    </p>
  );
}
