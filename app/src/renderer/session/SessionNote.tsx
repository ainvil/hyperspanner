import { setNote, useApp } from "../store.ts";

/** Below the header: what the person has to know since the last operation on the session, such as the output of a script that failed. */
export function SessionNote({ session }: { session: string }) {
  const note = useApp((s) => s.notes[session]);
  if (!note) return null;
  return (
    <div className="session-note" data-level={note.level} role="alert">
      <p className="session-note-text">{note.text}</p>
      <button type="button" className="button small" onClick={() => setNote(session)}>
        Dismiss
      </button>
    </div>
  );
}
