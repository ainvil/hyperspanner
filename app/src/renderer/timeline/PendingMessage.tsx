import type { Message, Session } from "../../shared/api.ts";
import { attachmentUrl, pictureUrl } from "../../shared/pictures.ts";
import { isConnected, machineOf, report, sleeps, useApp } from "../store.ts";

/** What the person reads about the message. `running`: its session's host runs. */
function stateText(message: Message, connected: boolean, asleep: boolean, running: boolean): string {
  switch (message.state) {
    case "failed":
      return `Not sent: ${message.error}`;
    case "unknown":
      return "The session ended before it confirmed this message, so it may not have arrived.";
    case "waiting":
      if (asleep) return "The app sends this once the machine is awake.";
      if (!connected) return "The app sends this once it is connected.";
      return running ? "Sending" : "The app sends this once the session is open.";
  }
}

/** A message that the chat host has not answered, or has refused. */
export function PendingMessage({ message, session }: { message: Message; session: Session }) {
  const connected = useApp((s) => isConnected(s, session.machine));
  const asleep = useApp((s) => sleeps(machineOf(s, session.machine)));
  const { running } = session;
  const sending = message.state === "waiting" && connected && running;
  return (
    <article className="item" data-kind="pending" data-state={message.state}>
      {message.text && <p className="text user-text">{message.text}</p>}
      {message.pictures && (
        <div className="pictures">
          {message.pictures.map((p) => {
            const url = "file" in p ? pictureUrl({ file: p.file }) : attachmentUrl(message.session, p.path);
            return <img key={url} className="picture-small" src={url} alt="Attachment" />;
          })}
        </div>
      )}
      <div className="pending-state" role="status">
        <span>{stateText(message, connected, asleep, running)}</span>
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
