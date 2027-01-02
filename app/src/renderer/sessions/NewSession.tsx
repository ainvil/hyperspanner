import { Autocomplete } from "@base-ui/react/autocomplete";
import { Dialog } from "@base-ui/react/dialog";
import { useEffect, useRef, useState } from "react";
import { machineProblem } from "../ConnectionBar.tsx";
import { isReachable, report, sleeps, startSession, useApp } from "../store.ts";
import { MachineSelect, useChosenMachine } from "./MachineSelect.tsx";

export function NewSession() {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger className="button new-session">New session</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="backdrop" />
        <Dialog.Popup className="dialog">
          <Dialog.Title className="dialog-title">New session</Dialog.Title>
          <FolderForm onStarted={() => setOpen(false)} />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function FolderForm({ onStarted }: { onStarted: () => void }) {
  const sessions = useApp((s) => s.sessions);
  const [machine, setMachine] = useChosenMachine();
  const there = sessions?.filter((s) => s.machine === machine?.id) ?? [];
  const folders = [...new Set(there.toReversed().map((s) => s.folder))];
  const [typed, setTyped] = useState<string | null>(null);
  const folder = typed ?? folders[0] ?? "~/";
  const matches = folders.filter((f) => f !== folder && f.toLowerCase().includes(folder.toLowerCase()));
  const [suggesting, setSuggesting] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const reachable = isReachable(machine);
  /** Counts up with each start, and once the person goes on with another machine or without the dialog. */
  const attempt = useRef(0);
  useEffect(
    () => () => {
      attempt.current++;
    },
    [],
  );
  const choose = (machine: string) => {
    setMachine(machine);
    attempt.current++;
    setStarting(false);
    setError(null);
  };

  const start = async (e: React.FormEvent) => {
    e.preventDefault();
    if (starting || !machine || !reachable) return;
    setStarting(true);
    setError(null);
    const mine = ++attempt.current;
    const wanted = () => attempt.current === mine;
    try {
      await startSession(folder.trim(), machine.id, undefined, wanted);
      if (wanted()) onStarted();
    } catch (e) {
      if (!wanted()) return report(e);
      setError((e as Error).message);
      setStarting(false);
    }
  };

  return (
    <form onSubmit={start}>
      <MachineSelect machine={machine} onChoose={choose} />
      <Autocomplete.Root
        items={folders}
        filteredItems={matches}
        value={folder}
        onValueChange={setTyped}
        open={suggesting && matches.length > 0}
        onOpenChange={setSuggesting}
        openOnInputClick
      >
        <label htmlFor="folder">Folder on the machine</label>
        <Autocomplete.Input id="folder" className="input" spellCheck={false} autoFocus />
        <Autocomplete.Portal>
          <Autocomplete.Positioner className="suggestions-at" sideOffset={4}>
            <Autocomplete.Popup className="popup suggestions">
              <Autocomplete.List>
                {(item: string) => (
                  <Autocomplete.Item key={item} value={item} className="popup-item">
                    {item}
                  </Autocomplete.Item>
                )}
              </Autocomplete.List>
            </Autocomplete.Popup>
          </Autocomplete.Positioner>
        </Autocomplete.Portal>
      </Autocomplete.Root>
      {machine && sleeps(machine) && (
        <p className="machine-sleeps" role="status">
          {machine.connection.state === "waking"
            ? machineProblem(machine)
            : `“${machine.name}” is asleep. It wakes up for the session.`}
        </p>
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      <div className="dialog-buttons">
        <Dialog.Close className="button">Cancel</Dialog.Close>
        <button type="submit" className="button primary" disabled={starting || !reachable || !folder.trim()}>
          {starting ? "Starting…" : "Start"}
        </button>
      </div>
    </form>
  );
}
