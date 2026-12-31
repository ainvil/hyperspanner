import type { ClientState } from "../../shared/api.ts";

/** The messages that wait until pi takes them. */
export function Queue({ queue }: { queue: ClientState["queue"] | undefined }) {
  const texts = queue ? [...queue.steering, ...queue.followUp] : [];
  if (!texts.length) return null;
  return (
    <ul className="queue" aria-label="Queued messages">
      {texts.map((text, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the queue can hold the same text twice
        <li key={i}>{text}</li>
      ))}
    </ul>
  );
}
