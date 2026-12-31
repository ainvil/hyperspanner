// What the mods have added. The app's own tool cards are a mod too (cards/index.ts).

import { useSyncExternalStore } from "react";
import {
  API_VERSION,
  type Command,
  type ComposerButton,
  type Entry,
  type Hyperspanner,
  type Manifest,
  type Panel,
  type Theme,
  type TimelineItem,
  type ToolCard,
} from "./api.ts";

export type Added<T> = { mod: string; value: T };

type Places = {
  toolCards: Added<ToolCard>[];
  panels: Added<Panel>[];
  commands: Added<Command>[];
  themes: Added<Theme>[];
  timelineItems: Added<TimelineItem>[];
  composerButtons: Added<ComposerButton>[];
};

/** Each list is in the order of loading, and the app's own mod is the first. */
let places: Places = {
  toolCards: [],
  panels: [],
  commands: [],
  themes: [],
  timelineItems: [],
  composerButtons: [],
};
const listeners = new Set<() => void>();

function set(next: Places): void {
  places = next;
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** Runs a mod's entry function. Returns what removes the mod again. An error names the mod, and nothing of it stays. */
export function loadMod({ name, api }: Pick<Manifest, "name" | "api">, entry: Entry): () => void {
  if (api !== API_VERSION)
    throw new Error(`The mod "${name}" is for version ${api} of the mod API, and this app has version ${API_VERSION}.`);
  let loaded = true;
  const mine = new Set<Added<unknown>>();
  const adder =
    <P extends keyof Places>(place: P) =>
    (value: Places[P][number]["value"]) => {
      if (!loaded) return; // such as from a timer that the mod did not clean up
      const added = { mod: name, value };
      mine.add(added);
      set({ ...places, [place]: [...places[place], added] });
    };
  const app: Hyperspanner = {
    addToolCard: adder("toolCards"),
    addPanel: adder("panels"),
    addCommand: adder("commands"),
    addTheme: adder("themes"),
    addTimelineItem: adder("timelineItems"),
    addComposerButton: adder("composerButtons"),
  };
  const remove = () => {
    loaded = false;
    const rest = Object.entries(places).map(([place, all]) => [place, all.filter((added) => !mine.has(added))]);
    set(Object.fromEntries(rest));
  };
  let cleanup: ReturnType<Entry>;
  try {
    cleanup = entry(app);
    // A mod in JavaScript, or one whose types nobody checked, can return anything.
    if (cleanup !== undefined && typeof cleanup !== "function")
      throw new Error("its entry function returned something other than a cleanup function");
  } catch (e) {
    remove();
    throw new Error(`The mod "${name}" could not start: ${e instanceof Error ? e.message : e}`, { cause: e });
  }
  return () => {
    remove();
    cleanup?.();
  };
}

/** The card for the tool: the last one that names it, else the last one for `*`. */
export function toolCard(tool: string): Added<ToolCard> | undefined {
  const named = (name: string) => places.toolCards.findLast(({ value }) => value.tool.toLowerCase() === name);
  return named(tool.toLowerCase()) ?? named("*");
}

export function useToolCard(tool: string): Added<ToolCard> | undefined {
  return useSyncExternalStore(subscribe, () => toolCard(tool));
}
