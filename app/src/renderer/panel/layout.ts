// How the person has set up the column with the panels. The app keeps it.

import type { Panel } from "../mods/api.ts";
import type { Added } from "../mods/registry.ts";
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

const MAC = navigator.platform.startsWith("Mac");
export const TOGGLE_KEY = MAC ? "⌘J" : "Ctrl+J";
export const isToggleKey = (e: KeyboardEvent): boolean =>
  e.key.toLowerCase() === "j" && (MAC ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey) && !e.altKey && !e.shiftKey;
