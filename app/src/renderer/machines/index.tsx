// The app's own panels with the person's machines, signed-in apps, projects, plugins and terminals. They are a plugin like any other, which imports
// from `hyperspanner` only (biome.json checks it). The dialogs that ask the person belong to the main process.

import {
  addMachine,
  Code,
  createMachine,
  type Hyperspanner,
  type JoinCommand,
  letReachOthers,
  listApps,
  listMachines,
  type Machine,
  newJoinCommand,
  removeApp,
  removeMachine,
  renameMachine,
  type SignedInApp,
  type SleepAfter,
  setSleepAfter,
  setUpSSH,
  sleepAfter,
  sshSetup,
  undoSSH,
  updateMachine,
} from "hyperspanner";
import { type FormEvent, useCallback, useEffect, useState } from "react";
import { time, useAgain } from "./again.ts";
import { Created, NewMachine, SleepSelect, stateOf } from "./created.tsx";
import { Plugins } from "./plugins.tsx";
import { Projects } from "./projects.tsx";
import { addTerminals } from "./terminals.tsx";

export default function machines(app: Hyperspanner): void {
  app.addPanel({ id: "machines", title: "Machines and apps", Panel: MachinesAndApps });
  app.addPanel({ id: "projects", title: "Projects", Panel: Projects });
  app.addPanel({ id: "plugins", title: "Plugins", Panel: Plugins });
  addTerminals(app);
}

/** The panel asks again this often, so that a machine that has joined shows soon. */
const AGAIN_MS = 2000;
const TOKEN_MS = 10 * 60_000;

type Offer = JoinCommand & { until: number };
/** The last command that the person got. It outlives the panel, which the app mounts only while it shows. */
let lastOffer: Offer | null = null;

type Lists = { machines: Machine[]; apps: SignedInApp[]; after: SleepAfter };

