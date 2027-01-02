// The app's own panel with the person's mods, which the server holds.

import {
  Code,
  linkMod,
  listMachines,
  type Machine,
  type Mod,
  moveMod,
  removeMod,
  unlinkMod,
  useMods,
} from "hyperspanner";
import { type FormEvent, useEffect, useState } from "react";

/** The panel reads the machines again this often, so that their names and connections are right. */
const AGAIN_MS = 2000;

export function Mods() {
  const mods = useMods();
  const [machines, setMachines] = useState<Machine[] | null>(null);
  const [unread, setUnread] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let current = true;
    const read = async () => {
      try {
        setMachines(await listMachines());
        setUnread(null);
      } catch (e) {
        setUnread((e as Error).message);
      }
      if (current) timer = setTimeout(read, AGAIN_MS);
    };
    void read();
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, []);

  /** Runs what the person asked for. Returns false after an error or a no. */
  const run = async (action: () => Promise<boolean>): Promise<boolean> => {
    setFailed(null);
    try {
      return await action();
    } catch (e) {
      setFailed((e as Error).message);
      return false;
    }
  };

  const problem = failed ?? unread;
  return (
    <div className="machines">
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      {mods && (
        <>
          <h2>Mods</h2>
          {mods.length === 0 && (
            <p className="machines-quiet">
              You have no mods. Link the folder of each mod below, also if it is in{" "}
              <code>~/.config/hyperspanner/mods</code>: the app does not look there by itself any more.
            </p>
          )}
          <ul aria-label="Mods">
            {mods.map((mod) => (
              <ModRow
                key={mod.id}
                mod={mod}
                machines={machines}
                onLink={(machine, folder) => run(() => moveMod(mod.id, machine, folder))}
                onUnlink={() => void run(() => unlinkMod(mod.id))}
                onRemove={() => void run(() => removeMod(mod.id))}
              />
            ))}
          </ul>
          <h2>Link a mod’s folder</h2>
          <LinkForm machines={machines ?? []} onLink={(...to) => run(() => linkMod(...to))} />
        </>
      )}
    </div>
  );
}

const time = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

type RowProps = {
  mod: Mod;
  /** Null until the app has read them. */
  machines: Machine[] | null;
  onLink(machine: string, folder: string): Promise<boolean>;
  onUnlink(): void;
  onRemove(): void;
};

function ModRow({ mod, machines, onLink, onUnlink, onRemove }: RowProps) {
  const [moving, setMoving] = useState(false);
  const machine = machines?.find((m) => m.id === mod.machine)?.name ?? "a machine that is not in the list";
  return (
    <li>
      <div className="machines-name">{mod.name}</div>
      <p className="mods-folder">
        {mod.folder}
        {machines && ` on ${machine}`}
      </p>
      <p className="machines-quiet">
        {mod.linked ? "Linked" : "Not linked"}. {mod.changed ? `Last change: ${time(mod.changed)}` : "No build yet"}
      </p>
      {mod.error && <Code code={mod.error} />}
      {moving && (
        <LinkForm
          machines={machines ?? []}
          from={mod}
          onLink={async (...to) => {
            const linked = await onLink(...to);
            if (linked) setMoving(false);
            return linked;
          }}
        />
      )}
      <div className="machines-buttons">
        <button type="button" onClick={() => setMoving(!moving)}>
          {moving ? "Cancel" : mod.linked ? "Change the folder" : "Link again"}
        </button>
        {mod.linked && (
          <button type="button" onClick={onUnlink}>
            End the link…
          </button>
        )}
        <button type="button" onClick={onRemove}>
          Remove…
        </button>
      </div>
    </li>
  );
}

type LinkFormProps = {
  machines: Machine[];
  /** The form starts with this mod's folder. */
  from?: Mod;
  onLink(machine: string, folder: string): Promise<boolean>;
};

function LinkForm({ machines, from, onLink }: LinkFormProps) {
  const [chosen, setChosen] = useState(from?.machine);
  const [folder, setFolder] = useState(from?.folder ?? "");
  const machine = machines.find((m) => m.id === chosen) ?? machines.find((m) => m.connected) ?? machines[0];
  const link = async (e: FormEvent) => {
    e.preventDefault();
    if (machine && folder.trim() && (await onLink(machine.id, folder.trim()))) setFolder("");
  };
  return (
    <form className="mods-link" onSubmit={link}>
      <select aria-label="Machine" value={machine?.id} onChange={(e) => setChosen(e.target.value)}>
        {machines.map((m) => (
          <option key={m.id} value={m.id}>
            {m.connected ? m.name : `${m.name} (not connected)`}
          </option>
        ))}
      </select>
      <input
        aria-label="Folder of the mod"
        placeholder="~/mods/clock"
        value={folder}
        maxLength={1000}
        spellCheck={false}
        onChange={(e) => setFolder(e.target.value)}
      />
      <button type="submit" disabled={!machine || !folder.trim()}>
        Link…
      </button>
    </form>
  );
}
