import { memo } from "react";
import { CopyButton } from "./CopyButton.tsx";
import { type Line, languageOf, useHighlighted } from "./highlight.ts";
import { useKept } from "./kept.ts";

/** The bits of a token's `fontStyle`. */
const ITALIC = 1;
const BOLD = 2;

type Props = {
  code: string;
  /** A name such as `ts` or `python`. Without one, the ending of `path` says it. */
  language?: string;
  path?: string;
  /** The number of the first line. Without one, the lines have no numbers. */
  firstLine?: number;
  /** Shows only that many lines until the person asks for the rest. */
  maxLines?: number;
  /** Tells this code from other code in the same item, so that the app keeps apart which of them the person opened. */
  name?: string;
};

export function Code({ code, language, path, firstLine, maxLines = Number.POSITIVE_INFINITY, name = "" }: Props) {
  const [all, setAll] = useKept(`all code ${name}`, false);
  const text = code.replace(/\n$/, "");
  const lines = useHighlighted(text, language ?? (path ? languageOf(path) : "text"));
  // A button for one or two lines more would take as much room as they do.
  const cut = !all && lines.length > maxLines + 2;
  return (
    <div className="code">
      <pre data-numbers={firstLine !== undefined || undefined} style={{ counterReset: `line ${(firstLine ?? 1) - 1}` }}>
        <code>
          {(cut ? lines.slice(0, maxLines) : lines).map((line, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: a line has no identity but its number
            <CodeLine key={i} line={line} />
          ))}
        </code>
      </pre>
      <CopyButton text={code} />
      {cut && (
        <button type="button" className="more" onClick={() => setAll(true)}>
          Show all {lines.length} lines
        </button>
      )}
    </div>
  );
}

const CodeLine = memo(({ line }: { line: Line }) => (
  <span className="code-line">
    {line.map(({ content, color, fontStyle = 0 }, i) => (
      <span
        // biome-ignore lint/suspicious/noArrayIndexKey: a token has no identity but its place
        key={i}
        style={{
          color,
          fontStyle: fontStyle & ITALIC ? "italic" : undefined,
          fontWeight: fontStyle & BOLD ? "bold" : undefined,
        }}
      >
        {content}
      </span>
    ))}
    {"\n"}
  </span>
));
