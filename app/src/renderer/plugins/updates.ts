// Brings the updates of the server parts and the machine parts to the plugins that listen.

import type { Plugin } from "../../shared/api.ts";
import { updateListeners } from "./registry.ts";
import { runOf } from "./run.ts";

/** The parts that can send updates to this app now, as `<the plugin's ID>/server` or `<the plugin's ID>/machine`. */
let reached = new Set<string>();

export function deliverUpdate(plugin: string, value: unknown, machine: string | null): void {
  for (const added of updateListeners(plugin)) void runOf(added, () => added.value.update(value, machine));
}

/**
 * Takes each list of plugins, and an empty one once the connection to the server ends. If the app reaches a part again,
 * it can have missed updates: its own connection was cut, or that of the plugin host, or the server part has started again.
 */
export function noteReached(plugins: Plugin[]): void {
  const before = reached;
  reached = new Set();
  for (const { id, server, machinePart } of plugins) {
    const parts: string[] = [];
    if (server?.state === "running") parts.push(`${id}/server`);
    if (machinePart === "allowed") parts.push(`${id}/machine`);
    for (const part of parts) reached.add(part);
    if (parts.some((part) => !before.has(part)))
      for (const added of updateListeners(id)) void runOf(added, () => added.value.missed?.());
  }
}
