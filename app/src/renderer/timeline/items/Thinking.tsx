import type { ItemOf } from "../../../shared/api.ts";

export function Thinking({ item }: { item: ItemOf<"thinking"> }) {
  return (
    <details className="quiet-text">
      <summary>{item.streaming ? "Thinking" : "Thought"}</summary>
      <p className="text">{item.text}</p>
    </details>
  );
}
