import type { Session } from "../../shared/api.ts";
import type { ComposerButton } from "../plugins/api.ts";
import { type Added, useComposerButtons } from "../plugins/registry.ts";
import { runOf } from "../plugins/run.ts";
import { ErrorBoundary } from "../timeline/ErrorBoundary.tsx";
import { changeDraft, draftOf } from "./drafts.ts";

/** The text box, as a plugin's button has it. */
const composerOf = (session: string) => ({
  get text() {
    return draftOf(session).text;
  },
  setText(text: string) {
    if (typeof text !== "string") throw new Error("the text for the text box is not a text");
    changeDraft(session, { text });
  },
});

/** The buttons that plugins add next to the text box. */
export function ComposerButtons({ session }: { session: Session }) {
  const press = (added: Added<ComposerButton>) => runOf(added, () => added.value.run(composerOf(session.id), session));
  return useComposerButtons().map((added) => (
    <ErrorBoundary key={`${added.id}/${added.value.id}`} who={`The plugin “${added.plugin}”`} of={[added]}>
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
