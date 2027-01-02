import { useEffect, useMemo, useRef, useState } from "react";
import { sgrTail, toSpans } from "../../../../host/src/ansi.ts";
import type { ToolItem } from "../plugins/api.ts";
import { request, useSession } from "../plugins/session.ts";
import { useKept } from "./kept.ts";

const LAST_LINES = 8;

const colour = (name: string | undefined) => (name?.startsWith("ansi") ? `var(--${name})` : name);

/** Text with the colour codes of a terminal. */
function Coloured({ text }: { text: string }) {
  const spans = useMemo(() => toSpans(text), [text]);
  return (
    <pre>
      {spans.map((span, i) => (
        <span
          // biome-ignore lint/suspicious/noArrayIndexKey: a span has no identity but its place
          key={i}
          style={{
            color: colour(span.fg),
            backgroundColor: colour(span.bg),
            fontWeight: span.bold && "bold",
            opacity: span.dim && 0.65,
            fontStyle: span.italic && "italic",
            textDecoration: span.underline && "underline",
          }}
        >
          {span.text}
        </span>
      ))}
    </pre>
  );
}

/** The output of a tool: its last lines, and all of it once the person asks. */
export function Output({ item }: { item: ToolItem }) {
  const [all, setAll] = useKept("all output", false);
  const text = item.output.trimEnd();
  if (!text) return null;
  if (all) return <AllOutput item={item} />;
  const lines = text.split("\n");
  const cut = item.outputTruncated || lines.length > LAST_LINES + 2;
  if (!cut)
    return (
      <div className="output">
        <Coloured text={text} />
      </div>
    );
  return (
    <div className="output">
      <button type="button" className="more" onClick={() => setAll(true)}>
        {item.outputTruncated ? "Show all of the output" : `Show all ${lines.length} lines`}
      </button>
      <Coloured text={sgrTail(text, lines.slice(-LAST_LINES).join("\n").length)} />
    </div>
  );
}

function AllOutput({ item }: { item: ToolItem }) {
  const { text, complete, error } = useFullOutput(item);
  return (
    <div className="output">
      {error ? (
        <p className="error">The app could not load all of the output: {error}</p>
      ) : (
        !complete && text !== item.output && <p className="quiet-text">This is the end of the output.</p>
      )}
      <Coloured text={text.trimEnd()} />
    </div>
  );
}

/** What the host gives of an output at most (host/docs/protocol.md "Limits"). */
const HOST_LIMIT = 1024 * 1024;
/** How often the app asks for the output of a tool that still runs. */
const EVERY_MS = 1000;

/**
 * The output of a tool, up to 1 Mi characters: an item only has the last 16 Ki.
 * `complete`: `text` begins where the output does.
 */
export function useFullOutput(item: ToolItem): { text: string; complete: boolean; error: string | null } {
  const session = useSession()?.id;
  const [full, setFull] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const asked = useRef(0);
  const { id, output, outputTruncated, status } = item;
  // biome-ignore lint/correctness/useExhaustiveDependencies: with each change of `output` or `status`, there can be more
  useEffect(() => {
    if (!outputTruncated || !session) return;
    const ask = () => {
      asked.current = Date.now();
      request(session, "tool_output", { item: id }).then(
        (data) => {
          setFull((data as { text: string }).text);
          setError(null);
        },
        (e) => setError((e as Error).message),
      );
    };
    const timer = setTimeout(ask, Math.max(0, asked.current + EVERY_MS - Date.now()));
    return () => clearTimeout(timer);
  }, [session, id, output, outputTruncated, status]);
  if (!outputTruncated) return { text: output, complete: true, error: null };
  if (error || full === null) return { text: output, complete: false, error };
  return { text: full, complete: full.length < HOST_LIMIT, error: null };
}
