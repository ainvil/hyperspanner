// What the page of a machine and the panel have for machines that the server creates, and that sleep (server/docs/protocol.md).

import {
  type Deletion,
  deleteMachine,
  keepMachine,
  type Loss,
  type Machine,
  type MachineSize,
  type Need,
  SessionLink,
  type SleepAfter,
  startMachine,
  stopMachine,
} from "hyperspanner";
import { type FormEvent, type ReactNode, useState } from "react";
import type { Run } from "./run.ts";
import { TimeSelect } from "./times.tsx";

/** The other steps wait for the person, or for what the server can tell them. The machine goes on as before in these. */
const DELETING: Partial<Record<Deletion["step"], string>> = {
  looking: "Before the deletion, the server looks for what would be lost",
  archiving: "Before the deletion, the server archives the sessions",
  deleting: "The server deletes the machine",
};

/** What the server does with the machine before it can be used, or to delete it. Null if it does neither. */
export function stepOf({ state, deletion }: Machine): string | null {
  const deletes = deletion && DELETING[deletion.step];
  if (deletes) return deletes;
  if (state === "creating") return "Step 1 of 2: the server creates the machine";
  if (state === "joining") return "Step 2 of 2: the machine starts and installs its runner";
  if (state === "gone") return "Does not exist any more";
  return null;
}

/** How the machine is, in a few words. */
export function stateOf(machine: Machine): string {
  const { state, wanted, connected } = machine;
  const step = stepOf(machine);
  if (step) return step;
  if (state === "stopped") return wanted === "running" ? "Starts" : "Asleep";
  if (state === "running" && wanted === "stopped") return "Shuts down";
  return connected ? "Connected" : "Not connected";
}

type Props = { machine: Machine; run: Run };

/** The person, or an agent for them, has the machine deleted, and the server needs no answer for it any more. */
export const isDeleting = ({ deletion }: Machine): boolean => deletion !== null && !!DELETING[deletion.step];

/** While the deletion asks the person, the notice above has the button. */
export const canDelete = ({ backend, state, deletion }: Machine): boolean =>
  backend !== null && state !== "gone" && deletion === null;

/** `onDone`: the deletion has begun, or asks the person, which the notices say. */
export const DeleteButton = ({ machine: { id }, run, onDone }: Props & { onDone(): void }) => (
  <button type="button" onClick={() => void run(() => deleteMachine(id)).then((done) => done && onDone())}>
    Delete…
  </button>
);

/** What has failed, and the deletion that waits for the person or runs. */
export function Notices({ machine, run }: Props) {
  const { id, state, wanted, error, deletion } = machine;
  const deleting = isDeleting(machine);
  const keep = (
    <button type="button" onClick={() => void run(() => keepMachine(id))}>
      Keep the machine
    </button>
  );
  return (
    <>
      {error && state === "joining" && <p className="machines-quiet">An earlier try has failed: {error}</p>}
      {error && state !== "joining" && (
        <div className="machine-notice">
          <p className="machines-warning">The last step has failed: {error}</p>
          <p className="machines-quiet">The server tries again about once a minute.</p>
          {!deleting && state !== "gone" && (
            <div className="machines-buttons">
              <button
                type="button"
                onClick={() => void run(() => (wanted === "stopped" ? stopMachine : startMachine)(id))}
              >
                Try again now
              </button>
            </div>
          )}
        </div>
      )}
      {deletion && !deleting && (
        <div className="machine-notice">
          <p className="machines-warning">
            <Request deletion={deletion} />
          </p>
          <div className="machines-buttons">
            {deletion.step === "asking" && (
              <button type="button" onClick={() => void run(() => deleteMachine(id))}>
                {deletion.loss?.forgets
                  ? "Take it from the list…"
                  : losesNothing(deletion.loss)
                    ? "Delete…"
                    : "Show what, and delete…"}
              </button>
            )}
            {keep}
          </div>
        </div>
      )}
      {deletion && deleting && deletion.step !== "deleting" && <div className="machines-buttons">{keep}</div>}
    </>
  );
}

/** Starts the machine or shuts it down. */
export function Power({ machine, run }: Props) {
  const { id, state, wanted, deletion } = machine;
  if ((state !== "running" && state !== "stopped") || (deletion && (isDeleting(machine) || !deletion.by))) return null;
  return (
    <div className="machines-buttons">
      {wanted === "stopped" ? (
        <button type="button" onClick={() => void run(() => startMachine(id))}>
          Start
        </button>
      ) : (
        <button type="button" onClick={() => void run(() => stopMachine(id))}>
          Shut down
        </button>
      )}
    </div>
  );
}

const losesNothing = (loss: Loss | null) =>
  loss?.unchecked === "" && loss.sessions.length === 0 && loss.repos.length === 0;

