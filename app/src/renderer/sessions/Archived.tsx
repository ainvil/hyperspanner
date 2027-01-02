import { Dialog } from "@base-ui/react/dialog";
import { useEffect, useRef, useState } from "react";
import type { ArchivedSession, DeletedMachine, MachineStatus } from "../../shared/api.ts";
import { machineProblem } from "../ConnectionBar.tsx";
import { deleteArchivedSession, isReachable, machineOf, report, restoreSession, sleeps, useApp } from "../store.ts";
import { folderName, savedTime, sessionTitle, useMachineLabel, worktreeName } from "./names.ts";

/** The list of the archived sessions of all machines. The person can restore each, or delete it. */
export function Archived() {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger className="button quiet">Archived sessions</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="backdrop" />
        <Dialog.Popup className="dialog resume">
          <Dialog.Title className="dialog-title">Archived sessions</Dialog.Title>
          <ArchivedList onRestored={() => setOpen(false)} />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function ArchivedList({ onRestored }: { onRestored: () => void }) {
  const machines = useApp((s) => s.machines) ?? [];
  const [answers, readAgain] = useArchivedSessions(machines);
  const deleted = useDeletedMachines();
  const sessions = machines
    .flatMap((m) => answers[m.id]?.sessions ?? [])
    .concat(deleted.flatMap((m) => m.sessions))
    .sort((a, b) => Date.parse(b.archived) - Date.parse(a.archived));
  const connected = machines.filter((m) => m.connection.state === "connected");
  const reading = connected.some((m) => !answers[m.id]);
  const problems = machines.flatMap((m) => {
    if (sleeps(m) && answers[m.id]?.sessions.length)
      return [`“${m.name}” is asleep. It wakes up if you restore or delete one of its sessions.`];
    if (m.connection.state === "asleep") return [];
    if (m.connection.state !== "connected") return [machineProblem(m)];
    const error = answers[m.id]?.error;
    return error ? [`“${m.name}” did not list its archived sessions: ${error}`] : [];
  });
  const shown = useRef(true);
  useEffect(() => {
    shown.current = true;
    return () => {
      shown.current = false;
    };
  }, []);
  const restore = (session: ArchivedSession) =>
    restoreSession(session, () => {
      if (!shown.current) return false; // the person went on with something else
      onRestored();
      return true;
    });
  return (
    <>
      <ul className="archived-sessions" aria-label="Archived sessions">
        {sessions.map((session) => (
          <ArchivedRow
            key={session.id}
            session={session}
            deletedFrom={deleted.find((m) => m.id === session.machine)?.name}
            onRestore={() => void restore(session)}
            onDelete={() => void deleteArchivedSession(session).then(readAgain)}
          />
        ))}
      </ul>
      {problems.map((problem) => (
        <p key={problem} className="archived-problem">
          {problem}
        </p>
      ))}
      <p className="saved-status" role="status">
        {reading ? "Reading the archived sessions…" : !sessions.length && !problems.length && "No session is archived."}
      </p>
    </>
  );
}

/** `deletedFrom`: the name of the session's machine if that was deleted. Nobody can then restore the session. */
type RowProps = { session: ArchivedSession; deletedFrom?: string; onRestore: () => void; onDelete: () => void };

function ArchivedRow({ session, deletedFrom, onRestore, onDelete }: RowProps) {
  const machineLabel = useMachineLabel(session);
  const busy = useApp((s) => s.busy[session.id]);
  const reachable = useApp((s) => isReachable(machineOf(s, session.machine)));
  const note = useApp((s) => s.notes[session.id]);
  return (
    <li className="archived-session">
      <span className="saved-title">{sessionTitle(session)}</span>
      <span className="archived-buttons">
        {deletedFrom === undefined && (
          <>
            <button type="button" className="button small" disabled={!!busy || !reachable} onClick={onRestore}>
              {busy === "restoring" ? "Restoring…" : "Restore"}
            </button>
            <button type="button" className="button small danger" disabled={!!busy || !reachable} onClick={onDelete}>
              {busy === "deleting" ? "Deleting…" : "Delete"}
            </button>
          </>
        )}
      </span>
      <span className="saved-folder" title={session.folder}>
        {folderName(session.folder)}
        {deletedFrom === undefined ? machineLabel : ` on ${deletedFrom}, which was deleted`}
        {session.worktrees.map((w) => ` · ${worktreeName(w)}`)}
      </span>
      <span className="saved-time">{savedTime(Date.parse(session.archived))}</span>
      {note && (
        <p className="archived-note" data-level={note.level} role="alert">
          {note.text}
        </p>
      )}
    </li>
  );
}

type Answer = { sessions: ArchivedSession[]; error?: string };

function useDeletedMachines(): DeletedMachine[] {
  const [deleted, setDeleted] = useState<DeletedMachine[]>([]);
  const ids = useApp((s) => s.machines?.map((m) => m.id).join(" "));
  // biome-ignore lint/correctness/useExhaustiveDependencies(ids): the list is a new one once a machine is gone
  useEffect(() => {
    let current = true;
    window.hyperspanner.deletedMachines().then((machines) => current && setDeleted(machines), report);
    return () => {
      current = false;
    };
  }, [ids]);
  return deleted;
}

/**
 * The archived sessions of each machine that is connected or asleep, by its ID, and how to ask again. A machine that is
 * cut off keeps its last answer.
 */
function useArchivedSessions(machines: MachineStatus[]): [Record<string, Answer>, () => void] {
  const [answers, setAnswers] = useState<Record<string, Answer>>({});
  const there = machines
    .filter((m) => m.connection.state === "connected" || m.connection.state === "asleep")
    .map((m) => `${m.id}:${m.connection.state}`)
    .join(" ");
  // Archiving and restoring, here or in another app, change which sessions are in the list. Deleting an archived one does not.
  const listed = useApp((s) => s.sessions?.map((x) => x.id).join(" "));
  const [asked, setAsked] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies(listed): see above
  // biome-ignore lint/correctness/useExhaustiveDependencies(asked): it only makes this ask again
  useEffect(() => {
    let current = true;
    const answer = (machine: string, answer: Answer) => {
      if (current) setAnswers((before) => ({ ...before, [machine]: answer }));
    };
    for (const machine of there.split(" ").flatMap((m) => m.split(":")[0] || []))
      window.hyperspanner.archivedSessions(machine).then(
        (sessions) => answer(machine, { sessions }),
        (e: Error) => answer(machine, { sessions: [], error: e.message }),
      );
    return () => {
      current = false;
    };
  }, [there, listed, asked]);
  return [answers, () => setAsked((n) => n + 1)];
}
