// What a plugin can do with the person's machines and signed-in apps on the server. Without a server in the settings, all of it fails.

import type {
  JoinCommand,
  Machine,
  MachineSize,
  MachineStatus,
  SignedInApp,
  SleepAfter,
  SSHSetup,
} from "../../shared/api.ts";
import { useApp } from "../store.ts";
import { fromHere } from "./problems.ts";

/** The machines with this app's connection to each, in the order in which the person added them. Null until the server has sent them. */
export function useMachines(): MachineStatus[] | null {
  return useApp((s) => s.machines);
}

export function listMachines(): Promise<Machine[]> {
  return fromHere(() => window.hyperspanner.listMachines());
}

/** Asks the person in a dialog of the system. Returns null after a no. */
export function addMachine(name: string): Promise<JoinCommand | null> {
  return fromHere(() => window.hyperspanner.addMachine(name));
}

export function renameMachine(machine: string, name: string): Promise<void> {
  return fromHere(() => window.hyperspanner.renameMachine(machine, name));
}

/**
 * Lets the agents of a machine manage the person's other machines and the sessions there, or no longer. Before it lets
 * them, it asks the person in a dialog of the system. Returns false after a no.
 */
export function letReachOthers(machine: string, allowed: boolean): Promise<boolean> {
  return fromHere(() => window.hyperspanner.letReachOthers(machine, allowed));
}

/**
 * For a machine that was set up anew. Asks the person in a dialog of the system, and returns null after a no.
 * The machine's runner stays connected until another one joins with the new token.
 */
export function newJoinCommand(machine: string): Promise<JoinCommand | null> {
  return fromHere(() => window.hyperspanner.newJoinCommand(machine));
}

/** Has the runner of a machine try an update again that has failed. */
export function updateMachine(machine: string): Promise<void> {
  return fromHere(() => window.hyperspanner.updateMachine(machine));
}

/** Asks the person in a dialog of the system. Returns false after a no. */
export function removeMachine(machine: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.removeMachine(machine));
}

/**
 * Has the server create a machine, which joins by itself after a while. Asks the person in a dialog of the system first,
 * and returns false after a no.
 */
export function createMachine(name: string, size: MachineSize): Promise<boolean> {
  return fromHere(() => window.hyperspanner.createMachine(name, size));
}

/** Starts a machine that the server has created, or has the server try again what has failed. */
export function startMachine(machine: string): Promise<void> {
  return fromHere(() => window.hyperspanner.startMachine(machine));
}

/** Shuts down a machine that the server has created, whatever runs there. Its `needs` say what does. */
export function stopMachine(machine: string): Promise<void> {
  return fromHere(() => window.hyperspanner.stopMachine(machine));
}

/**
 * Deletes a machine that the server has created, with its disk. Asks the person in a dialog of the system. If something
 * would be lost, the deletion stops at the step `asking`, and the next call asks again, with all of that. If an agent has
 * asked for the deletion, it stops there too, and the dialog names the agent's session.
 */
export function deleteMachine(machine: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.deleteMachine(machine));
}

/** Gives up the deletion of a machine. An agent that has asked for it can then learn that the person said no. */
export function keepMachine(machine: string): Promise<void> {
  return fromHere(() => window.hyperspanner.keepMachine(machine));
}

/** How long after their last use the machines go to sleep that the server has created. */
export function sleepAfter(): Promise<SleepAfter> {
  return fromHere(() => window.hyperspanner.sleepAfter());
}

export function setSleepAfter(after: SleepAfter): Promise<void> {
  return fromHere(() => window.hyperspanner.setSleepAfter(after));
}

/** Gives one machine a time of its own, or with null the one for all machines again. */
export function setMachineSleepAfter(machine: string, after: SleepAfter | null): Promise<void> {
  return fromHere(() => window.hyperspanner.setMachineSleepAfter(machine, after));
}

export function listApps(): Promise<SignedInApp[]> {
  return fromHere(() => window.hyperspanner.listApps());
}

/** Asks the person in a dialog of the system. Returns false after a no. */
export function removeApp(app: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.removeApp(app));
}

/** Whether the programs on this computer can reach the machines over SSH, and by which names. */
export function sshSetup(): Promise<SSHSetup> {
  return fromHere(() => window.hyperspanner.sshSetup());
}

/**
 * Gives each machine a name for SSH on this computer, with a line in the person's `~/.ssh/config`. Asks them in a dialog of
 * the system first, and returns false after a no.
 */
export function setUpSSH(): Promise<boolean> {
  return fromHere(() => window.hyperspanner.setUpSSH());
}

/** Takes that line out again. Asks the person in a dialog of the system first, and returns false after a no. */
export function undoSSH(): Promise<boolean> {
  return fromHere(() => window.hyperspanner.undoSSH());
}