/** What the person has to answer, and who asks. */
function Request({ deletion }: { deletion: Deletion }) {
  const { step, by, loss } = deletion;
  const forgets = loss?.forgets && "The server cannot delete this machine.";
  if (!by) return forgets || "The machine is not deleted yet, since something would be lost.";
  const found =
    step === "checking"
      ? "The server looks for what would be lost."
      : forgets ||
        (losesNothing(loss) ? "The server has not found anything that would be lost." : "Something would be lost.");
  return (
    <>
      The session <SessionLink session={by.session} name={by.title || "New session"} /> on {by.machineName} asks you to
      delete this machine. {found}
    </>
  );
}

export function Needs({ needs }: { needs: Need[] }) {
  return (
    <>
      {needs.map((need, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: two needs can be alike
        <span key={i}>
          {i > 0 && ", "}
          {needText(need)}
          {need.session && (
            <>
              {" "}
              in <SessionLink session={need.session} />
            </>
          )}
        </span>
      ))}
    </>
  );
}

/** The kinds are those of runner/docs/protocol.md, and `web` of server/docs/protocol.md. A newer runner can have more. */
function needText({ kind, text }: Need): ReactNode {
  switch (kind) {
    case "agent":
      return "an agent that works";
    case "subagent":
      return `subagents (${text})`;
    case "process":
      return `a process in the background (${text})`;
    case "script":
      return "a script";
    case "plugin":
      return `a call to the plugin ${text}`;
    case "operation":
      return `an operation of the runner (${text})`;
    case "use":
      return "your use";
    case "web":
      return `your use of the web address ${text}`;
    case "terminal":
      return text ? `a command in a terminal (${text})` : "your typing in a terminal";
    case "ssh":
      return `SSH (${text})`;
    case "report":
      return "a report to another session";
    case "update":
      return "the update of its runner";
    case "unknown":
      return `something that the runner cannot check (${text})`;
    default:
      return text ? `${kind} (${text})` : kind;
  }
}

const TIMES: SleepAfter[] = [5, 15, 30, 60, 120, 480, "never"];

function timeText(after: SleepAfter): string {
  if (after === "never") return "never";
  const [count, unit] = after % 60 ? [after, "minute"] : [after / 60, "hour"];
  return `after ${count} ${unit}${count === 1 ? "" : "s"} without use`;
}

type SleepProps = {
  label: string;
  value: SleepAfter | null;
  /** The time for all machines, which one without a time of its own follows. */
  usual?: SleepAfter;
  onChoose(after: SleepAfter | null): void;
};

export const SleepSelect = ({ usual, ...props }: SleepProps) => (
  <TimeSelect
    {...props}
    times={TIMES}
    text={timeText}
    usual={usual === undefined ? undefined : { of: "all machines", time: usual }}
  />
);

/** What the person types. */
type TypedSize = { cpus: string; memoryGiB: string; diskGiB: string };
/** What the server takes for a machine without a size. */
export const USUAL_SIZE: TypedSize = { cpus: "4", memoryGiB: "8", diskGiB: "40" };

export const toSize = ({ cpus, memoryGiB, diskGiB }: TypedSize): MachineSize => ({
  cpus: Number(cpus),
  memoryMiB: Math.round(Number(memoryGiB) * 1024),
  diskGiB: Number(diskGiB),
});

export function SizeFields({ size, onChange }: { size: TypedSize; onChange(size: TypedSize): void }) {
  const number = (label: string, key: keyof TypedSize) => (
    <label>
      {label}
      <input
        type="number"
        min={0}
        step="any"
        value={size[key]}
        onChange={(e) => onChange({ ...size, [key]: e.target.value })}
      />
    </label>
  );
  return (
    <div className="machines-size">
      {number("Processors", "cpus")}
      {number("Memory in GiB", "memoryGiB")}
      {number("Disk in GiB", "diskGiB")}
    </div>
  );
}

type NewProps = {
  onAdd(name: string): Promise<boolean>;
  onCreate(name: string, size: MachineSize): Promise<boolean>;
};

/** The server creates a machine, or the person adds one that exists, with a command. */
export function NewMachine({ onAdd, onCreate }: NewProps) {
  const [name, setName] = useState("");
  const [size, setSize] = useState(USUAL_SIZE);
  const run = async (action: (name: string) => Promise<boolean>) => {
    if (name.trim() && (await action(name.trim()))) setName("");
  };
  return (
    <form
      className="machines-new"
      onSubmit={(e: FormEvent) => {
        e.preventDefault();
        void run(onAdd);
      }}
    >
      <input
        aria-label="Name of a new machine"
        placeholder="Name of a new machine"
        value={name}
        maxLength={100}
        spellCheck={false}
        onChange={(e) => setName(e.target.value)}
      />
      <details>
        <summary>Size of a machine that the server creates</summary>
        <SizeFields size={size} onChange={setSize} />
      </details>
      <div className="machines-buttons">
        <button
          type="button"
          disabled={!name.trim()}
          title="Your server creates the machine"
          onClick={() => void run((name) => onCreate(name, toSize(size)))}
        >
          Create…
        </button>
        <button type="submit" disabled={!name.trim()} title="You run a command on a machine that exists">
          Add…
        </button>
      </div>
    </form>
  );
}
