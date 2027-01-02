// What a plugin can do with the terminals on the person's machines. The component `TerminalView` shows one.

import type { Terminal, TerminalPlace } from "../../shared/api.ts";
import { useApp } from "../store.ts";
import { fromHere } from "./problems.ts";

/**
 * The terminals that run, by the ID of their machine, the oldest first. A machine is missing until its runner has sent
 * its list, and all terminals of a machine end when it goes to sleep.
 */
export function useTerminals(): Record<string, Terminal[]> {
  return useApp((s) => s.terminals);
}

/**
 * Starts a terminal with the person's login shell, and returns its ID: in a folder of a machine, or in a session's newest
 * worktree, or its folder if it has none. A machine that sleeps wakes up for it, and the call waits until then.
 */
export function openTerminal(place: TerminalPlace): Promise<string> {
  return fromHere(() => window.hyperspanner.openTerminal(place));
}

/** Ends the terminal and all that runs in it. */
export function closeTerminal(terminal: string): Promise<void> {
  return fromHere(() => window.hyperspanner.closeTerminal(terminal));
}
