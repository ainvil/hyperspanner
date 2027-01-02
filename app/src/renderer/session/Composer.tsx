import { Document } from "@tiptap/extension-document";
import { Paragraph } from "@tiptap/extension-paragraph";
import { Text } from "@tiptap/extension-text";
import { Placeholder, UndoRedo } from "@tiptap/extensions";
import { type Editor, EditorContent, useEditor } from "@tiptap/react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { Session } from "../../shared/api.ts";
import { activeCommands, useCommands } from "../plugins/registry.ts";
import { runCommand } from "../plugins/run.ts";
import { report, useChat } from "../store.ts";
import { CommandMenu, MENU_ID, optionId } from "./CommandMenu.tsx";
import { ComposerButtons } from "./ComposerButtons.tsx";
import { calledCommand, commandsOf, type MenuCommand, matching, typedCommand } from "./commands.ts";
import { changeDraft, draftOf, isEmpty, useDraft, withMore, withReturned } from "./drafts.ts";
import { addPictures, picturesAdded, removePicture, tooMuch } from "./pictures.ts";
import { queueRows, takeBack } from "./Queue.tsx";

const textOf = (editor: Editor) => editor.getText({ blockSeparator: "\n" });

/** Plain text as the editor's document: a paragraph for each line. */
const toDoc = (text: string) => ({
  type: "doc",
  content: text
    .split("\n")
    .map((line) => ({ type: "paragraph", ...(line ? { content: [{ type: "text", text: line }] } : {}) })),
});

/** Runs the draft if it is a command of the app or of a plugin, and else sends it. `followUp`: pi gets it after the run. */
async function sendDraft(session: Session, followUp: boolean): Promise<void> {
  await picturesAdded(session.id);
  const { text, pictures } = draftOf(session.id);
  if (isEmpty(draftOf(session.id))) return;
  const called = calledCommand(text, activeCommands());
  if (called?.args) return report(`Nothing can follow /${called.command.added.value.name}.`);
  if (called) {
    changeDraft(session.id, { text: "" }); // the pictures wait for a message
    return runCommand(called.command, session);
  }
  const problem = tooMuch(pictures);
  if (problem) return report(problem);
  changeDraft(session.id, { text: "", pictures: [] });
  try {
    await window.hyperspanner.send(session.id, { text, followUp, pictures: pictures.map((p) => p.picture) });
    for (const { url, picture } of pictures) if ("bytes" in picture) URL.revokeObjectURL(url);
  } catch (e) {
    // It is not on disk, so it must not get lost here.
    changeDraft(session.id, withMore(draftOf(session.id), text, pictures));
    report(e);
  }
}

