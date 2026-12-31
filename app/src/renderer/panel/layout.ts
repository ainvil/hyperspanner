// How the person has set up the column with the panels. The app keeps it.

import { flushSync } from "react-dom";
import type { Panel } from "../mods/api.ts";
import { keyLabel } from "../mods/keys.ts";
import { type Added, hasPanels, useCommands } from "../mods/registry.ts";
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

export const panelKey = ({ folder, value }: Added<Panel>): string => `${folder}/${value.id}`;

/** Shows a panel that has never been there, so that a new mod is on screen at once. */
export function showNew(panels: Added<Panel>[]): void {
  const { known } = layout.get();
  const added = panels.map(panelKey).filter((key) => !known.includes(key));
  if (added[0]) setLayout({ open: true, selected: added[0], known: [...known, ...added] });
}

/** Shows the panels to the right of the chat, or hides them. Returns false if there are none. */
export function togglePanel(): boolean {
  if (!hasPanels()) return false;
  if (layout.get().open) hidePanels();
  else {
    flushSync(() => setLayout({ open: true }));
    document.querySelector<HTMLElement>(".panels [role=tab][aria-selected=true]")?.focus();
  }
  return true;
}

/** The focus must not get lost with the column. */
export function hidePanels(): void {
  const inside = document.querySelector(".panels")?.contains(document.activeElement);
  setLayout({ open: false });
  if (inside) composerField()?.focus();
}

/** The key of the app's command `panel`, for a tooltip. A mod can have a command of that name in its place. */
export function usePanelKey(): string {
  const key = useCommands().find(({ added }) => !added.folder && added.value.name === "panel")?.key;
  return key ? ` (${keyLabel(key)})` : "";
}
