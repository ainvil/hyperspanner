// What goes wrong with the mods from the machine, for the person. A thing that a mod cannot draw shows in its place.

import { parseModUrl } from "../../shared/modules.ts";
import { createState } from "../state.ts";

/** `build`: the saved files give no new version. `run`: the version that the app has loaded, or tried to, failed. */
type Kind = "build" | "run";
export type Problem = { folder: string; kind: Kind; text: string; detail: string; dismissed: boolean };

const problems = createState<Problem[]>([]);

export const useProblems = (): Problem[] => problems.use((all) => all);

/** A dismissed problem stays so while it repeats. */
export function setProblem(folder: string, kind: Kind, text: string, detail: string): void {
  const same = (p: Problem) => p.folder === folder && p.kind === kind;
  const before = problems.get().find(same);
  if (before?.text === text && before.detail === detail) return;
  const dismissed = before?.text === text && before.dismissed;
  problems.set([...problems.get().filter((p) => !same(p)), { folder, kind, text, detail, dismissed }]);
}

export function clearProblem(folder: string, kind: Kind): void {
  problems.set(problems.get().filter((p) => p.folder !== folder || p.kind !== kind));
}

export function dismissProblem(problem: Problem): void {
  problems.set(problems.get().map((p) => (p === problem ? { ...p, dismissed: true } : p)));
}

export const messageOf = (e: unknown): string => (e instanceof Error ? e.message : String(e));

const ADDRESS = /app:\/\/hyperspanner\/mods\/[^/\s]+\/[0-9a-f]+\.js/;

/** The mod's functions that led to the error. The lines of its code are those of the build, which nobody has seen. */
export function modFrames(error: unknown): string {
  const lines = error instanceof Error ? (error.stack ?? "").split("\n") : [];
  return lines
    .filter((line) => /^\s+at /.test(line) && ADDRESS.test(line))
    .map((line) => `in ${/^\s+at (?:async )?([^(]+) \(/.exec(line)?.[1] ?? "a function without a name"}`)
    .join("\n");
}

/** The build whose code threw the error, by the addresses in its stack. `file`: where the browser saw it. */
export function modOf(error: unknown, file = ""): { id: string; hash: string } | null {
  const [url] = ADDRESS.exec(`${error instanceof Error ? error.stack : ""}\n${file}`) ?? [];
  return url ? parseModUrl(url) : null;
}
