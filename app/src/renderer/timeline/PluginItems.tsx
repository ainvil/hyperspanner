import { useEffect } from "react";
import type { Item } from "../../shared/api.ts";
import type { TimelineItem } from "../plugins/api.ts";
import { type Added, useTimelineItems } from "../plugins/registry.ts";
import { failed } from "../plugins/run.ts";
import { useTimeline } from "../plugins/session.ts";
import { ErrorBoundary } from "./ErrorBoundary.tsx";

/** What plugins add below an item of the timeline. */
export function PluginItems({ item }: { item: Item }) {
  return useTimelineItems().map((added) => (
    <PluginItem key={`${added.id}/${added.value.id}`} added={added} item={item} />
  ));
}

function PluginItem({ added, item }: { added: Added<TimelineItem>; item: Item }) {
  const items = useTimeline();
  const { picked, error } = pick(added.value, item, items);
  // The error would show below each item, so it shows once above the chat instead.
  useEffect(() => {
    if (error) failed(added, error.thrown);
  });
  if (!picked) return null;
  return (
    <div className="plugin-item">
      <ErrorBoundary who={`The plugin “${added.plugin}”`} of={[added, item]}>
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
