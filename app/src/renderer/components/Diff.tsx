import type { FileDiffOptions } from "@pierre/diffs";
import { FileDiff } from "@pierre/diffs/react";
import { useMemo } from "react";
import { THEME } from "./highlight.ts";
import { useKept } from "./kept.ts";
import { parsePatch } from "./patch.ts";

const OPTIONS: FileDiffOptions<undefined, undefined> = {
  theme: { light: THEME, dark: THEME }, // with one theme, the diff is dark in either mode
  preferredHighlighter: "shiki-js", // the others need WebAssembly, which the page's policy forbids
  diffStyle: "unified",
  overflow: "wrap",
  hunkSeparators: "simple",
  disableFileHeader: true,
};
const WITHOUT_NUMBERS = { ...OPTIONS, disableLineNumbers: true };

/** A longer diff shows only its start until the person asks for the rest. */
const MAX_LINES = 30;

/** The unified diff of one file. `name`: as for `Code`. */
export function Diff({ diff, name = "" }: { diff: string; name?: string }) {
  const patch = useMemo(() => parsePatch(diff), [diff]);
  const [all, setAll] = useKept(`all of the diff ${name}`, false);
  if (!patch)
    return (
      <div className="output">
        <pre>{diff}</pre>
      </div>
    );
  const cut = !all && patch.lines > MAX_LINES + 2;
  return (
    <div className="diff" data-cut={cut || undefined}>
      <FileDiff
        className="diff-lines"
        fileDiff={patch.file}
        options={patch.numbered ? OPTIONS : WITHOUT_NUMBERS}
        disableWorkerPool
      />
      {cut && (
        <button type="button" className="more" onClick={() => setAll(true)}>
          Show all {patch.lines} lines
        </button>
      )}
    </div>
  );
}

/** How many lines a diff adds and removes. */
export function DiffCounts({ diff }: { diff: string }) {
  const patch = useMemo(() => parsePatch(diff), [diff]);
  if (!patch) return null;
  return (
    <span className="diff-counts">
      {patch.added > 0 && <span className="added">+{patch.added}</span>}
      {patch.removed > 0 && <span className="removed">−{patch.removed}</span>}
    </span>
  );
}
