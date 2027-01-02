import type { ItemOf } from "../../../shared/api.ts";
import { useToolCard } from "../../plugins/registry.ts";
import { ErrorBoundary } from "../ErrorBoundary.tsx";
import { Pictures } from "../Pictures.tsx";

export function Tool({ item }: { item: ItemOf<"tool"> }) {
  const card = useToolCard(item.name);
  return (
    <>
      {card && (
        <ErrorBoundary who={`The plugin “${card.plugin}”`} of={[item, card]}>
          <card.value.Card item={item} />
        </ErrorBoundary>
      )}
      <Pictures item={item} />
    </>
  );
}
