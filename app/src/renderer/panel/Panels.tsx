import { Tabs } from "@base-ui/react/tabs";
import { useCallback, useEffect, useRef } from "react";
import { usePanels } from "../mods/registry.ts";
import { useApp } from "../store.ts";
import { ErrorBoundary } from "../timeline/ErrorBoundary.tsx";
import { isToggleKey, panelKey, setLayout, showNew, TOGGLE_KEY, useLayout, WIDTH } from "./layout.ts";

/** The column to the right of the chat, with the panels that mods add. */
export function Panels() {
  const panels = usePanels();
  const session = useApp((s) => s.selected);
  const { open, width, selected } = useLayout();
  const column = useRef<HTMLElement>(null);
  const toFocus = useRef(false);
  const shown = panels.find((panel) => panelKey(panel) === selected) ?? panels[0];

  useEffect(() => showNew(panels), [panels]);

  /** The focus must not get lost with the column. */
  const hide = useCallback(() => {
    const inside = column.current?.contains(document.activeElement);
    setLayout({ open: false });
    if (inside) document.querySelector<HTMLElement>(".composer-text")?.focus();
  }, []);

  useEffect(() => {
    if (!panels.length) return;
    const onKey = (e: KeyboardEvent) => {
      if (!isToggleKey(e)) return;
      e.preventDefault();
      if (open) return hide();
      toFocus.current = true;
      setLayout({ open: true });
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, hide, panels.length]);
  useEffect(() => {
    if (open && toFocus.current) column.current?.querySelector<HTMLElement>("[role=tab][aria-selected=true]")?.focus();
    toFocus.current = false;
  }, [open]);

  if (!open || !shown) return null;
  return (
    <aside
      className="panels"
      aria-label="Panel"
      ref={column}
      style={{ "--panels": `${width}px` } as React.CSSProperties}
    >
      <Resizer width={width} />
      <Tabs.Root
        className="panels-tabs"
        value={panelKey(shown)}
        onValueChange={(key) => setLayout({ selected: key as string })}
      >
        <header className="panels-head">
          <Tabs.List className="panels-list" activateOnFocus>
            {panels.map((panel) => (
              <Tabs.Tab key={panelKey(panel)} value={panelKey(panel)} className="panels-tab" title={panel.value.title}>
                {panel.value.title}
              </Tabs.Tab>
            ))}
          </Tabs.List>
          <button
            type="button"
            className="button quiet"
            aria-label="Hide the panel"
            title={`Hide the panel (${TOGGLE_KEY})`}
            onClick={hide}
          >
            ×
          </button>
        </header>
        <Tabs.Panel value={panelKey(shown)} className="panels-body" key={panelKey(shown)}>
          <ErrorBoundary who={`The mod “${shown.mod}”`} of={[shown, session]}>
            <shown.value.Panel />
          </ErrorBoundary>
        </Tabs.Panel>
      </Tabs.Root>
    </aside>
  );
}

const STEP = 20;

/** The edge that the person drags. With the focus on it, the arrow keys move it. */
function Resizer({ width }: { width: number }) {
  const resize = (to: number) => setLayout({ width: Math.round(Math.min(WIDTH.max, Math.max(WIDTH.min, to))) });
  const keys: Record<string, number> = {
    ArrowLeft: width + STEP,
    ArrowRight: width - STEP,
    Home: WIDTH.max,
    End: WIDTH.min,
  };
  return (
    // biome-ignore lint/a11y/useSemanticElements: an <hr> cannot be moved
    <div
      className="panels-edge"
      role="separator"
      aria-label="Width of the panel"
      aria-orientation="vertical"
      aria-valuenow={width}
      aria-valuemin={WIDTH.min}
      aria-valuemax={WIDTH.max}
      tabIndex={0}
      onPointerDown={(e) => {
        e.preventDefault(); // else the drag selects text
        e.currentTarget.setPointerCapture(e.pointerId);
      }}
      onPointerMove={(e) => {
        if (e.currentTarget.hasPointerCapture(e.pointerId)) resize(window.innerWidth - e.clientX);
      }}
      onDoubleClick={() => resize(WIDTH.usual)}
      onKeyDown={(e) => {
        const to = keys[e.key];
        if (to === undefined) return;
        e.preventDefault();
        resize(to);
      }}
    />
  );
}
