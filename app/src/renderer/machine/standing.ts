// How a machine is, in a word or a few, for the sidebar and the head of its page.

import type { Machine, MachineStatus, Project } from "../../shared/api.ts";

export type Mark = "on" | "moves" | "asleep" | "off";
export type Standing = { mark: Mark; words: string };

/** `machine` is missing until the app has read the server's list, and can be a little older than the `status`. */
export function standingOf({ connection }: MachineStatus, machine?: Machine): Standing {
  const { state, wanted, deletion } = machine ?? {};
  if (deletion && ["looking", "archiving", "deleting"].includes(deletion.step)) return moves("Being deleted");
  if (state === "creating") return moves("Being created");
  if (state === "joining") return moves("Being set up");
  if (state === "gone") return { mark: "off", words: "Gone" };
  if (state === "running" && wanted === "stopped") return moves("Shuts down");
  switch (connection.state) {
    case "connected":
      return { mark: "on", words: "Connected" };
    case "asleep":
      return state === "stopped" && wanted === "running" ? moves("Starts") : { mark: "asleep", words: "Asleep" };
    case "waking":
      return moves("Waking up");
    case "updating":
      return moves("Updating");
    case "wrong-version":
      return { mark: "off", words: "Not connected" };
    case "connecting":
      return { mark: "off", words: connection.error ? "Not connected" : "Connecting" };
  }
}

const moves = (words: string): Standing => ({ mark: "moves", words });

/** What the person should look at, the most urgent first. The machine's page says more about each. */
export function warningsOf(status: MachineStatus, machine: Machine | undefined, projects: Project[]): string[] {
  const warnings: string[] = [];
  if (status.asks) warnings.push("Waits for your answer");
  if (machine?.state === "gone") warnings.push("Does not exist any more");
  // While it is set up, the error is that of an earlier try.
  else if (machine?.error && machine.state !== "joining") warnings.push("The last step has failed");
  if (status.connection.state === "wrong-version") warnings.push("Other version than the app");
  if (status.setup?.state === "failed") warnings.push(`${failedStep(status.setup.step)} has failed`);
  for (const { name, setup, leaving } of projects.filter((p) => p.machine === status.id)) {
    if (leaving?.step === "asking") warnings.push(`“${name}” waits for your answer`);
    else if (leaving?.step === "failed") warnings.push(`“${name}” could not leave`);
    else if (!leaving && setup?.state === "failed") warnings.push(`${failedStep(setup.step)} of “${name}” has failed`);
  }
  if (machine?.update?.error) warnings.push("Runner could not update");
  if (machine?.sameKey) warnings.push("Second computer refused");
  return warnings;
}

const failedStep = (step: string | undefined) => (step === "update" ? "Update" : "Setup");
