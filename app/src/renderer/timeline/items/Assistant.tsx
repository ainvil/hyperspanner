import type { ItemOf } from "../../../shared/api.ts";

export function Assistant({ item }: { item: ItemOf<"assistant"> }) {
  return (
    <>
      {item.text && <p className="text">{item.text}</p>}
      {item.error && <p className="error">{item.error}</p>}
    </>
  );
}