function MachinesAndApps() {
  const [lists, setLists] = useState<Lists | null>(null);
  const [unread, setUnread] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [offer, setOfferHere] = useState(lastOffer);
  const setOffer = useCallback((offer: Offer | null) => {
    lastOffer = offer;
    setOfferHere(offer);
  }, []);

  const read = useCallback(async () => {
    const offered = lastOffer;
    try {
      const [machines, apps, after] = await Promise.all([listMachines(), listApps(), sleepAfter()]);
      setLists({ machines, apps, after });
      setUnread(null);
      // The token was used, or has ended. A list from before the last command says nothing about it.
      if (offered && offered === lastOffer && !machines.some((m) => m.id === offered.machine && m.unusedToken))
        setOffer(null);
    } catch (e) {
      setUnread((e as Error).message);
    }
  }, [setOffer]);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let current = true;
    const again = async () => {
      await read();
      if (current) timer = setTimeout(again, AGAIN_MS);
    };
    void again();
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [read]);

  /** Runs what the person asked for. Returns false if it did not work. */
  const run = async (action: () => Promise<unknown>): Promise<boolean> => {
    setFailed(null);
    try {
      await action();
      await read();
      return true;
    } catch (e) {
      setFailed((e as Error).message);
      return false;
    }
  };
  const take = (command: JoinCommand | null) => {
    if (command) setOffer({ ...command, until: Date.now() + TOKEN_MS });
    return command !== null;
  };
  const add = async (name: string) => {
    let added = false;
    await run(async () => {
      added = take(await addMachine(name));
    });
    return added;
  };

  const { value: ssh, problem: sshUnread } = useAgain(sshSetup);
  const problem = failed ?? unread ?? sshUnread;
  return (
    <div className="machines">
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      {lists && (
        <>
          <h2>Machines</h2>
          {lists.machines.length === 0 && <p className="machines-quiet">You have not added a machine yet.</p>}
          <ul aria-label="Machines">
            {lists.machines.map((machine) => (
              <MachineRow
                key={machine.id}
                machine={machine}
                after={lists.after}
                sshHost={ssh?.on ? ssh.hosts[machine.id] : undefined}
                run={run}
                offer={offer?.machine === machine.id ? offer : null}
                onClose={() => setOffer(null)}
                onRename={(name) => run(() => renameMachine(machine.id, name))}
                onReachOthers={(allowed) => run(() => letReachOthers(machine.id, allowed))}
                onNewCommand={() => run(async () => take(await newJoinCommand(machine.id)))}
                onUpdate={() => run(() => updateMachine(machine.id))}
                onRemove={() => run(() => removeMachine(machine.id))}
              />
            ))}
          </ul>
          {lists.machines.some((m) => m.backend) && (
            <SleepSelect
              label="Machines go to sleep"
              value={lists.after}
              onChoose={(after) => after !== null && void run(() => setSleepAfter(after))}
            />
          )}
          <NewMachine
            onAdd={add}
            onCreate={async (name, size) => {
              let created = false;
              await run(async () => {
                created = await createMachine(name, size);
              });
              return created;
            }}
          />
          {ssh && (
            <>
              <h2>SSH</h2>
              <p className="machines-quiet">
                {ssh.on
                  ? "The programs on this computer that use SSH, such as your editor, reach each machine by the name that it has above."
                  : "Your editor and other programs on this computer can reach your machines over SSH, each by a name of its own."}
              </p>
              <div className="machines-buttons">
                <button type="button" onClick={() => void run(ssh.on ? undoSSH : setUpSSH)}>
                  {ssh.on ? "Undo the setup of SSH…" : "Set up SSH…"}
                </button>
              </div>
            </>
          )}
          <h2>Signed-in apps</h2>
          <ul aria-label="Signed-in apps">
            {lists.apps.map((app) => (
              <li key={app.id}>
                <div className="machines-name">{app.name}</div>
                <p className="machines-quiet">{app.self ? "This app" : `Last used ${time(app.used)}`}</p>
                <div className="machines-buttons">
                  <button type="button" onClick={() => void run(() => removeApp(app.id))}>
                    Remove…
                  </button>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}

type RowProps = {
  machine: Machine;
  after: SleepAfter;
  /** Its name for SSH, if that is set up. */
  sshHost: string | undefined;
  run(action: () => Promise<unknown>): Promise<boolean>;
  offer: Offer | null;
  onClose(): void;
  onRename(name: string): Promise<boolean>;
  onReachOthers(allowed: boolean): void;
  onNewCommand(): void;
  onUpdate(): void;
  onRemove(): void;
};

function MachineRow(props: RowProps) {
  const { machine, after, sshHost, run, offer, onClose, onRename, onReachOthers, onNewCommand, onUpdate, onRemove } =
    props;
  const [name, setName] = useState<string | null>(null);
  const rename = async (e: FormEvent) => {
    e.preventDefault();
    if (name?.trim() && (await onRename(name.trim()))) setName(null);
  };
  const updating = machine.update && !machine.update.error ? `Updating to version ${machine.update.version}` : null;
  return (
    <li>
      {name === null ? (
        <div className="machines-name">{machine.name}</div>
      ) : (
        <form onSubmit={rename}>
          <input
            aria-label="New name"
            value={name}
            maxLength={100}
            spellCheck={false}
            // biome-ignore lint/a11y/noAutofocus: the person has just asked for this field
            autoFocus
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => e.key === "Escape" && setName(null)}
          />
          <button type="submit" disabled={!name.trim()}>
            Save
          </button>
        </form>
      )}
      <p className="machines-quiet">{updating ?? stateOf(machine)}</p>
      {sshHost && (
        <p className="machines-quiet">
          <code>ssh {sshHost}</code>
        </p>
      )}
      {machine.update?.error && (
        <div className="machines-update">
          <p className="machines-warning">
            The runner could not update itself to version {machine.update.version} of your server, and goes on in its
            old version.
          </p>
          <Code code={machine.update.error} />
          <div className="machines-buttons">
            <button type="button" onClick={onUpdate}>
              Try again
            </button>
          </div>
        </div>
      )}
      {machine.sameKey && (
        <p className="machines-warning">
          The server refused a second computer with the key of this machine. It may be a clone. To use both, add the
          clone as a machine of its own.
        </p>
      )}
      {machine.backend && <Created machine={machine} after={after} run={run} />}
      <label className="machines-others">
        <input type="checkbox" checked={machine.reachesOthers} onChange={(e) => onReachOthers(e.target.checked)} />
        Its agents may manage my machines
      </label>
      <div className="machines-buttons">
        <button type="button" onClick={() => setName(name === null ? machine.name : null)}>
          {name === null ? "Rename" : "Cancel"}
        </button>
        {/* The server gives one that it creates its token itself. */}
        {machine.state !== "creating" && machine.state !== "joining" && machine.state !== "gone" && (
          <button type="button" onClick={onNewCommand}>
            New command…
          </button>
        )}
        {(!machine.backend || machine.state === "gone") && (
          <button type="button" onClick={onRemove}>
            Remove…
          </button>
        )}
      </div>
      {offer && <Command offer={offer} onClose={onClose} />}
    </li>
  );
}

function Command({ offer, onClose }: { offer: Offer; onClose(): void }) {
  return (
    <section className="machines-command" aria-label="Command for the machine">
      <p>Run this on the machine:</p>
      <Code code={offer.command} />
      <p className="machines-quiet">
        It installs the runner, or updates it, and joins the machine. It works once, and for ten minutes, until{" "}
        {new Date(offer.until).toLocaleTimeString(undefined, { timeStyle: "short" })}.
      </p>
      <button type="button" onClick={onClose}>
        Close
      </button>
    </section>
  );
}
