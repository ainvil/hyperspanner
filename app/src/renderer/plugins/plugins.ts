// What a plugin can do with the person's plugins on the server. Each change asks the person in a dialog of the system, and
// returns false after a no. Without a server in the settings, all of them fail.

import type { Plugin } from "../../shared/api.ts";
import { installed } from "../store.ts";
import { fromHere } from "./problems.ts";

/** The installed plugins, the last one at the end. Null until the server has sent the list. */
export function usePlugins(): Plugin[] | null {
  return installed.use((plugins) => plugins);
}

/** Installs the plugin in this folder of a connected machine, for all of the person's apps. The name of the folder is its ID. */
export function linkPlugin(machine: string, folder: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.linkPlugin(machine, folder));
}

/** Links the plugin to another folder. Its last build stays until that folder has one. */
export function movePlugin(plugin: string, machine: string, folder: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.movePlugin(plugin, machine, folder));
}

/** Ends the link. The plugin goes on only if the branch `main` of the person's repo has it, or if it is an old mod: see `stays`. */
export function unlinkPlugin(plugin: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.unlinkPlugin(plugin));
}

/** Ends the link too, and removes the plugin from the branch `main` with a new commit. */
export function removePlugin(plugin: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.removePlugin(plugin));
}

/** Lets the plugin's server part run: as it is now, and with each later change until the link ends. */
export function allowServerPart(plugin: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.allowServerPart(plugin));
}

/** The same for its machine part, which can then run on all machines of the person. */
export function allowMachinePart(plugin: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.allowMachinePart(plugin));
}

/**
 * The end of what the plugin's server part has printed, or its machine part on the machine with this ID. It fails while
 * the plugin host or the machine is not connected.
 */
export function pluginLog(plugin: string, machine?: string): Promise<string> {
  return fromHere(() => window.hyperspanner.pluginLog(plugin, machine));
}
