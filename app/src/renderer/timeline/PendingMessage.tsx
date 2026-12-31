import type { Message } from "../../shared/api.ts";
import { report, useApp } from "../store.ts";

/** What the person reads about the message. `running`: its session's host runs. */
function stateText(message: Message, connected: boolean, running: boolean): string {
  switch (message.state) {
    case "failed":
      return `Not sent: ${message.error}`;
    case "unknown":
      return "The session ended before it confirmed this message, so it may not have arrived.";
    case "waiting":
      if (!connected) return "The app sends this once it is connected.";
      return running ? "Sending" : "The app sends this once the session is open.";
  }
}

/** A message that the chat host has not answered, or has refused. */
export function PendingMessage({ message, running }: { message: Message; running: boolean }) {
  const connected = useApp((s) => s.connection.state === "connected");
  const sending = message.state === "waiting" && connected && running;
  return (
    <article className="item" data-kind="pending" data-state={message.state}>
      <p className="text user-text">{message.text}</p>
      <div className="pending-state" role="status">
        <span>{stateText(message, connected, running)}</span>
        {message.state !== "waiting" && (
          <button
            type="button"
            className="button"
            onClick={() => window.hyperspanner.sendAgain(message.id).catch(report)}
          >
            Send again
          </button>
        )}
        {!sending && (
          <button
            type="button"
            className="button"
            onClick={() => window.hyperspanner.discard(message.id).catch(report)}
          >
            Discard
          </button>
        )}
      </div>
    </article>
  );
}
