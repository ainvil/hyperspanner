import type { ItemOf } from "../../../shared/api.ts";
import { Pictures } from "../Pictures.tsx";

export function User({ item }: { item: ItemOf<"user"> }) {
  const skills = item.skills?.map((s) => `/${s.command}`).join(" ");
  const text = [skills, item.text].filter(Boolean).join(" ");
  return (
    <>
      {item.from && <p className="from">From {item.from}</p>}
      {text && <p className="text user-text">{text}</p>}
      <Pictures item={item} />
    </>
  );
}
