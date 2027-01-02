// The commands that the text box offers after a slash: those of the app and of plugins, then those of the session's host and of pi.

import type { ClientState } from "../../shared/api.ts";
import type { ActiveCommand } from "../plugins/registry.ts";

export type MenuCommand = {
  name: string; // without the slash
  description: string;
  /** What can follow the name, such as "[instructions]". A command without it runs as soon as the person picks it. */
  args?: string;
  /** Where one of pi's commands comes from. Pi does not say what can follow its name. */
  source?: "extension" | "prompt" | "skill";
  key?: string | null;
};

/** The command of the app or of a plugin that the text calls, with what follows its name. */
export function calledCommand(text: string, active: ActiveCommand[]): { command: ActiveCommand; args: string } | null {
  const [, name, args = ""] = /^\/(\S+)(?:\s+([\s\S]*))?$/.exec(text.trim()) ?? [];
  const command = active.find(({ added }) => added.value.name === name);
  return command ? { command, args } : null;
}

/**
 * All commands of a session. The host also names commands that only an app can run: the menu has the ones of those that
 * this app can run.
 */
export function commandsOf(active: ActiveCommand[], host: ClientState["commands"]): MenuCommand[] {
  const others = host.filter((c) => c.handler === "host" && !active.some(({ added }) => added.value.name === c.name));
  return [
    ...active.map(({ added, key }) => ({ name: added.value.name, description: added.value.description, key })),
    ...others.map(({ name, description, args, source }) => ({
      name,
      description,
      args,
      ...(source === "builtin" ? {} : { source }),
    })),
  ];
}

/** What the person has typed of a command's name, or null if the text is something else. */
export function typedCommand(text: string): string | null {
  return /^\/(\S*)$/.exec(text)?.[1] ?? null;
}

/** The command with the name that is typed, then those whose name begins with it, then those that have it elsewhere. */
export function matching(commands: MenuCommand[], typed: string): MenuCommand[] {
  const text = typed.toLowerCase();
  const rank = ({ name }: MenuCommand) => [name === typed, name.toLowerCase().startsWith(text), true].indexOf(true);
  return commands.filter((c) => c.name.toLowerCase().includes(text)).sort((a, b) => rank(a) - rank(b));
}
