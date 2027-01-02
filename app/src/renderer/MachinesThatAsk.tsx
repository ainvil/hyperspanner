import { useState } from "react";
import type { MachineStatus } from "../shared/api.ts";
import { useApp } from "./store.ts";

/** The machines whose deletion waits for the person, also while the panel with the machines is closed. */
export function MachinesThatAsk() {
  const machines = useApp((s) => s.machines);
  return machines?.filter((m) => m.asks).map((m) => <MachineThatAsks key={m.id} machine={m} />);
}

function MachineThatAsks({ machine: { id, name } }: { machine: MachineStatus }) {
  const [problem, setProblem] = useState("");
  const run = (action: Promise<unknown>) => {
    setProblem("");
    action.catch((e: Error) => setProblem(e.message));
  };
  return (
    <div className="app-update">
      <div className="app-update-head">
        <p role="status">
          Delete the machine “{name}”? It stays until you say yes. {problem}
        </p>
        {/* A dialog of the system says who asks and what would be lost. */}
        <button type="button" className="button quiet" onClick={() => run(window.hyperspanner.deleteMachine(id))}>
          Answer…
        </button>
        <button type="button" className="button quiet" onClick={() => run(window.hyperspanner.keepMachine(id))}>
          Keep it
        </button>
      </div>
    </div>
  );
}
