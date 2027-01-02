// Runs the functions of plugins that the person starts, and says which plugin is at fault if one fails.

import { report, sessionOnScreen } from "../store.ts";
import type { Session } from "./api.ts";
import { pressedKey } from "./keys.ts";
import { messageOf, pluginFrames, setProblem } from "./problems.ts";
import { type ActiveCommand, type Added, activeCommands, isLoaded } from "./registry.ts";

/** Shows an error of what a plugin has added. */
export function failed(added: Added<unknown>, error: unknown): void {
  if (!added.id) report(error);
  // The person cannot do more about a version that is gone.
  else if (isLoaded(added))
    setProblem(added.id, "run", `The plugin “${added.plugin}” had an error: ${messageOf(error)}`, pluginFrames(error));
}

export async function runOf(added: Added<unknown>, run: () => void | Promise<void>): Promise<void> {
  try {
    await run();
  } catch (e) {
    failed(added, e);
  }
}

export const runCommand = ({ added }: ActiveCommand, session: Session | null): Promise<void> =>
  runOf(added, () => added.value.run(session));

/** Runs the command whose key the person presses, unless what has the focus used the key, such as the text box. */
export function onCommandKey(e: KeyboardEvent): void {
  if (e.defaultPrevented || e.isComposing) return;
  const pressed = pressedKey(e);
  const command = activeCommands().find(({ key }) => key === pressed);
  if (!command) return;
  e.preventDefault();
  if (!e.repeat) void runCommand(command, sessionOnScreen());
}
