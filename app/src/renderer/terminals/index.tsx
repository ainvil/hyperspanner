// The app's own panel with the terminals. It is a plugin like any other, which imports from `hyperspanner` only (biome.json
// checks it).

import {
  closeTerminal,
  type Hyperspanner,
  type MachineStatus,
  openTerminal,
  type Terminal,
  type TerminalPlace,
  TerminalView,
  useMachines,
  useProjects,
  useSession,
  useTerminals,
} from "hyperspanner";
import { type KeyboardEvent, useSyncExternalStore } from "react";

export default function terminals(app: Hyperspanner): void {
  app.addPanel({ id: "terminal", title: "Terminal", Panel: Terminals });
}

/** A terminal, and where to open another one like it. */
type Chosen = { id: string; machine: string; place: TerminalPlace };

type State = {
  /** The terminal that shows. The app keeps it for its next start. */
  chosen: Chosen | null;
  /** The person looks for a place for another terminal. */
  choosing: boolean;
  /** The ID of the machine on which a terminal is about to open, which can first have to wake up. */
  opening: string | null;
  /** The ID of the terminal that the person has just opened. */
  opened: string | null;
  error: string;
};

const KEPT = "terminal";

function kept(): Chosen | null {
  try {
    return JSON.parse(localStorage.getItem(KEPT) ?? "null");
  } catch {
    return null;
  }
}

/** It outlives the panel, which the app mounts only while it shows. */
let state: State = { chosen: kept(), choosing: false, opening: null, opened: null, error: "" };
const listeners = new Set<() => void>();

