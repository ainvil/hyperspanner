import { Code } from "../components/Code.tsx";
import { useKept } from "../components/kept.ts";

/** What pi got from its provider, behind a click: the text above it leaves something of that out. */
export function RawError({ error }: { error: string }) {
  const [open, setOpen] = useKept("raw error", false);
  return (
    <details className="raw-error" open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>Whole error</summary>
      {open && <Code code={error} />}
    </details>
  );
}
