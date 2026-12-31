// The commands that the text box offers after a slash: the app's own, then those of the session's host and of pi.

import type { ClientState, Session } from "../../shared/api.ts";
import { chatOf, setResuming, startSession, toast } from "../store.ts";
import { openPicker } from "./pickers.ts";

export type Command = {
  name: string; // without the slash
  description: string;
  /** What can follow the name, such as "[instructions]". A command without it runs as soon as the person picks it. */
  args?: string;
  /** Where one of pi's commands comes from. Pi does not say what can follow its name. */
  source?: "extension" | "prompt" | "skill";
};

/** A command that the app runs itself. If it throws, the person sees the error's text. */
export type AppCommand = Command & { run(session: Session, args: string): void | Promise<void> };

const newSession = (session: Session) => startSession(session.folder);

/** The app's own commands. The menu and the text box take them from here only. */
export const APP_COMMANDS: AppCommand[] = [
  { name: "new", description: "Start a new session in this folder", run: newSession },
  { name: "clear", description: "Start a new session in this folder, as /new does", run: newSession },
  { name: "resume", description: "Open another of pi's sessions", run: () => setResuming(true) },
  { name: "copy", description: "Copy pi's last answer", run: copyAnswer },
  { name: "model", description: "Choose the model", run: chooseModel },
  { name: "thinking", description: "Choose the thinking level", run: chooseThinking },
];

async function copyAnswer(session: Session): Promise<void> {
  const answer = chatOf(session.id).items.findLast((it) => it.kind === "assistant" && it.text.trim() !== "");
  if (answer?.kind !== "assistant") throw new Error("There is no answer to copy yet.");
  await navigator.clipboard.writeText(answer.text);
  toast("info", "Copied pi's last answer.");
}

function chooseModel(): void {
  if (!openPicker("model")) throw new Error("Pi has not named its model yet.");
}

function chooseThinking(): void {
  if (!openPicker("thinking")) throw new Error("This model has no thinking levels to choose from.");
}

/** The app's command that the text calls, with what follows its name. */
export function appCommand(text: string): { command: AppCommand; args: string } | null {
  const [, name, args = ""] = /^\/(\S+)(?:\s+([\s\S]*))?$/.exec(text.trim()) ?? [];
  const command = APP_COMMANDS.find((c) => c.name === name);
  return command ? { command, args } : null;
}

/**
 * All commands of a session. The host also names commands that only an app can run: the menu has the ones of those that
 * this app can run.
 */
export function commandsOf(host: ClientState["commands"]): Command[] {
  const others = host.filter((c) => c.handler === "host" && !APP_COMMANDS.some((own) => own.name === c.name));
  return [
    ...APP_COMMANDS,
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
export function matching(commands: Command[], typed: string): Command[] {
  const text = typed.toLowerCase();
  const rank = ({ name }: Command) => [name === typed, name.toLowerCase().startsWith(text), true].indexOf(true);
  return commands.filter((c) => c.name.toLowerCase().includes(text)).sort((a, b) => rank(a) - rank(b));
}
