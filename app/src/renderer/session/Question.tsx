import { useEffect, useRef, useState } from "react";
import type { ClientState } from "../../shared/api.ts";
import { chatOf, report, toast, useChat } from "../store.ts";
import { composerField } from "./composerField.ts";
import { draftOf, isEmpty } from "./drafts.ts";

type Dialog = NonNullable<ClientState["dialog"]>;
type Answer = { option: string } | { confirmed: boolean } | { value: string } | { cancelled: true };

/** What the person has typed for the open question of each session, which stays while another session is on screen. */
const typed = new Map<string, { dialog: string; text: string }>();

/** The questions whose answer is on its way, by ID. It can wait for the connection, and its card can go and come back. */
const answering = new Set<string>();

function giveBack(text: string): void {
  toast("warning", `The question ended before you answered it. You had typed: ${text}`);
}

/** The oldest open question of pi's extensions. */
export function Question({ session }: { session: string }) {
  const { state } = useChat(session);
  const dialog = state?.dialog ?? null;
  const id = dialog?.id;
  const card = useRef<HTMLElement>(null);
  const opening = useRef(true); // the person has just chosen this session

  // The keyboard goes to a new question, unless the person is busy elsewhere, and then back to the text box.
  useEffect(() => {
    const left = typed.get(session);
    if (left && left.dialog !== id && !answering.has(left.dialog)) {
      // The person may still be typing, and Enter would send the rest as a message or answer the next question.
      typed.delete(session);
      giveBack(left.text);
      return;
    }
    const at = document.activeElement;
    const unused = isEmpty(draftOf(session));
    const free = opening.current ? unused : at === document.body || (at === composerField() && unused);
    opening.current = false;
    if (!free) return;
    const field = card.current?.querySelector<HTMLElement>("input, textarea");
    (field ?? card.current ?? composerField())?.focus();
  }, [id, session]);

  if (!state || !dialog) return null;
  return <Card key={id} ref={card} session={session} dialog={dialog} more={state.dialogsPending - 1} />;
}

type CardProps = { ref: React.Ref<HTMLElement>; session: string; dialog: Dialog; more: number };

function Card({ ref, session, dialog, more }: CardProps) {
  const [firstLine = "", ...lines] = dialog.title.split("\n");
  const choices = choicesOf(dialog);
  const kept = typed.get(session);
  const [text, setText] = useState(kept?.dialog === dialog.id ? kept.text : (dialog.prefill ?? ""));

  const answer = async (value: Answer) => {
    if (answering.has(dialog.id)) return;
    answering.add(dialog.id);
    const kept = typed.get(session);
    const forget = () => typed.get(session)?.dialog === dialog.id && typed.delete(session);
    try {
      await window.hyperspanner.hostOp(session, "dialog_answer", { dialog: dialog.id, ...value });
      forget();
    } catch (e) {
      report(e);
      if (chatOf(session).state?.dialog?.id === dialog.id) return;
      forget(); // the question ended while the answer was on its way
      if (kept) giveBack(kept.text);
    } finally {
      answering.delete(dialog.id);
    }
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLElement>) => {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "Escape") {
      // What the person has typed must not get lost with one key, and a held key must not cancel the next question too.
      if (e.repeat) return e.preventDefault();
      if (choices || text === (dialog.prefill ?? "")) void answer({ cancelled: true });
    } else if (dialog.method === "editor" && e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      void answer({ value: text });
    } else if (!choices || !moveTo(e)) return;
    e.preventDefault();
  };

  const onType = (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
    setText(e.target.value);
    typed.set(session, { dialog: dialog.id, text: e.target.value });
  };
  const field = { value: text, onChange: onType, placeholder: dialog.placeholder, "aria-labelledby": "question-title" };

  return (
    <section
      ref={ref}
      className="question"
      role="dialog"
      aria-labelledby="question-title"
      tabIndex={-1}
      onKeyDown={onKeyDown}
    >
      <div className="question-text">
        <h2 id="question-title" className="question-title">
          <strong>{firstLine}</strong>
          {lines.length > 0 && `\n${lines.join("\n")}`}
        </h2>
        {dialog.message && <p>{dialog.message}</p>}
      </div>
      {choices ? (
        <>
          <ol className="question-choices">
            {choices.map((choice, i) => (
              <li key={choice.key}>
                <button
                  type="button"
                  className="question-choice"
                  aria-label={choice.text}
                  onClick={() => void answer(choice.answer)}
                >
                  <kbd>{i < 9 ? i + 1 : ""}</kbd>
                  <span>{choice.text}</span>
                </button>
              </li>
            ))}
          </ol>
          <Foot dialog={dialog} more={more}>
            {dialog.method === "select" && <CancelButton onClick={() => void answer({ cancelled: true })} />}
          </Foot>
        </>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void answer({ value: text });
          }}
        >
          {dialog.method === "editor" ? (
            <textarea className="input question-editor" spellCheck={false} {...field} />
          ) : (
            <input className="input" spellCheck={false} {...field} />
          )}
          <Foot dialog={dialog} more={more}>
            <CancelButton onClick={() => void answer({ cancelled: true })} />
            <button
              type="submit"
              className="button primary"
              title={dialog.method === "editor" ? "Ctrl+Enter or ⌘Enter" : "Enter"}
            >
              Answer
            </button>
          </Foot>
        </form>
      )}
    </section>
  );
}

function choicesOf({ method, options }: Dialog): { key: string; text: string; answer: Answer }[] | null {
  if (method === "select") return (options ?? []).map((o) => ({ key: o.id, text: o.text, answer: { option: o.id } }));
  if (method === "confirm")
    return [
      { key: "yes", text: "Yes", answer: { confirmed: true } },
      { key: "no", text: "No", answer: { confirmed: false } },
    ];
  return null;
}

/**
 * Moves to a choice with the arrow keys or its number, and Enter then answers. Any other character begins a message:
 * the person may not have seen that the question took the keyboard. Returns whether the key has done its work.
 */
function moveTo(e: React.KeyboardEvent<HTMLElement>): boolean {
  if (e.metaKey || e.ctrlKey || e.altKey) return false;
  const buttons = [...e.currentTarget.querySelectorAll<HTMLElement>(".question-choice")];
  const at = buttons.indexOf(document.activeElement as HTMLElement);
  let to: HTMLElement | undefined;
  if (e.key === "ArrowDown") to = buttons[(at + 1) % buttons.length];
  else if (e.key === "ArrowUp") to = buttons.at(at < 0 ? -1 : at - 1);
  else if (/^[1-9]$/.test(e.key)) to = buttons[Number(e.key) - 1];
  else if (e.key.length === 1) composerField()?.focus(); // the browser then types the character there
  to?.focus();
  return to !== undefined;
}

function CancelButton({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" className="button" title="Esc" onClick={onClick}>
      Cancel
    </button>
  );
}

function Foot({ dialog, more, children }: { dialog: Dialog; more: number; children: React.ReactNode }) {
  return (
    <div className="question-foot">
      <span className="question-note">
        {dialog.timeoutAt !== undefined && <TimeLeft until={dialog.timeoutAt} />}
        {more > 0 && <span>{more === 1 ? "1 more question waits." : `${more} more questions wait.`}</span>}
      </span>
      {children}
    </div>
  );
}

function TimeLeft({ until }: { until: number }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 250);
    return () => clearInterval(timer);
  }, []);
  return <span>Pi goes on without an answer in {Math.max(0, Math.ceil((until - now) / 1000))} s.</span>;
}
