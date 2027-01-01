// What a mod can do with the person's machines and signed-in apps on the server. Without a server in the settings, all of it fails.

import type { JoinCommand, Machine, SignedInApp } from "../../shared/api.ts";
import { fromHere } from "./session.ts";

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
 * Lets the agents of a machine manage the sessions on the person's other machines, or no longer. Before it lets them, it
 * asks the person in a dialog of the system. Returns false after a no.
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

export function listApps(): Promise<SignedInApp[]> {
  return fromHere(() => window.hyperspanner.listApps());
}

/** Asks the person in a dialog of the system. Returns false after a no. */
export function removeApp(app: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.removeApp(app));
}
