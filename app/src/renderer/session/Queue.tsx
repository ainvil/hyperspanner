import type { ClientState } from "../../shared/api.ts";
import { report } from "../store.ts";

type Queue = ClientState["queue"];
type Row = {
  id: string | null;
  lane: string;
  text: string;
  from: string | null;
  images: number;
  removable: boolean;
  /** The person can take it into the text box: only a message of their own. */
  editable: boolean;
};

/** The messages that wait until pi takes them, in the order in which it does. */
export function queueRows(queue: Queue | undefined): Row[] {
  if (!queue) return [];
  const { steering, steeringIds, steeringFrom, steeringImages, steeringRemovable } = queue;
  const { followUp, followUpIds, followUpFrom, followUpImages, followUpRemovable } = queue;
  const row = (lane: string, ids?: (string | null)[], from?: (string | null)[], images?: number[], can?: boolean[]) => {
    return (text: string, i: number): Row => ({
      id: ids?.[i] ?? null,
      lane,
      text,
      from: from?.[i] ?? null,
      images: images?.[i] ?? 0,
      removable: can?.[i] ?? false,
      editable: !!can?.[i] && !from?.[i],
    });
  };
  return [
    ...steering.map(row("Next step", steeringIds, steeringFrom, steeringImages, steeringRemovable)),
    ...followUp.map(row("After the run", followUpIds, followUpFrom, followUpImages, followUpRemovable)),
  ];
}

/** Takes the message out of the queue and into the text box, or away. */
export function takeBack(session: string, message: string, how: "queue_edit" | "queue_remove"): void {
  window.hyperspanner.hostOp(session, how, { message }).catch(report);
}

export function Queue({ session, queue }: { session: string; queue: Queue | undefined }) {
  const rows = queueRows(queue);
  if (!rows.length) return null;
  return (
    <ul className="queue" aria-label="Queued messages">
      {rows.map(({ id, lane, text, from, images, removable, editable }, i) => (
        <li key={id ?? i}>
          <span className="queue-lane">{lane}</span>
          <span className="queue-text">
            {from && `From ${from}: `}
            {text}
            {images > 0 && <span className="queue-images"> {images === 1 ? "1 picture" : `${images} pictures`}</span>}
          </span>
          {id && removable && (
            <>
              {editable && (
                <button
                  type="button"
                  className="button quiet small"
                  onClick={() => takeBack(session, id, "queue_edit")}
                >
                  Edit
                </button>
              )}
              <button
                type="button"
                className="button quiet small"
                aria-label="Remove"
                title="Remove"
                onClick={() => takeBack(session, id, "queue_remove")}
              >
                ×
              </button>
            </>
          )}
        </li>
      ))}
    </ul>
  );
}
