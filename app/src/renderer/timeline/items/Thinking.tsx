import type { ItemOf } from "../../../shared/api.ts";
import { duration } from "../../components/Card.tsx";
import { useKept } from "../../components/kept.ts";
import { Markdown } from "../../components/Markdown.tsx";

export function Thinking({ item }: { item: ItemOf<"thinking"> }) {
  const [open, setOpen] = useKept("open", false);
  const took = duration(item.durationMs);
  return (
    <details
      className="step thinking"
      data-status={item.streaming ? "running" : undefined}
      open={open}
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary>{item.streaming ? "Thinking" : took ? `Thought for ${took}` : "Thought"}</summary>
      {open && <Markdown text={item.text} />}
    </details>
  );
}
