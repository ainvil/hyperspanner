import { usePanels } from "../plugins/registry.ts";
import { openPanels, setLayout, shownPanel, useLayout, usePanelKey } from "./layout.ts";

export function PanelButton() {
  const panels = usePanels();
  const open = shownPanel(panels, useLayout()) !== undefined;
  const key = usePanelKey();
  if (!panels.length) return null;
  const label = open ? "Hide the panel" : "Show the panel";
  return (
    <button
      type="button"
      className="button quiet panel-button"
      aria-label={label}
      aria-expanded={open}
      title={`${label}${key}`}
      onClick={() => (open ? setLayout({ open: false }) : openPanels(panels))}
    >
      <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">
        <rect x="1.5" y="2.5" width="13" height="11" rx="2" fill="none" stroke="currentColor" />
        <path d="M10 2.5h2.5a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H10z" fill="currentColor" opacity={open ? 1 : 0.3} />
      </svg>
    </button>
  );
}
