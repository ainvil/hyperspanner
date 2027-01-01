// The addresses of the pictures that the page shows. The main process serves them (src/main/page.ts).

export const PAGE_ORIGIN = "app://hyperspanner";
export const PICTURE_PATH = "/picture";

export type PictureRef =
  | SessionPictureRef
  /** A picture of a message in the outbox. */
  | { file: string };

export type SessionPictureRef =
  /** The picture at `index` of a timeline's item. `host`: the process whose item it is (`hostId`). */
  | { session: string; host: string; item: string; index: string }
  /** An attachment that the host has, by the name of its file. */
  | { session: string; attachment: string };

export function pictureUrl(ref: PictureRef): string {
  return `${PAGE_ORIGIN}${PICTURE_PATH}?${new URLSearchParams(ref)}`;
}

/** Names a chat host's process. The ID of an item is only unique within it. */
export function hostId(host: { pid: number; startedAt: number }): string {
  return `${host.pid} ${host.startedAt}`;
}

export function attachmentUrl(session: string, path: string): string {
  return pictureUrl({ session, attachment: path.slice(path.lastIndexOf("/") + 1) });
}
