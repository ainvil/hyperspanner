import { useState } from "react";
import type { MachineStatus } from "../../shared/api.ts";
import { useApp, usualMachine } from "../store.ts";

/** The machine that the person has chosen in a dialog, which begins with the one used last. */
export function useChosenMachine(): [MachineStatus | undefined, (machine: string) => void] {
  const [chosen, setChosen] = useState(() => usualMachine()?.id);
  const machines = useApp((s) => s.machines);
  return [machines?.find((m) => m.id === chosen) ?? machines?.[0], setChosen];
}

const NOTES: Partial<Record<MachineStatus["connection"]["state"], string>> = {
  connected: "",
  asleep: " (asleep)",
  waking: " (waking up)",
};

type Props = { machine: MachineStatus | undefined; onChoose: (machine: string) => void };

/** Asks for the machine if the person has more than one. */
export function MachineSelect({ machine, onChoose }: Props) {
  const machines = useApp((s) => s.machines);
  if (!machines || machines.length < 2) return null;
  return (
    <div className="machine-select">
      <label htmlFor="machine">Machine</label>
      <select id="machine" className="input" value={machine?.id} onChange={(e) => onChoose(e.target.value)}>
        {machines.map(({ id, name, connection }) => (
          <option key={id} value={id}>
            {name + (NOTES[connection.state] ?? " (not connected)")}
          </option>
        ))}
      </select>
    </div>
  );
}
