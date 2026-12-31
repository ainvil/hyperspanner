// What the mods have added. The app's own tool cards are a mod too (cards/index.ts).

import { createState } from "../state.ts";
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

/** `folder`: the mod's folder on the machine, which is empty for the app's own mod. */
export type Added<T> = { mod: string; folder: string; value: T };

type Places = {
  toolCards: Added<ToolCard>[];
  panels: Added<Panel>[];
  commands: Added<Command>[];
  themes: Added<Theme>[];
  timelineItems: Added<TimelineItem>[];
  composerButtons: Added<ComposerButton>[];
};

/** Each list is in the order of the folders' names, so that a mod keeps its place when it is loaded again. */
const places = createState<Places>({
  toolCards: [],
  panels: [],
  commands: [],
  themes: [],
  timelineItems: [],
  composerButtons: [],
});

const byFolder = (a: Added<unknown>, b: Added<unknown>) => (a.folder < b.folder ? -1 : a.folder > b.folder ? 1 : 0);

/** Throws if the mod is for another version of the API. */
export function checkApi({ name, api }: Pick<Manifest, "name" | "api">): void {
  if (api !== API_VERSION)
    throw new Error(`The mod “${name}” is for version ${api} of the mod API, and this app has version ${API_VERSION}.`);
}

/** Nobody has checked the types of a mod, and this text shows or counts outside of what the mod draws. */
function needText(value: unknown, what: string): void {
  if (typeof value !== "string" || !value) throw new Error(`${what} is not a text`);
}

/** Runs a mod's entry function. Returns what removes the mod again. An error names the mod, and nothing of it stays. */
export function loadMod(mod: Pick<Manifest, "name" | "api">, entry: Entry, folder = ""): () => void {
  checkApi(mod);
  const { name } = mod;
  let loaded = true;
  const mine = new Set<Added<unknown>>();
  const adder =
    <P extends keyof Places>(place: P) =>
    (value: Places[P][number]["value"]) => {
      if (!loaded) return; // such as from a timer that the mod did not clean up
      const added = { mod: name, folder, value };
      mine.add(added);
      places.set({ ...places.get(), [place]: [...places.get()[place], added].sort(byFolder) });
    };
  const addToolCard = adder("toolCards");
  const addPanel = adder("panels");
  const app: Hyperspanner = {
    addToolCard: (card) => {
      needText(card.tool, "the `tool` of a card");
      addToolCard(card);
    },
    addPanel: (panel) => {
      needText(panel.id, "the `id` of a panel");
      needText(panel.title, "the `title` of a panel");
      if (loaded && places.get().panels.some((p) => p.folder === folder && p.value.id === panel.id))
        throw new Error(`it has two panels with the ID "${panel.id}"`);
      addPanel(panel);
    },
    addCommand: adder("commands"),
    addTheme: adder("themes"),
    addTimelineItem: adder("timelineItems"),
    addComposerButton: adder("composerButtons"),
  };
  const remove = () => {
    loaded = false;
    const rest = Object.entries(places.get()).map(([place, all]) => [place, all.filter((added) => !mine.has(added))]);
    places.set(Object.fromEntries(rest));
  };
  let cleanup: ReturnType<Entry>;
  try {
    cleanup = entry(app);
    // A mod in JavaScript, or one whose types nobody checked, can return anything.
    if (cleanup !== undefined && typeof cleanup !== "function")
      throw new Error("its entry function returned something other than a cleanup function");
  } catch (e) {
    remove();
    throw new Error(`The mod “${name}” could not start: ${e instanceof Error ? e.message : e}`, { cause: e });
  }
  return () => {
    remove();
    cleanup?.();
  };
}

/** The card for the tool: the last one that names it, else the last one for `*`. */
export function toolCard(tool: string): Added<ToolCard> | undefined {
  const named = (name: string) => places.get().toolCards.findLast(({ value }) => value.tool.toLowerCase() === name);
  return named(tool.toLowerCase()) ?? named("*");
}

export function useToolCard(tool: string): Added<ToolCard> | undefined {
  return places.use(() => toolCard(tool));
}

export function usePanels(): Added<Panel>[] {
  return places.use((all) => all.panels);
}
