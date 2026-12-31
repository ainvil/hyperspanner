import type { ItemOf } from "../../../shared/api.ts";
import { Pictures } from "../Pictures.tsx";

export function User({ item }: { item: ItemOf<"user"> }) {
  const skills = item.skills?.map((s) => `/${s.command}`).join(" ");
  return (
    <>
      {item.from && <p className="from">From {item.from}</p>}
      <p className="text user-text">{[skills, item.text].filter(Boolean).join(" ")}</p>
      <Pictures count={item.images} sizes={item.imageSizes} />
    </>
  );
}