export function Composer({ session }: { session: Session }) {
  const { id } = session;
  const { state, snapshots } = useChat(id);
  const draft = useDraft(id);
  const working = state?.phase === "working" || state?.phase === "compacting";
  const send = (followUp: boolean) => void sendDraft(session, followUp);
  const stop = () => void window.hyperspanner.hostOp(id, "abort").catch(report);

  // ---- the menu of commands

  /** The text at which the person closed the menu: it stays closed for what begins with that. */
  const [closedAt, setClosedAt] = useState<string | null>(null);
  const [choice, setChoice] = useState({ typed: "", index: 0 });
  const active = useCommands();
  const typed = closedAt !== null ? null : typedCommand(draft.text);
  const commands = typed === null ? [] : matching(commandsOf(active, state?.commands ?? []), typed);
  const index = choice.typed === typed ? Math.min(choice.index, commands.length - 1) : 0;
  const choose = (i: number) => setChoice({ typed: typed ?? "", index: (i + commands.length) % commands.length });

  /** Runs the command if nothing can follow it, or if its name is typed in full. Otherwise, the person can go on after its name. */
  const pick = (command: MenuCommand, run: boolean) => {
    const name = `/${command.name}`;
    const complete = draft.text === name || !(command.args || command.source);
    changeDraft(id, { text: run && complete ? name : `${name} ` });
    if (run && complete) send(false);
  };

  // ---- keys

  const onMenuKey = (e: KeyboardEvent): boolean => {
    const command = commands[index];
    if (!command) return false;
    if (e.key === "ArrowDown") choose(index + 1);
    else if (e.key === "ArrowUp") choose(index - 1);
    else if (e.key === "Tab" && !e.shiftKey) pick(command, false);
    else if (e.key === "Enter" && !e.shiftKey && !e.altKey) pick(command, true);
    else if (e.key === "Escape") setClosedAt(draft.text);
    else return false;
    return true;
  };

  const onKey = (e: KeyboardEvent, editor: Editor): boolean => {
    if (e.isComposing) return false; // the key belongs to the input method
    if (onMenuKey(e)) return true;
    if (e.key === "Enter") {
      if (e.shiftKey) return editor.commands.splitBlock();
      send(e.altKey);
      return true;
    }
    if (e.key === "Escape" && working) {
      if (!e.repeat) stop(); // a held key has closed a question, a picker or the menu
      return true;
    }
    if (e.key === "ArrowUp" && isEmpty(draft)) {
      const last = queueRows(state?.queue).findLast((row) => row.editable);
      if (last?.id) takeBack(id, last.id, "queue_edit");
      return !!last;
    }
    return false;
  };
  // The editor keeps the handlers that it began with, so they read the current one here.
  const keys = useRef(onKey);
  keys.current = onKey;

  // ---- the editor

  const editor = useEditor({
    extensions: [Document, Paragraph, Text, UndoRedo, Placeholder.configure({ placeholder: "Message pi" })],
    content: toDoc(draft.text),
    autofocus: state?.dialog && isEmpty(draft) ? false : "end", // the question takes the keyboard
    editorProps: {
      attributes: { class: "composer-text", role: "textbox", "aria-label": "Message", "aria-multiline": "true" },
      handleKeyDown: (_view, e): boolean => !!editor && keys.current(e, editor),
      handlePaste: (_view, e) => {
        const files = [...(e.clipboardData?.files ?? [])];
        // A copy from a table or a document has a picture of the text beside the text.
        const isText = e.clipboardData?.getData("text/plain") && e.clipboardData.getData("text/html");
        if (!files.length || isText) return false;
        addPictures(id, files);
        return true;
      },
    },
    onUpdate: ({ editor }) => {
      const text = textOf(editor);
      changeDraft(id, { text });
      setClosedAt((at) => (at !== null && text.startsWith(at) ? at : null));
    },
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies(draft.text): the editor takes over a text that it does not have, before the next key
  useLayoutEffect(() => {
    const { text } = draftOf(id); // it can be newer than the one on screen
    if (!editor || textOf(editor) === text) return;
    editor.commands.setContent(toDoc(text), { emitUpdate: true });
    if (editor.isFocused) {
      // Not `focus`, which acts a frame later: it would take the keyboard from a dialog that a command has just opened.
      const end = editor.state.doc.content.size - 1;
      editor.chain().setTextSelection(end).scrollIntoView().run();
    } else if (document.activeElement === document.body) {
      editor.commands.focus("end"); // the button that the person pressed is gone, such as the one of a queued message
    }
  }, [editor, id, draft.text]);

  const option = commands.length ? optionId(index) : null;
  useEffect(() => {
    const attributes = { "aria-controls": option && MENU_ID, "aria-activedescendant": option };
    for (const [name, value] of Object.entries(attributes))
      if (value) editor?.view.dom.setAttribute(name, value);
      else editor?.view.dom.removeAttribute(name);
  }, [editor, option]);

  // ---- what comes from elsewhere

  // A message that pi did not take, or that the person took back, comes here.
  const editorText = state?.editorText ?? null;
  const editorImages = state?.editorImages;
  // biome-ignore lint/correctness/useExhaustiveDependencies(snapshots): a confirmation can get lost with the connection, and the next snapshot then has the text again
  useEffect(() => {
    if (!editorImages) return;
    changeDraft(id, withReturned(id, draftOf(id), editorText, editorImages));
    if (editorText || editorImages.length) window.hyperspanner.hostOp(id, "ack_editor_text").catch(() => {});
  }, [editorText, editorImages, id, snapshots]);

  const dropping = useDrop((files) => {
    addPictures(id, files);
    editor?.commands.focus();
  });

  const empty = isEmpty(draft);
  const sendAndFocus = (followUp: boolean) => {
    send(followUp);
    editor?.commands.focus();
  };
  return (
    <div className="composer" data-dropping={dropping || undefined}>
      {commands.length > 0 && (
        <CommandMenu commands={commands} index={index} onHover={choose} onPick={(command) => pick(command, true)} />
      )}
      {draft.pictures.length > 0 && (
        <ul className="composer-pictures" aria-label="Pictures of this message">
          {draft.pictures.map((p, i) => (
            <li key={p.url}>
              <img src={p.url} alt={`Attachment ${i + 1}`} />
              <button
                type="button"
                aria-label={`Remove picture ${i + 1}`}
                onClick={() => {
                  removePicture(id, p);
                  editor?.commands.focus();
                }}
              >
                ×
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="composer-row">
        <EditorContent editor={editor} className="composer-editor" />
        <ComposerButtons session={session} />
        {working && (
          <button type="button" className="button" onClick={stop}>
            Stop <Key name="Esc" />
          </button>
        )}
        {working && !empty && (
          <button type="button" className="button" title="Send this after the run" onClick={() => sendAndFocus(true)}>
            Queue <Key name={ALT_ENTER} />
          </button>
        )}
        {!(working && empty) && (
          <button
            type="button"
            className="button primary"
            title={working ? "Pi reads this at its next step" : undefined}
            onClick={() => sendAndFocus(false)}
          >
            {working ? "Steer" : "Send"} <Key name="↵" />
          </button>
        )}
      </div>
      {dropping && <p className="drop-hint">Drop pictures to add them to the message</p>}
    </div>
  );
}

const ALT_ENTER = navigator.platform.startsWith("Mac") ? "⌥↵" : "Alt ↵";

function Key({ name }: { name: string }) {
  return (
    <span className="key" aria-hidden="true">
      {name}
    </span>
  );
}

/** Takes files that the person drops anywhere in the window. Returns whether they hold some over it now. */
function useDrop(onDrop: (files: File[]) => void): boolean {
  const [over, setOver] = useState(false);
  const drop = useRef(onDrop);
  drop.current = onDrop;
  useEffect(() => {
    const events = new AbortController();
    const on = (type: "dragover" | "dragleave" | "drop", handle: (e: DragEvent) => void) => {
      const listener = (e: DragEvent) => {
        if (!e.dataTransfer?.types.includes("Files")) return;
        e.preventDefault();
        e.stopPropagation(); // the editor would handle it too
        handle(e);
      };
      document.addEventListener(type, listener, { capture: true, signal: events.signal });
    };
    on("dragover", () => setOver(true));
    on("dragleave", (e) => e.relatedTarget === null && setOver(false));
    on("drop", (e) => {
      setOver(false);
      drop.current([...(e.dataTransfer?.files ?? [])]);
    });
    return () => events.abort();
  }, []);
  return over;
}
