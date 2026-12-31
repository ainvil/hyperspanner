// What each session's text box holds, which stays while another session is on screen.

import { useSyncExternalStore } from "react";
import type { NewPicture } from "../../shared/api.ts";
import { attachmentUrl } from "../../shared/pictures.ts";

/** `url`: the address that shows it. */
export type DraftPicture = { url: string; picture: NewPicture };

/** `returned`: what the host gave back and is in the draft already, until the host knows that. */
export type Draft = { text: string; pictures: DraftPicture[]; returned: { text: string; images: string[] } };

export const EMPTY_DRAFT: Draft = { text: "", pictures: [], returned: { text: "", images: [] } };

const drafts = new Map<string, Draft>();
const listeners = new Set<() => void>();

export function draftOf(session: string): Draft {
  return drafts.get(session) ?? EMPTY_DRAFT;
}

export function changeDraft(session: string, change: Partial<Draft>): void {
  drafts.set(session, { ...draftOf(session), ...change });
  for (const listener of listeners) listener();
}

export function useDraft(session: string): Draft {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => draftOf(session),
  );
}

export function isEmpty({ text, pictures }: Draft): boolean {
  return !text.trim() && !pictures.length;
}

/** The draft with more text, as a paragraph of its own at the end, and more pictures. */
export function withMore(draft: Draft, text: string, pictures: DraftPicture[]): Draft {
  const texts = [draft.text, text].filter((t) => t.trim());
  return { ...draft, text: texts.join("\n\n") || draft.text, pictures: [...draft.pictures, ...pictures] };
}

/**
 * The draft with what the host gives back. The host repeats it, and can add to its end, until the app has confirmed it.
 */
export function withReturned(session: string, draft: Draft, editorText: string | null, images: string[]): Draft {
  const text = editorText ?? "";
  const before = draft.returned;
  const newText = text.startsWith(before.text) ? text.slice(before.text.length).replace(/^\n+/, "") : text;
  const same = before.images.every((path, i) => path === images[i]);
  const pictures = images
    .slice(same ? before.images.length : 0)
    .map((path) => ({ url: attachmentUrl(session, path), picture: { path } }));
  return { ...withMore(draft, newText, pictures), returned: { text, images } };
}
