// The pictures that the person pastes or drops into a text box.

import { IMAGE_LIMITS, MAX_EDGE, sniff } from "../../../../host/src/imagelimits.ts";
import { report } from "../store.ts";
import { changeDraft, type DraftPicture, draftOf } from "./drafts.ts";

/** Per session: ends when the pictures added so far are in the draft. */
const adding = new Map<string, Promise<void>>();

/** A message that the person sends right after a paste has to wait for this. */
export function picturesAdded(session: string): Promise<void> | undefined {
  return adding.get(session);
}

export function addPictures(session: string, files: File[]): void {
  const before = adding.get(session);
  const add = async () => {
    const read = await Promise.allSettled(files.map(readPicture));
    await before;
    for (const result of read) {
      const { pictures } = draftOf(session);
      if (result.status === "rejected") report(result.reason);
      else if (pictures.length < IMAGE_LIMITS.count) changeDraft(session, { pictures: [...pictures, result.value] });
      else {
        URL.revokeObjectURL(result.value.url);
        report(`A message can have ${IMAGE_LIMITS.count} pictures.`);
        break;
      }
    }
  };
  const added = add().finally(() => {
    if (adding.get(session) === added) adding.delete(session);
  });
  adding.set(session, added);
}

/** Why pi would not take a message with these pictures. The size of one that the host gave back is not known here. */
export function tooMuch(pictures: DraftPicture[]): string | null {
  const { count, total } = IMAGE_LIMITS;
  if (pictures.length > count) return `A message can have ${count} pictures. This one has ${pictures.length}.`;
  const bytes = pictures.reduce((sum, { picture }) => sum + ("bytes" in picture ? picture.bytes.length : 0), 0);
  return bytes > total ? "The pictures of a message can have 20 MiB in total. Remove one of them." : null;
}

export function removePicture(session: string, { url, picture }: DraftPicture): void {
  changeDraft(session, { pictures: draftOf(session).pictures.filter((p) => p.url !== url) });
  if ("path" in picture)
    void window.hyperspanner.hostOp(session, "detach_image", { path: picture.path }).catch(() => {});
  else URL.revokeObjectURL(url);
}

async function readPicture(file: File): Promise<DraftPicture> {
  const type = sniff(new Uint8Array(await file.slice(0, 16).arrayBuffer())); // the name of a file can be wrong
  if (!type) throw new Error(`Pi takes PNG, JPEG, GIF and WebP pictures only, so “${file.name}” was not added.`);
  const picture =
    type === "image/gif" ? file.slice(0, file.size, type) : await shrunk(file.slice(0, file.size, type), file.name); // a canvas would keep one frame only
  if (picture.size > IMAGE_LIMITS.bytes) throw new Error(`“${file.name}” is larger than 5 MiB.`);
  const bytes = new Uint8Array(await picture.arrayBuffer());
  return { url: URL.createObjectURL(picture), picture: { type: picture.type, bytes } };
}

/** The host can shrink a picture too, but only if the machine has ImageMagick. */
async function shrunk(file: Blob, name: string): Promise<Blob> {
  const image = await createImageBitmap(file).catch(() => {
    throw new Error(`The app cannot read the picture “${name}”.`);
  });
  const scale = Math.min(1, MAX_EDGE / Math.max(image.width, image.height));
  if (scale === 1 && file.size <= IMAGE_LIMITS.bytes) return file;
  const canvas = new OffscreenCanvas(
    Math.max(1, Math.round(image.width * scale)),
    Math.max(1, Math.round(image.height * scale)),
  );
  const context = canvas.getContext("2d");
  if (!context) return file;
  context.imageSmoothingQuality = "high";
  context.drawImage(image, 0, 0, canvas.width, canvas.height);
  const same = await canvas.convertToBlob({ type: file.type, quality: 0.9 });
  return same.size <= IMAGE_LIMITS.bytes ? same : canvas.convertToBlob({ type: "image/jpeg", quality: 0.9 });
}
