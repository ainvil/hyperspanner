type Size = { w: number; h: number } | null;

const LARGEST = 240;
const UNKNOWN = { w: 160, h: 120 };

/** The pictures of a message or a tool result. The app cannot read them yet, so each is an empty frame of its size. */
export function Pictures({ count, sizes }: { count: number; sizes?: Size[] }) {
  if (!count) return null;
  return (
    <ul className="pictures">
      {Array.from({ length: count }, (_, i) => {
        const { w, h } = sizes?.[i] ?? UNKNOWN;
        const scale = Math.min(1, LARGEST / Math.max(w, h));
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: a picture has no identity but its place in the item
          <li key={i} className="picture" style={{ width: w * scale, aspectRatio: `${w} / ${h}` }}>
            Picture
          </li>
        );
      })}
    </ul>
  );
}