function set(patch: Partial<State>): void {
  state = { ...state, ...patch };
  if (patch.chosen) localStorage.setItem(KEPT, JSON.stringify(patch.chosen));
  for (const listener of listeners) listener();
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

async function open(machine: string, place: TerminalPlace): Promise<void> {
  if (state.opening) return;
  set({ opening: machine, choosing: false, error: "" });
  try {
    const id = await openTerminal(place);
    set({ chosen: { id, machine, place }, opening: null, opened: id });
  } catch (e) {
    set({ opening: null, error: `The terminal did not open: ${(e as Error).message}` });
  }
}

const chosenOf = ({ id, machine, folder, session }: Terminal): Chosen => ({
  ...{ id, machine },
  place: session ? { session } : { machine, folder },
});

const isAsleep = (machine: MachineStatus | undefined) =>
  machine?.connection.state === "asleep" || machine?.connection.state === "waking";

/** Why the terminal does not go on now, or empty. */
function problemOf({ id, name, connection }: MachineStatus, opening: string | null): string {
  switch (connection.state) {
    case "connected":
      return "";
    case "connecting":
      return connection.error ? `No connection to “${name}”. Trying again.` : `Connecting to “${name}”.`;
    case "updating":
      return `“${name}” is updating its runner. Its terminals go on.`;
    case "asleep":
      if (opening === id) return `“${name}” is about to wake up.`;
      return `“${name}” is asleep, which has ended this terminal. Type to open a new one in the same place.`;
    case "waking":
      return `“${name}” is waking up. This can take a few minutes.`;
    case "wrong-version":
      return `The runner on “${name}” has another version than the app.`;
  }
}

function Terminals() {
  const { chosen, choosing, opening, opened, error } = useSyncExternalStore(subscribe, () => state);
  const machines = useMachines();
  const running = useTerminals();
  const all = (machines ?? []).flatMap(({ id }) => running[id] ?? []);

  // The chosen one shows until the app knows that it has ended. If its machine sleeps, the person can still read it.
  const isThere = ({ id, machine }: Chosen) => {
    if (all.some((t) => t.id === id) || !machines) return true;
    const on = machines.find((m) => m.id === machine);
    return on !== undefined && (!running[machine] || isAsleep(on) || opening === machine);
  };
  const last = all.at(-1);
  const shown = chosen && isThere(chosen) ? chosen : last ? chosenOf(last) : null;
  const machine = machines?.find((m) => m.id === shown?.machine);
  const problem = machine ? problemOf(machine, opening) : "";
  const waits = opening && machines?.find((m) => m.id === opening);
  const isListed = all.some((t) => t.id === shown?.id);

  const label = ({ machine, folder, created }: Terminal) => {
    const name = folder.split("/").findLast(Boolean) ?? folder;
    const on = machines && machines.length > 1 ? ` on ${machines.find((m) => m.id === machine)?.name}` : "";
    return `${name}${on}, ${new Date(created).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}`;
  };

  /** A key in a terminal that has ended with its machine's sleep. The new shell does not get it. */
  const onKey = (e: KeyboardEvent) => {
    const types = (e.key.length === 1 || e.key === "Enter") && !e.ctrlKey && !e.metaKey && !e.altKey;
    if (shown && types && !isListed && isAsleep(machine)) void open(shown.machine, shown.place);
  };

  return (
    <div className="terminals">
      {shown && (
        <div className="terminals-head">
          <select
            aria-label="Terminal"
            value={shown.id}
            onChange={(e) => {
              const terminal = all.find((t) => t.id === e.target.value);
              if (terminal) set({ chosen: chosenOf(terminal), choosing: false, error: "" });
            }}
          >
            {!isListed && <option value={shown.id}>{isAsleep(machine) ? "Ended" : "…"}</option>}
            {all.map((t) => (
              <option key={t.id} value={t.id}>
                {label(t)}
              </option>
            ))}
          </select>
          <button type="button" aria-expanded={choosing} onClick={() => set({ choosing: !choosing })}>
            New
          </button>
          <button
            type="button"
            disabled={!isListed || problem !== ""}
            title="Ends the terminal and all that runs in it"
            onClick={() => closeTerminal(shown.id).catch((e: Error) => set({ error: e.message }))}
          >
            Close
          </button>
        </div>
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {problem ? (
        <p className="terminals-problem" role="status">
          {problem}
        </p>
      ) : (
        waits && (
          <p className="terminals-quiet" role="status">
            {isAsleep(waits)
              ? `The terminal opens once “${waits.name}” is awake. This can take a few minutes.`
              : `Opening a terminal on “${waits.name}”.`}
          </p>
        )
      )}
      {(choosing || !shown) && <Places />}
      {shown && (
        <div className="terminals-screen" onKeyDownCapture={onKey}>
          <TerminalView key={shown.id} terminal={shown.id} focus={shown.id === opened} />
        </div>
      )}
    </div>
  );
}

/** Where the person can open a terminal. */
function Places() {
  const session = useSession();
  const projects = useProjects();
  const machines = useMachines() ?? [];
  const nameOf = (machine: string) => machines.find(({ id }) => id === machine)?.name;
  const opens = (machine: string, place: TerminalPlace) => () => void open(machine, place);
  return (
    <section aria-label="New terminal" className="terminals-places">
      {session && (
        <>
          <h3>In this session</h3>
          <button type="button" onClick={opens(session.machine, { session: session.id })}>
            {session.title ?? "New session"}
          </button>
        </>
      )}
      {projects.some((p) => p.machine && nameOf(p.machine)) && <h3>In a project</h3>}
      {projects.map(({ name, machine }) => {
        const on = machine && nameOf(machine);
        if (!on) return null;
        return (
          <button type="button" key={name} onClick={opens(machine, { machine, folder: `~/projects/${name}` })}>
            {name} on {on}
          </button>
        );
      })}
      <h3>On a machine</h3>
      {machines.length === 0 && <p className="terminals-quiet">You have no machine yet.</p>}
      {machines.map(({ id, name }) => (
        <button type="button" key={id} onClick={opens(id, { machine: id, folder: "~" })}>
          {name}
        </button>
      ))}
    </section>
  );
}
