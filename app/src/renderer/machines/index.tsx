// The app's own sections on the page of a machine, and its panels with what belongs to no single machine, the projects, the
// plugins and the terminals. They are a plugin like any other, which imports from `hyperspanner` only (biome.json checks it).
// The dialogs that ask the person belong to the main process.

import {
  addMachine,
  createMachine,
  type Hyperspanner,
  listApps,
  listMachines,
  type MachineSize,
  removeApp,
  setSleepAfter,
  setUpSSH,
  showMachine,
  sleepAfter,
  sshSetup,
  undoSSH,
} from "hyperspanner";
import { time, useAgain } from "./again.ts";
import { NewMachine, SleepSelect } from "./created.tsx";
import { offerCommand } from "./offer.ts";
import { addMachineSections } from "./page.tsx";
import { Plugins } from "./plugins.tsx";
import { addProjects } from "./projects.tsx";
import { useRun } from "./run.ts";
import { addTerminals } from "./terminals.tsx";

export default function machines(app: Hyperspanner): void {
  addMachineSections(app);
  app.addPanel({ id: "machines", title: "Machines and apps", Panel: MachinesAndApps });
  addProjects(app);
  app.addPanel({ id: "plugins", title: "Plugins", Panel: Plugins });
  addTerminals(app);
}

const readLists = async () => {
  const [machines, apps, after] = await Promise.all([listMachines(), listApps(), sleepAfter()]);
  return { machines, apps, after };
};

/** Adds a machine that exists, and shows its page, which has the command for it. Returns false after a no. */
async function add(name: string): Promise<boolean> {
  const command = await addMachine(name);
  if (!command) return false;
  offerCommand(command);
  showMachine(command.machine);
  return true;
}

/** Has the server create a machine, and shows its page, which has each step. Returns false after a no. */
async function create(name: string, size: MachineSize): Promise<boolean> {
  const before = (await listMachines()).map(({ id }) => id);
  if (!(await createMachine(name, size))) return false;
  const created = (await listMachines()).find((m) => m.name === name && !before.includes(m.id));
  if (created) showMachine(created.id);
  return true;
}

function MachinesAndApps() {
  const { value: lists, problem: unread, readAgain } = useAgain(readLists);
  const { value: ssh, problem: sshUnread, readAgain: readSSH } = useAgain(sshSetup);
  const { failed, run } = useRun();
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
          <h2>New machine</h2>
          {lists.machines.length === 0 && <p className="machines-quiet">You have not added a machine yet.</p>}
          <NewMachine onAdd={(name) => run(() => add(name))} onCreate={(name, size) => run(() => create(name, size))} />
          {lists.machines.some((m) => m.backend) && (
            <>
              <h2>All machines</h2>
              <SleepSelect
                label="Machines go to sleep"
                value={lists.after}
                onChoose={(after) => after !== null && void run(() => setSleepAfter(after)).then(readAgain)}
              />
            </>
          )}
          {ssh && (
            <>
              <h2>SSH</h2>
              <p className="machines-quiet">
                {ssh.on
                  ? "The programs on this computer that use SSH, such as your editor, reach each machine by the name on its page."
                  : "Your editor and other programs on this computer can reach your machines over SSH, each by a name of its own."}
              </p>
              <div className="machines-buttons">
                <button type="button" onClick={() => void run(ssh.on ? undoSSH : setUpSSH).then(readSSH)}>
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
                  <button type="button" onClick={() => void run(() => removeApp(app.id)).then(readAgain)}>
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
