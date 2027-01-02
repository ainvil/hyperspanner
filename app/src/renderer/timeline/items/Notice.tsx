import type { ItemOf } from "../../../shared/api.ts";
import { RawError } from "../RawError.tsx";

export function Notice({ item }: { item: ItemOf<"notice"> }) {
  return (
    <>
      <p className="text notice" data-level={item.level}>
        {item.text}
      </p>
      {item.raw && <RawError error={item.raw} />}
    </>
  );
}
