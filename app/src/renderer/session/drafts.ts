// The text of each session's text box, which stays while another session is on screen.

/** `returned`: the text from the host that is in the draft already, until the host knows that. */
type Draft = { text: string; returned: string };

const drafts = new Map<string, Draft>();

export function draftOf(session: string): Draft {
  let draft = drafts.get(session);
  if (!draft) {
    draft = { text: "", returned: "" };
    drafts.set(session, draft);
  }
  return draft;
}

/**
 * What to add to the draft for the host's `editorText`, or null if there is nothing new. The host repeats a text, and
 * can add to its end, until the app has confirmed it.
 */
export function takeReturned(draft: Draft, editorText: string | null): string | null {
  const before = draft.returned;
  draft.returned = editorText ?? "";
  if (!editorText) return null;
  const added = editorText.startsWith(before) ? editorText.slice(before.length) : editorText;
  return added.trim() ? added.replace(/^\n+/, "") : null;
}
