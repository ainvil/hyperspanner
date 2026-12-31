import type { ItemOf } from "../../../shared/api.ts";
import { Pictures } from "../Pictures.tsx";

const STATUS = { pending: "Waiting", running: "Running", done: "Done", error: "Failed" };

export function Tool({ item }: { item: ItemOf<"tool"> }) {
  return (
    <>
      <p className="tool" data-status={item.status}>
        <code className="tool-title">{item.title}</code>
        <span className="tool-status">{STATUS[item.status]}</span>
      </p>
      <Pictures item={item} />
    </>
  );
}
