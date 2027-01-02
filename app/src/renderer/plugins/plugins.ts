// What a plugin can do with the person's plugins on the server. Each change but turning one off and saying no asks the person in
// a dialog of the system, and returns false after a no. Without a server in the settings, all of them fail.

import type { BranchChanges, Plugin, PluginChanges, PluginRequest, PluginState, RepoRemote } from "../../shared/api.ts";
import { installed, pluginRequests } from "../store.ts";
import { fromHere } from "./problems.ts";

/** The installed plugins, the last one at the end. Null until the server has sent the list. */
export function usePlugins(): Plugin[] | null {
  return installed.use((plugins) => plugins);
}

/** What agents ask the person for, the oldest request first. Nothing of it runs before their yes. */
export function usePluginRequests(): PluginRequest[] {
  return pluginRequests.use((requests) => requests);
}

/** What would change on `main` if the person said yes to this branch. */
export function branchChanges(branch: string): Promise<BranchChanges> {
  return fromHere(() => window.hyperspanner.branchChanges(branch));
}

/** Moves `main` to the branch, as `branchChanges` has shown it. It fails if the branch or `main` has changed since. */
export function acceptBranch(branch: string, seen: BranchChanges): Promise<boolean> {
  return fromHere(() => window.hyperspanner.acceptBranch(branch, seen));
}

/** Says no to this commit of a branch. The next push to the branch asks again. */
export function refuseBranch(branch: string, commit: string): Promise<void> {
  return fromHere(() => window.hyperspanner.refuseBranch(branch, commit));
}

/** The repo on another server to which the person's `main` goes too, or null if they have set none. */
export function repoRemote(): Promise<RepoRemote | null> {
  return fromHere(() => window.hyperspanner.repoRemote());
}

/** Has the server push `main` to this address, now and after each change. Asks the person in a dialog of the system. */
export function setRepoRemote(address: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.setRepoRemote(address));
}

/** Ends that, after the person's yes. The remote keeps what it has. */
export function removeRepoRemote(): Promise<boolean> {
  return fromHere(() => window.hyperspanner.removeRepoRemote());
}

/** Has the server fetch from the remote and push to it now, and returns how the remote is after that. */
export function syncRepoRemote(): Promise<RepoRemote | null> {
  return fromHere(() => window.hyperspanner.syncRepoRemote());
}

/** Says yes or no to the request for a link of this folder. */
export function answerLinkRequest(machine: string, folder: string, yes: boolean): Promise<boolean> {
  return fromHere(() => window.hyperspanner.answerLinkRequest(machine, folder, yes));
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

/** The same for its part for the agent, which pi then has in each session that starts on a machine of the person. */
export function allowAgentPart(plugin: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.allowAgentPart(plugin));
}

/** The states that the plugin has had on the branch `main` of the person's repo, the newest one first. */
export function pluginHistory(plugin: string): Promise<PluginState[]> {
  return fromHere(() => window.hyperspanner.pluginHistory(plugin));
}

/** What would change on `main` if the person published the linked folder, or went back to the state with this commit. */
export function pluginChanges(plugin: string, commit?: string): Promise<PluginChanges> {
  return fromHere(() => window.hyperspanner.pluginChanges(plugin, commit));
}

/** Commits the linked folder to `main`, as `pluginChanges` has shown it. It fails if the folder or `main` has changed since. */
export function publishPlugin(plugin: string, seen: PluginChanges): Promise<boolean> {
  return fromHere(() => window.hyperspanner.publishPlugin(plugin, seen));
}

/** Goes back to an earlier state, as `pluginChanges` has shown it, with a new commit on `main`. It ends the plugin's link. */
export function goBackWithPlugin(plugin: string, seen: PluginChanges): Promise<boolean> {
  return fromHere(() => window.hyperspanner.goBackWithPlugin(plugin, seen));
}

/** Stops the plugin in all apps and on the server, until the person turns it on again. */
export function turnPluginOff(plugin: string): Promise<void> {
  return fromHere(() => window.hyperspanner.turnPluginOff(plugin));
}

export function turnPluginOn(plugin: string): Promise<boolean> {
  return fromHere(() => window.hyperspanner.turnPluginOn(plugin));
}

/**
 * The end of what the plugin's server part has printed, or its machine part on the machine with this ID. It fails while
 * the plugin host or the machine is not connected.
 */
export function pluginLog(plugin: string, machine?: string): Promise<string> {
  return fromHere(() => window.hyperspanner.pluginLog(plugin, machine));
}
