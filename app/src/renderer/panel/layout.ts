// How the person has set up the column with the panels. The app keeps it.

import { flushSync } from "react-dom";
import type { Panel } from "../plugins/api.ts";
import { keyLabel } from "../plugins/keys.ts";
import { type Added, allPanels, useCommands } from "../plugins/registry.ts";
import { composerField } from "../session/composerField.ts";
import { createState } from "../state.ts";

type Layout = {
  open: boolean;
  width: number;
  /** The key of the panel that shows. */
  selected: string | null;
  /** The keys of the panels that the person has seen or could have. */
  known: string[];
};

const KEPT = "panels";
export const WIDTH = { min: 220, usual: 320, max: 720 };

function read(): Layout {
  const usual: Layout = { open: false, width: WIDTH.usual, selected: null, known: [] };
  try {
    return { ...usual, ...JSON.parse(localStorage.getItem(KEPT) ?? "{}") };
  } catch {
    return usual;
  }
}

const layout = createState(read());

export const useLayout = (): Layout => layout.use((all) => all);

export function setLayout(patch: Partial<Layout>): void {
  layout.set({ ...layout.get(), ...patch });
  localStorage.setItem(KEPT, JSON.stringify(layout.get()));
}

export const panelKey = ({ id, value }: Added<Panel>): string => `${id}/${value.id}`;

/**
 * The panel that shows, or else none. In place of one that is gone, or whose plugin the app has not loaded yet, another
 * plugin's shows, but not one of the app's own.
 */
export function shownPanel(panels: Added<Panel>[], { open, selected }: Layout): Added<Panel> | undefined {
  if (!open) return;
  return panels.find((panel) => panelKey(panel) === selected) ?? panels.find(({ id }) => id);
}

/** Opens the column on the panel that the person chose last, if it is still there. */
export function openPanels(panels: Added<Panel>[]): void {
  const last = shownPanel(panels, { ...layout.get(), open: true }) ?? panels[0];
  if (last) setLayout({ open: true, selected: panelKey(last) });
}

/** Shows a panel that has never been there, so that a new plugin is on screen at once. */
export function showNew(panels: Added<Panel>[]): void {
  const { known } = layout.get();
  const plugins = panels.filter(({ id }) => id);
  const added = plugins.map(panelKey).filter((key) => !known.includes(key));
  if (added[0]) setLayout({ open: true, selected: added[0], known: [...known, ...added] });
}

/** Shows the panels to the right of the chat, or hides them. Returns false if there are none. */
export function togglePanel(): boolean {
  const panels = allPanels();
  if (!panels.length) return false;
  if (shownPanel(panels, layout.get())) hidePanels();
  else {
    flushSync(() => openPanels(panels));
    focusTab();
  }
  return true;
}

/** Shows one of the app's own panels, with the focus on its tab. */
export function showOwnPanel(id: string): void {
  const panel = allPanels().find((added) => !added.id && added.value.id === id);
  if (!panel) return;
  flushSync(() => setLayout({ open: true, selected: panelKey(panel) }));
  focusTab();
}

const focusTab = () => document.querySelector<HTMLElement>(".panels [role=tab][aria-selected=true]")?.focus();

/** The focus must not get lost with the column. */
export function hidePanels(): void {
  const inside = document.querySelector(".panels")?.contains(document.activeElement);
  setLayout({ open: false });
  if (inside) composerField()?.focus();
}

/** The key of the app's command `panel`, for a tooltip. A plugin can have a command of that name in its place. */
export function usePanelKey(): string {
  const key = useCommands().find(({ added }) => !added.id && added.value.name === "panel")?.key;
  return key ? ` (${keyLabel(key)})` : "";
}
