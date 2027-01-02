// What goes wrong with the plugins from the server, for the person. A thing that a plugin cannot draw shows in its place.

import { parsePluginUrl } from "../../shared/modules.ts";
import { createState } from "../state.ts";

/** `build`: the saved files give no new version. `run`: the version that the app has loaded, or tried to, failed. */
type Kind = "build" | "run";
/** `plugin`: its ID. */
export type Problem = { plugin: string; kind: Kind; text: string; detail: string; dismissed: boolean };

const problems = createState<Problem[]>([]);

export const useProblems = (): Problem[] => problems.use((all) => all);

/** A dismissed problem stays so while it repeats. */
export function setProblem(plugin: string, kind: Kind, text: string, detail: string): void {
  const same = (p: Problem) => p.plugin === plugin && p.kind === kind;
  const before = problems.get().find(same);
  if (before?.text === text && before.detail === detail) return;
  const dismissed = before?.text === text && before.dismissed;
  problems.set([...problems.get().filter((p) => !same(p)), { plugin, kind, text, detail, dismissed }]);
}

export function clearProblem(plugin: string, kind: Kind): void {
  problems.set(problems.get().filter((p) => p.plugin !== plugin || p.kind !== kind));
}

export function dismissProblem(problem: Problem): void {
  problems.set(problems.get().map((p) => (p === problem ? { ...p, dismissed: true } : p)));
}

export const messageOf = (e: unknown): string => (e instanceof Error ? e.message : String(e));

const ADDRESS = /app:\/\/hyperspanner\/plugins\/[^/\s]+\/[0-9a-f]+\.js/;

/** The plugin's functions that led to the error. The lines of its code are those of the build, which nobody has seen. */
export function pluginFrames(error: unknown): string {
  const lines = error instanceof Error ? (error.stack ?? "").split("\n") : [];
  return lines
    .filter((line) => /^\s+at /.test(line) && ADDRESS.test(line))
    .map((line) => `in ${/^\s+at (?:async )?([^(]+) \(/.exec(line)?.[1] ?? "a function without a name"}`)
    .join("\n");
}

/** The build whose code threw the error, by the addresses in its stack. `file`: where the browser saw it. */
export function pluginOf(error: unknown, file = ""): { id: string; hash: string } | null {
  const [url] = ADDRESS.exec(`${error instanceof Error ? error.stack : ""}\n${file}`) ?? [];
  return url ? parsePluginUrl(url) : null;
}

/**
 * Gives an error the place of the call, since it comes from the main process. If the plugin does not catch it, the app
 * finds the plugin by that place.
 */
export async function fromHere<T>(run: () => Promise<T>): Promise<T> {
  const here = new Error();
  try {
    return await run();
  } catch (e) {
    const { message } = e as Error;
    throw Object.assign(new Error(message, { cause: e }), { stack: here.stack?.replace("Error", `Error: ${message}`) });
  }
}
