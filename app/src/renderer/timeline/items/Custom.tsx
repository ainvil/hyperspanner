import type { ItemOf } from "../../../shared/api.ts";

export function Custom({ item }: { item: ItemOf<"custom"> }) {
  return <p className="text quiet-text">{item.text}</p>;
}
