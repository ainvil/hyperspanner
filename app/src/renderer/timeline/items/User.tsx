import type { ItemOf } from "../../../shared/api.ts";

export function User({ item }: { item: ItemOf<"user"> }) {
  const skills = item.skills?.map((s) => `/${s.command}`).join(" ");
  return (
    <>
      {item.from && <p className="from">From {item.from}</p>}
      <p className="text user-text">{[skills, item.text].filter(Boolean).join(" ")}</p>
      {item.images > 0 && <p className="quiet-text">{item.images === 1 ? "1 image" : `${item.images} images`}</p>}
    </>
  );
}
