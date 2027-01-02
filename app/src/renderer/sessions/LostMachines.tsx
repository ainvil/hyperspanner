import { Dialog } from "@base-ui/react/dialog";
import type { MachineStatus } from "../../shared/api.ts";
import { machineProblem } from "../ConnectionBar.tsx";
import { Code } from "../components/Code.tsx";
import { useApp } from "../store.ts";

/** Below the list of sessions: each machine that the app is not connected to, and why. One that sleeps is fine. */
export function LostMachines() {
  const machines = useApp((s) => s.machines);
  const server = useApp((s) => s.connection.state === "connected");
  const lost = machines?.filter((m) => m.connection.state !== "connected" && m.connection.state !== "asleep");
  if (!server || !lost?.length) return null; // without the server, all of them are lost
  return (
    <ul className="lost-machines" aria-label="Machines without a connection">
      {lost.map((machine) => (
        <LostMachine key={machine.id} machine={machine} />
      ))}
    </ul>
  );
}

function LostMachine({ machine }: { machine: MachineStatus }) {
  const { connection } = machine;
  const error = connection.state === "connecting" ? connection.error : null;
  return (
    <li>
      <p>{machineProblem(machine)}</p>
      {error && (
        <p className="lost-machine-error" title={error}>
          {error}
        </p>
      )}
      {connection.state === "wrong-version" && <OtherVersion name={machine.name} {...connection} />}
    </li>
  );
}

type Versions = Extract<MachineStatus["connection"], { state: "wrong-version" }>;

function OtherVersion({ name, version, app, appInstallCommand, runnerInstallCommand }: Versions & { name: string }) {
  return (
    <Dialog.Root>
      <Dialog.Trigger className="button small">What to do</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="backdrop" />
        <Dialog.Popup className="dialog">
          <Dialog.Title className="dialog-title">The app and “{name}” have different versions</Dialog.Title>
          <p>
            The runner on the machine speaks version {version} of the protocol, and this app speaks version {app}. The
            sessions there go on.
          </p>
          {version > app ? (
            <>
              <p>Run this in a terminal on this Mac to install the app that belongs to the server.</p>
              <Code code={appInstallCommand} />
            </>
          ) : (
            <>
              <p>
                The machine updates its runner by itself, which takes about a minute, and the app then connects to it.
                If nothing changes, run this on the machine.
              </p>
              <Code code={runnerInstallCommand} />
            </>
          )}
          <div className="dialog-buttons">
            <Dialog.Close className="button">Close</Dialog.Close>
          </div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
