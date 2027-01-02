// What a plugin can do with the person's projects. The functions that return a boolean ask the person in a dialog of the system, and
// return false after a no. Without a server in the settings, all of them fail.

import type {
  NewProject,
  Project,
  ProjectRequest,
  ScriptOutput,
  Setup,
  UpdateEvery,
  UpdateTimes,
} from "../../shared/api.ts";
import { projectRequests, useApp } from "../store.ts";
import { fromHere } from "./problems.ts";

/** The projects on the branch `main` of the person's repo, in the order of their names. */
export function useProjects(): Project[] {
  return useApp((s) => s.projects);
}

/** How far a machine is with what comes before all projects. Null if its runner has not said it. */
export function useMachineSetup(machine: string | null): Setup | null {
  return useApp((s) => s.machines?.find((m) => m.id === machine)?.setup ?? null);
}

/**
 * Commits a new project to the person's repo, and puts it on a machine. With null in place of the machine, the server
 * creates one of the project's `size`.
 */
export function addProject(project: NewProject, machine: string | null): Promise<boolean> {
  return fromHere(() => window.hyperspanner.addProject(project, machine));
}

/** Puts a project that is on no machine on this one, or with null on a new one. */
export function placeProject(project: string, machine: string | null): Promise<boolean> {
  return fromHere(() => window.hyperspanner.placeProject(project, machine));
}

/** The projects that agents ask the person to put on a machine, the oldest request first. */
export function useProjectRequests(): ProjectRequest[] {
  return projectRequests.use((requests) => requests);
}

/** Answers such a request. Only a yes asks the person in a dialog. */
export function answerProjectRequest(project: string, machine: string, yes: boolean): Promise<boolean> {
  return fromHere(() => window.hyperspanner.answerProjectRequest(project, machine, yes));
}

/**
 * Takes a project off its machine. If something would be lost, its `leaving` stops at the step `asking`, and the next call
 * asks again, with all of that. With `skip`, the script `teardown` does not run.
 */
export function takeProjectOff(project: string, skip = false): Promise<boolean> {
  return fromHere(() => window.hyperspanner.takeProjectOff(project, skip));
}

/** Has the project stay on its machine after all. */
export function keepProject(project: string): Promise<void> {
  return fromHere(() => window.hyperspanner.keepProject(project));
}

/** Runs the project's scripts now, which wakes its machine. */
export function updateProject(project: string): Promise<void> {
  return fromHere(() => window.hyperspanner.updateProject(project));
}

/** The same for the scripts in the folder `personal/` of the person's repo on a machine. */
export function updatePersonal(machine: string): Promise<void> {
  return fromHere(() => window.hyperspanner.updatePersonal(machine));
}

/** After how many days the projects and `personal/` update themselves. */
export function updateTimes(): Promise<UpdateTimes> {
  return fromHere(() => window.hyperspanner.updateTimes());
}

export function setUpdateTimes(times: Partial<UpdateTimes>): Promise<void> {
  return fromHere(() => window.hyperspanner.setUpdateTimes(times));
}

/** Gives one project a time of its own, or with null the one for all projects again. */
export function setProjectUpdates(project: string, every: UpdateEvery | null): Promise<void> {
  return fromHere(() => window.hyperspanner.setProjectUpdates(project, every));
}

/** The end of what the project's script has printed that runs or has run last. Its machine has to be awake. */
export function projectOutput(project: string): Promise<ScriptOutput> {
  return fromHere(() => window.hyperspanner.projectOutput(project));
}

/** The same for the scripts in `personal/` on a machine. */
export function personalOutput(machine: string): Promise<ScriptOutput> {
  return fromHere(() => window.hyperspanner.personalOutput(machine));
}
