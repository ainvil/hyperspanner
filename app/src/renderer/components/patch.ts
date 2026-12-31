import { type FileDiffMetadata, processFile } from "@pierre/diffs";

export type Patch = {
  file: FileDiffMetadata;
  /** How many lines it shows. */
  lines: number;
  added: number;
  removed: number;
  /** False while nobody knows where in the file the lines are: the numbers mean nothing. */
  numbered: boolean;
};

/** Until pi has made an edit, the host does not know its lines (`diffFromEdits` in host/src/tools.ts). */
const UNKNOWN = "@@ -? +? @@";

/** Null if the text is not the diff of a file. */
export function parsePatch(diff: string): Patch | null {
  const hunks = diff.split(/^(?=@@ )/m);
  const numbered = !hunks.some((hunk) => hunk.startsWith(UNKNOWN));
  const text = numbered ? diff : hunks.map(withCounts).join("");
  // The library also takes the diff of many files, which it splits at lines that a removed "-- comment" looks like.
  const file = processFile(text, { isGitDiff: false });
  if (!file?.hunks.length) return null;
  let lines = 0;
  let added = 0;
  let removed = 0;
  for (const hunk of file.hunks) {
    lines += hunk.unifiedLineCount;
    added += hunk.additionLines;
    removed += hunk.deletionLines;
  }
  return { file, lines, added, removed, numbered };
}

/** The library refuses a hunk without numbers. */
function withCounts(hunk: string): string {
  if (!hunk.startsWith(UNKNOWN)) return hunk;
  const count = (sign: string) => hunk.split("\n").filter((line) => line.startsWith(sign)).length;
  return `@@ -1,${count("-")} +1,${count("+")} @@${hunk.slice(UNKNOWN.length)}`;
}
