import { type ReactNode, useId } from "react";
import type { ToolItem } from "../plugins/api.ts";
import { useKept } from "./kept.ts";

const STATUS = { pending: "Waiting", running: "Running", error: "Failed" };

/** "4.2s" or "3m 20s". Nothing for a tool that took no time worth a look. */
export function duration(ms: number | undefined): string | null {
  if (ms === undefined || ms < 1000) return null;
  if (ms < 59_950) return `${(ms / 1000).toFixed(1)}s`;
  const seconds = Math.round(ms / 1000);
  return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

type Props = {
  item: ToolItem;
  /** What the call does, in place of the title that the chat host gives it. */
  title?: string;
  /** Shows at the right of the title. */
  meta?: ReactNode;
  /** Shows at the right of the title too, but a click on it does not open the card. So it can be a link. */
  aside?: ReactNode;
  /** Whether the card is open before the person opens or closes it. A failed call always is. */
  defaultOpen?: boolean;
  /** What the card opens to. */
  children?: ReactNode;
};

/** The frame of a tool card: the call's title and state, which a click opens. */
export function Card({ item, title = item.title, meta, aside, defaultOpen = false, children }: Props) {
  const [chosen, setOpen] = useKept<boolean | null>("open", null);
  const body = useId();
  const open = chosen ?? (defaultOpen || item.status === "error");
  // The host's titles begin with what the tool does: "Read src/x.ts", "$ ls -la".
  const [, verb, subject] = /^(\S+)\s*(.*)$/s.exec(title) ?? [];
  const state = item.status === "done" ? duration(item.durationMs) : STATUS[item.status];
  return (
    <div className="step card" data-status={item.status}>
      <div className="card-top">
        <button
          type="button"
          className="card-head"
          aria-expanded={open}
          aria-controls={body}
          onClick={() => setOpen(!open)}
          title={title}
        >
          <span className="card-verb">{verb}</span> <code className="card-subject">{subject}</code>
          {meta && <span className="card-meta">{meta}</span>}
          {state && <span className="card-state">{state}</span>}
        </button>
        {aside && <span className="card-aside">{aside}</span>}
      </div>
      <div className="card-body" id={body} hidden={!open}>
        {open && children}
      </div>
    </div>
  );
}
