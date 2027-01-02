import type { MachineStatus } from "../../shared/api.ts";
import { showOwnPanel } from "../panel/layout.ts";
import { machineOnScreen, showMachine, useApp } from "../store.ts";
import { useFollowMachines, useMachine, useMachinesProblem } from "./details.ts";
import { MachineMark, WarningMark } from "./Marks.tsx";
import { standingOf, warningsOf } from "./standing.ts";

/** Below the sessions: each machine with its state, and what it needs from the person. */
export function Machines() {
  useFollowMachines();
  const machines = useApp((s) => s.machines);
  const shown = useApp(machineOnScreen);
  const problem = useMachinesProblem();
  const online = useApp((s) => s.connection.state === "connected");
  if (!machines) return null;
  return (
    <section className="machine-list" aria-label="Machines">
      <div className="machine-list-head">
        <h2 className="session-group">Machines</h2>
        <button
          type="button"
          className="button quiet small"
          aria-label="Add a machine"
          title="Add a machine"
          onClick={() => showOwnPanel("machines")}
        >
          +
        </button>
      </div>
      {/* Most warnings come from that list, so without it, a machine can look better than it is. */}
      {problem && online && <p className="machine-list-problem">The app cannot read what they need: {problem}</p>}
      {machines.length > 0 && (
        <ul aria-label="Machines">
          {machines.map((machine) => (
            <MachineRow key={machine.id} status={machine} shown={machine.id === shown?.id} />
          ))}
        </ul>
      )}
    </section>
  );
}

function MachineRow({ status, shown }: { status: MachineStatus; shown: boolean }) {
  const machine = useMachine(status.id);
  const projects = useApp((s) => s.projects);
  // Without the server, the app knows nothing new of any machine, and says so once above the chat.
  const online = useApp((s) => s.connection.state === "connected");
  const { mark, words } = online ? standingOf(status, machine) : ({ mark: "off", words: "" } as const);
  const [warning, ...more] = warningsOf(status, machine, projects);
  return (
    <li>
      <button
        type="button"
        className="machine-row"
        aria-current={shown || undefined}
        title={[status.name, words, warning, ...more].filter(Boolean).join("\n")}
        onClick={() => showMachine(status.id)}
      >
        <MachineMark mark={mark} />
        <span className="machine-row-name">{status.name}</span>
        {/* Most machines are connected, so only the others say how they are. */}
        <span className={mark === "on" ? "hidden-text" : "machine-row-words"}>{words}</span>
        {warning && (
          <span className="machine-row-warning">
            <WarningMark />
            <span>
              {warning}
              {more.length > 0 && `, and ${more.length} more`}
            </span>
          </span>
        )}
      </button>
    </li>
  );
}
