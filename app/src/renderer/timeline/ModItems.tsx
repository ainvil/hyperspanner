import { useEffect } from "react";
import type { Item } from "../../shared/api.ts";
import type { TimelineItem } from "../mods/api.ts";
import { type Added, useTimelineItems } from "../mods/registry.ts";
import { failed } from "../mods/run.ts";
import { useTimeline } from "../mods/session.ts";
import { ErrorBoundary } from "./ErrorBoundary.tsx";

/** What mods add below an item of the timeline. */
export function ModItems({ item }: { item: Item }) {
  return useTimelineItems().map((added) => (
    <ModItem key={`${added.folder}/${added.value.id}`} added={added} item={item} />
  ));
}

function ModItem({ added, item }: { added: Added<TimelineItem>; item: Item }) {
  const items = useTimeline();
  const { picked, error } = pick(added.value, item, items);
  // The error would show below each item, so it shows once above the chat instead.
  useEffect(() => {
    if (error) failed(added, error.thrown);
  });
  if (!picked) return null;
  return (
    <div className="mod-item">
      <ErrorBoundary who={`The mod “${added.mod}”`} of={[added, item]}>
        <added.value.View item={item} />
      </ErrorBoundary>
    </div>
  );
}

function pick(value: TimelineItem, item: Item, items: Item[]): { picked: boolean; error?: { thrown: unknown } } {
  try {
    return { picked: value.after(item, items) };
  } catch (thrown) {
    return { picked: false, error: { thrown } };
  }
}
