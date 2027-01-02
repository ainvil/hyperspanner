import type { Item, ItemOf } from "../../shared/api.ts";
import { ItemContext } from "../components/kept.ts";
import { ErrorBoundary } from "./ErrorBoundary.tsx";
import { Assistant } from "./items/Assistant.tsx";
import { Custom } from "./items/Custom.tsx";
import { Notice } from "./items/Notice.tsx";
import { Thinking } from "./items/Thinking.tsx";
import { Tool } from "./items/Tool.tsx";
import { User } from "./items/User.tsx";
import { PluginItems } from "./PluginItems.tsx";

/** What draws each kind of item. */
const VIEWS: { [K in Item["kind"]]: React.ComponentType<{ item: ItemOf<K> }> } = {
  user: User,
  assistant: Assistant,
  thinking: Thinking,
  tool: Tool,
  notice: Notice,
  custom: Custom,
};

export function ItemView({ item }: { item: Item }) {
  const View = VIEWS[item.kind] as React.ComponentType<{ item: Item }> | undefined;
  // A newer host can send a kind that this app does not know.
  if (!View) return null;
  return (
    <ItemContext value={item}>
      <article className="item" data-kind={item.kind}>
        <ErrorBoundary who="The app" of={[item]}>
          <View item={item} />
        </ErrorBoundary>
      </article>
      <PluginItems item={item} />
    </ItemContext>
  );
}
