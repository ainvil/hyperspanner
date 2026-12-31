import type { ItemOf } from "../../../shared/api.ts";

export function Notice({ item }: { item: ItemOf<"notice"> }) {
  return (
    <p className="text notice" data-level={item.level}>
      {item.text}
    </p>
  );
}
