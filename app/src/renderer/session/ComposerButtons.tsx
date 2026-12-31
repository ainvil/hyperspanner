import type { Session } from "../../shared/api.ts";
import type { ComposerButton } from "../mods/api.ts";
import { type Added, useComposerButtons } from "../mods/registry.ts";
import { runOf } from "../mods/run.ts";
import { ErrorBoundary } from "../timeline/ErrorBoundary.tsx";
import { changeDraft, draftOf } from "./drafts.ts";

/** The text box, as a mod's button has it. */
const composerOf = (session: string) => ({
  get text() {
    return draftOf(session).text;
  },
  setText(text: string) {
    if (typeof text !== "string") throw new Error("the text for the text box is not a text");
    changeDraft(session, { text });
  },
});

/** The buttons that mods add next to the text box. */
export function ComposerButtons({ session }: { session: Session }) {
  const press = (added: Added<ComposerButton>) => runOf(added, () => added.value.run(composerOf(session.id), session));
  return useComposerButtons().map((added) => (
    <ErrorBoundary key={`${added.folder}/${added.value.id}`} who={`The mod “${added.mod}”`} of={[added]}>
      <button
        type="button"
        className="button quiet composer-button"
        aria-label={added.value.label}
        title={added.value.label}
        onMouseDown={(e) => e.preventDefault()} // the text box keeps the focus
        onClick={() => void press(added)}
      >
        <added.value.Icon />
      </button>
    </ErrorBoundary>
  ));
}
