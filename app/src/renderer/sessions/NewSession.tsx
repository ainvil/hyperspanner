import { Autocomplete } from "@base-ui/react/autocomplete";
import { Dialog } from "@base-ui/react/dialog";
import { useEffect, useRef, useState } from "react";
import { select, useApp } from "../store.ts";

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
  const folders = [...new Set(sessions?.toReversed().map((s) => s.folder))];
  const [folder, setFolder] = useState(folders[0] ?? "~/");
  const matches = folders.filter((f) => f !== folder && f.toLowerCase().includes(folder.toLowerCase()));
  const [suggesting, setSuggesting] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const connected = useApp((s) => s.connection.state === "connected");
  const shown = useRef(true);
  useEffect(() => {
    shown.current = true;
    return () => {
      shown.current = false;
    };
  }, []);

  const start = async (e: React.FormEvent) => {
    e.preventDefault();
    if (starting || !connected) return;
    setStarting(true);
    setError(null);
    // With an ID of the app's own, a start that goes out twice makes one session.
    const id = crypto.randomUUID();
    try {
      await window.hyperspanner.sessionOp("start", id, folder.trim());
      if (!shown.current) return; // the person went on with something else
      select(id);
      onStarted();
    } catch (e) {
      setError((e as Error).message);
      setStarting(false);
    }
  };

  return (
    <form onSubmit={start}>
      <Autocomplete.Root
        items={folders}
        filteredItems={matches}
        value={folder}
        onValueChange={setFolder}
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
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      <div className="dialog-buttons">
        <Dialog.Close className="button">Cancel</Dialog.Close>
        <button type="submit" className="button primary" disabled={starting || !connected || !folder.trim()}>
          {starting ? "Starting…" : "Start"}
        </button>
      </div>
    </form>
  );
}
