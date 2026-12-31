import type { ItemOf } from "../../../shared/api.ts";
import { Markdown } from "../../components/Markdown.tsx";

export function Assistant({ item }: { item: ItemOf<"assistant"> }) {
  return (
    <>
      {item.text && <Markdown text={item.text} />}
      {item.error && <p className="error">{item.error}</p>}
    </>
  );
}
