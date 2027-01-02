import { useEffect, useRef } from "react";
import type { Machine, MachineStatus } from "../../shared/api.ts";
import { PanelButton } from "../panel/PanelButton.tsx";
import type { MachineSection } from "../plugins/api.ts";
import { type Added, useMachineSections } from "../plugins/registry.ts";
import { composerField } from "../session/composerField.ts";
import { showMachine, useApp } from "../store.ts";
import { ErrorBoundary } from "../timeline/ErrorBoundary.tsx";
import { useMachine, useMachinesProblem } from "./details.ts";
import { MachineMark } from "./Marks.tsx";
import { standingOf } from "./standing.ts";

function back(): void {
  showMachine(null);
  // The chat can take the focus only once the page does not cover it any more.
  requestAnimationFrame(() => composerField()?.focus());
}

type Props = {
  status: MachineStatus;
  /** Whether there is a chat below the page, to which the person can go back. */
  hasChat: boolean;
};

/** One machine, in place of the chat. The app's own plugin adds its sections, as others can too. */
export function MachinePage({ status, hasChat }: Props) {
  const machine = useMachine(status.id);
  const problem = useMachinesProblem();
  const online = useApp((s) => s.connection.state === "connected");
  const sections = useMachineSections();
  const { mark, words } = standingOf(status, machine);
  const title = useRef<HTMLHeadingElement>(null);
  useEffect(() => title.current?.focus(), []);

  const page = useRef<HTMLElement>(null);
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      // After a click on plain text, nothing has the focus. In a panel, a dialog or a menu, Escape is not for the page.
      const isHere = e.target === document.body || page.current?.contains(e.target as Node);
      if (e.key !== "Escape" || e.defaultPrevented || !isHere) return;
      e.preventDefault();
      back();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);
  return (
    <section className="machine-page" aria-label={`Machine ${status.name}`} ref={page}>
      <header className="machine-head">
        <button type="button" className="button quiet machine-back" title="Back (Esc)" onClick={back}>
          <span aria-hidden="true">‹</span> {hasChat ? "Back to the chat" : "Back"}
        </button>
        <h1 className="machine-title" tabIndex={-1} ref={title} title={status.name}>
          {status.name}
        </h1>
        {online && (
          <span className="machine-standing" role="status">
            <MachineMark mark={mark} />
            {words}
          </span>
        )}
        <PanelButton />
      </header>
      <div className="machine-body">
        {problem && online && (
          <p className="error" role="alert">
            {problem}
          </p>
        )}
        {machine && sections.map((added) => <Section key={`${added.id}/${added.value.id}`} {...{ added, machine }} />)}
      </div>
    </section>
  );
}

function Section({ added, machine }: { added: Added<MachineSection>; machine: Machine }) {
  const { title, Section } = added.value;
  return (
    <section className="machine-section" aria-label={title}>
      <h2>{title}</h2>
      <ErrorBoundary who={`The plugin “${added.plugin}”`} of={[added, machine]}>
        <Section machine={machine} />
      </ErrorBoundary>
    </section>
  );
}
