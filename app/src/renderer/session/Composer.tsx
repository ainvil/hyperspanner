import { Document } from "@tiptap/extension-document";
import { Paragraph } from "@tiptap/extension-paragraph";
import { Text } from "@tiptap/extension-text";
import { Placeholder, UndoRedo } from "@tiptap/extensions";
import { type Editor, EditorContent, Extension, useEditor } from "@tiptap/react";
import { useEffect } from "react";
import { report, useChat } from "../store.ts";
import { draftOf, takeReturned } from "./drafts.ts";

const textOf = (editor: Editor) => editor.getText({ blockSeparator: "\n" });

/** Plain text as the editor's document: a paragraph for each line. */
const toDoc = (text: string) => ({
  type: "doc",
  content: text
    .split("\n")
    .map((line) => ({ type: "paragraph", ...(line ? { content: [{ type: "text", text: line }] } : {}) })),
});

/** Enter sends, and Shift+Enter begins a new line. */
const SendKeys = Extension.create<{ session: string }>({
  name: "sendKeys",
  addKeyboardShortcuts() {
    return {
      Enter: ({ editor }) => {
        void sendDraft(editor, this.options.session);
        return true;
      },
      "Shift-Enter": ({ editor }) => editor.commands.splitBlock(),
    };
  },
});

async function sendDraft(editor: Editor, session: string): Promise<void> {
  const text = textOf(editor);
  if (!text.trim()) return;
  editor.commands.clearContent(true);
  try {
    await window.hyperspanner.send(session, text);
  } catch (e) {
    // It is not on disk, so it must not get lost here.
    if (!editor.isDestroyed) editor.commands.setContent(toDoc(text), { emitUpdate: true });
    report(e);
  }
}

export function Composer({ session }: { session: string }) {
  const { state, snapshots } = useChat(session);
  const editorText = state?.editorText ?? null;
  const editor = useEditor({
    extensions: [
      Document,
      Paragraph,
      Text,
      UndoRedo,
      Placeholder.configure({ placeholder: "Message pi" }),
      SendKeys.configure({ session }),
    ],
    content: toDoc(draftOf(session).text),
    autofocus: state?.dialog && !draftOf(session).text ? false : "end", // the question takes the keyboard
    editorProps: { attributes: { class: "composer-text", role: "textbox", "aria-label": "Message" } },
    onUpdate: ({ editor }) => {
      draftOf(session).text = textOf(editor);
    },
  });

  // A message that pi did not take comes back here.
  // biome-ignore lint/correctness/useExhaustiveDependencies(snapshots): a confirmation can get lost with the connection, and the next snapshot then has the text again
  useEffect(() => {
    if (!editor) return;
    const draft = draftOf(session);
    const added = takeReturned(draft, editorText);
    if (added) {
      const text = draft.text.trim() ? `${draft.text}\n\n${added}` : added;
      editor.commands.setContent(toDoc(text), { emitUpdate: true });
    }
    if (editorText) window.hyperspanner.hostOp(session, "ack_editor_text").catch(() => {});
  }, [editor, editorText, session, snapshots]);

  return (
    <div className="composer">
      <EditorContent editor={editor} className="composer-editor" />
      <button
        type="button"
        className="button primary"
        onClick={() => editor && void sendDraft(editor, session).then(() => editor.commands.focus())}
      >
        Send
      </button>
    </div>
  );
}
