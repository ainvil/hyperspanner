import type { Hyperspanner, Item } from "hyperspanner";

function Length({ item }: { item: Item }) {
  const words = item.kind === "assistant" ? item.text.split(/\s+/).filter(Boolean).length : 0;
  return <p style={{ color: "var(--quiet)" }}>Words: {words}</p>;
}

export default function answerLength(app: Hyperspanner) {
  app.addTimelineItem({
    id: "length",
    after: (item, items) => item === items.findLast(({ kind }) => kind === "assistant"),
    View: Length,
  });
}
