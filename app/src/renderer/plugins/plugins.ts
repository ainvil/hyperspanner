// What a mod can do with the person's mods on the server. Each change asks the person in a dialog of the system, and
// returns false after a no. Without a server in the settings, all of them fail.

import type { Mod } from "../../shared/api.ts";
import { installed } from "../store.ts";
import { fromHere } from "./session.ts";

/** The installed mods, the last one at the end. Null until the server has sent the list. */
export function useMods(): Mod[] | null {
  return installed.use((mods) => mods);
}

/** Installs the mod in this folder of a connected machine, for all of the person's apps. */
export function linkMod(machine: string, folder: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.linkMod(machine, folder));
}

/** Links the mod to another folder. Its last build stays until that folder has one. */
export function moveMod(mod: string, machine: string, folder: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.moveMod(mod, machine, folder));
}

/** Ends the link. The mod stays as it was last built. */
export function unlinkMod(mod: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.unlinkMod(mod));
}

export function removeMod(mod: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.removeMod(mod));
}
