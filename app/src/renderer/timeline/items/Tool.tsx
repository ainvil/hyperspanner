import type { ItemOf } from "../../../shared/api.ts";
import { useToolCard } from "../../mods/registry.ts";
import { ErrorBoundary } from "../ErrorBoundary.tsx";
import { Pictures } from "../Pictures.tsx";

export function Tool({ item }: { item: ItemOf<"tool"> }) {
  const card = useToolCard(item.name);
  return (
    <>
      {card && (
        <ErrorBoundary who={`The mod “${card.mod}”`} of={[item, card]}>
          <card.value.Card item={item} />
        </ErrorBoundary>
      )}
      <Pictures count={item.images?.length ?? 0} sizes={item.imageSizes} />
    </>
  );
}
