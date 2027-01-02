import { useEffect, useRef } from "react";
import { keyLabel } from "../plugins/keys.ts";
import type { MenuCommand } from "./commands.ts";

const SOURCES = { extension: "Extension", prompt: "Template", skill: "Skill" };

export const MENU_ID = "commands";
export const optionId = (index: number) => `command-${index}`;

type Props = {
  commands: MenuCommand[];
  index: number;
  onHover(index: number): void;
  onPick(command: MenuCommand): void;
};

/** The list of commands above the text box, which keeps the focus and moves the choice with its keys. */
export function CommandMenu({ commands, index, onHover, onPick }: Props) {
  const chosen = useRef<HTMLDivElement>(null);
  // biome-ignore lint/correctness/useExhaustiveDependencies(index): another option is the chosen one then
  useEffect(() => {
    void chosen.current?.scrollIntoView({ block: "nearest" });
  }, [index]);
  return (
    <div className="popup commands" role="listbox" id={MENU_ID} aria-label="Commands">
      {commands.map((c, i) => (
        // biome-ignore lint/a11y/useKeyWithClickEvents: the text box has the focus and the keys
        <div
          key={c.name}
          ref={i === index ? chosen : null}
          id={optionId(i)}
          role="option"
          tabIndex={-1}
          aria-selected={i === index}
          data-highlighted={i === index || undefined}
          className="popup-item command"
          onMouseMove={() => i !== index && onHover(i)}
          onMouseDown={(e) => e.preventDefault()} // the text box keeps the focus
          onClick={() => onPick(c)}
        >
          <span className="command-name">
            /{c.name} {c.args && <span className="command-args">{c.args}</span>}
          </span>
          <span className="command-description">{c.description}</span>
          {c.key && <span className="command-source">{keyLabel(c.key)}</span>}
          {c.source && <span className="command-source">{SOURCES[c.source]}</span>}
        </div>
      ))}
    </div>
  );
}
