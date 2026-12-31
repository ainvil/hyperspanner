import { Dialog } from "@base-ui/react/dialog";
import { useState } from "react";
import type { ItemOf } from "../../shared/api.ts";
import { pictureUrl } from "../../shared/pictures.ts";
import { useApp, useChat } from "../store.ts";

type Size = { w: number; h: number } | null;

/** The pictures of an item of the timeline on screen, which is the one of the selected session. */
export function Pictures({ item }: { item: ItemOf<"user" | "tool"> }) {
  const session = useApp((s) => s.selected) ?? "";
  const { itemsHost, snapshots } = useChat(session);
  const sizes = item.imageSizes ?? [];
  const more = item.kind === "user" ? item.images - sizes.length : 0;
  if (!sizes.length && more <= 0) return null;
  return (
    <div className="pictures">
      {sizes.map((size, index) => {
        const url = pictureUrl({ session, host: itemsHost ?? "", item: item.id, index: `${index}` });
        return <Picture key={url} url={url} size={size} tries={snapshots} name={`Picture ${index + 1}`} />;
      })}
      {more > 0 && (
        <p className="quiet-text">{sizes.length ? `${more} more` : more === 1 ? "1 picture" : `${more} pictures`}</p>
      )}
    </div>
  );
}

/** The largest size of a picture in the timeline. */
const MAX = { w: 360, h: 240 };

/** `tries`: a picture that could not be loaded is asked for again once this changes, as after a reconnect. */
function Picture({ url, size, tries, name }: { url: string; size: Size; tries: number; name: string }) {
  const [failedAt, setFailedAt] = useState<number | null>(null);
  // With its final size from the start, a picture does not move the items below it when it arrives.
  const scale = size ? Math.min(1, MAX.w / size.w, MAX.h / size.h) : 1;
  const box = size ? { width: size.w * scale, height: size.h * scale } : { height: MAX.h };
  if (failedAt === tries)
    return (
      <p className="picture picture-missing" style={box}>
        Not loaded
      </p>
    );
  return (
    <Dialog.Root>
      <Dialog.Trigger className="picture" style={box} aria-label={`Enlarge ${name.toLowerCase()}`}>
        <img src={url} alt={name} onError={() => setFailedAt(tries)} />
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="backdrop" />
        <Dialog.Popup className="picture-full" aria-label={name}>
          <Dialog.Close aria-label="Close the picture">
            <img src={url} alt={name} />
          </Dialog.Close>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
