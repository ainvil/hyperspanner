// Brings the updates of the server parts to the plugins that listen.

import type { Plugin } from "../../shared/api.ts";
import { updateListeners } from "./registry.ts";
import { runOf } from "./run.ts";

/** The plugins whose server parts the app reaches, by their IDs. */
let reached = new Set<string>();

export function deliverUpdate(plugin: string, value: unknown): void {
  for (const added of updateListeners(plugin)) void runOf(added, () => added.value.update(value));
}

/**
 * Takes each list of plugins, and an empty one once the connection to the server ends. If the app reaches a server part
 * again, it can have missed updates: its own connection was cut, or that of the plugin host, or the part has started again.
 */
export function noteReached(plugins: Plugin[]): void {
  const before = reached;
  reached = new Set(plugins.filter(({ server }) => server?.state === "running").map(({ id }) => id));
  for (const id of reached)
    if (!before.has(id)) for (const added of updateListeners(id)) void runOf(added, () => added.value.missed?.());
}
