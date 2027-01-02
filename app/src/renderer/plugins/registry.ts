// What the plugins have added. The app's own tool cards and commands are plugins too (cards/, commands/).

import { useMemo } from "react";
import { panelKey, setLayout } from "../panel/layout.ts";
import { createState } from "../state.ts";
import {
  API_VERSION,
  type Command,
  type ComposerButton,
  type Entry,
  type Hyperspanner,
  type MachineSection,
  type Panel,
  THEME_COLORS,
  type Theme,
  type TimelineItem,
  type ToolCard,
} from "./api.ts";
import { parseKey } from "./keys.ts";
import { fromHere } from "./problems.ts";

/** The plugin's ID, which is empty for the app's own plugins, and the time at which it was installed. */
export type Origin = { id: string; installed: number };

/** `plugin`: its name. */
export type Added<T> = Origin & { plugin: string; value: T };

type Places = {
  toolCards: Added<ToolCard>[];
  panels: Added<Panel>[];
  commands: Added<Command>[];
  themes: Added<Theme>[];
  timelineItems: Added<TimelineItem>[];
  composerButtons: Added<ComposerButton>[];
  machineSections: Added<MachineSection>[];
  updateListeners: Added<UpdateListener>[];
};

/** The two functions of `onUpdate`. */
type UpdateListener = { update(value: unknown, machine: string | null): void; missed?(): void };

/** Each list is in the order in which the plugins were installed, so that a plugin keeps its place when it is loaded again. */
const places = createState<Places>({
  toolCards: [],
  panels: [],
  commands: [],
  themes: [],
  timelineItems: [],
  composerButtons: [],
  machineSections: [],
  updateListeners: [],
});

const inPlace = (a: Origin, b: Origin) => a.installed - b.installed || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);

const OWN: Origin = { id: "", installed: 0 };

/** What the app has to know of a plugin before it runs it. */
type Loadable = { name: string; api: number };

/**
 * Throws if the plugin is for a version of the API that the app does not have. It has version 1 too, which is that of the
 * mods from before there were plugins: the server holds only their builds, so nobody can build them anew.
 */
export function checkApi({ name, api }: Loadable): void {
  if (api !== API_VERSION && api !== 1)
    throw new Error(
      `The plugin “${name}” is for version ${api} of the plugin API, and this app has version ${API_VERSION}.`,
    );
}

/** Nobody has checked the types of a plugin, and this text shows or counts outside of what the plugin draws. */
function needText(value: unknown, what: string): void {
  if (typeof value !== "string" || !value) throw new Error(`${what} is not a text`);
}

function needColors(theme: Theme): void {
  for (const [name, color] of Object.entries(theme.colors)) {
    if (!(THEME_COLORS as readonly string[]).includes(name))
      throw new Error(`the theme "${theme.name}" has a colour "${name}", which the app does not know`);
    if (!CSS.supports("color", color))
      throw new Error(`the colour "${name}" of the theme "${theme.name}" is not a CSS colour: ${color}`);
  }
}

/** Runs a plugin's entry function. Returns what removes the plugin again. An error names the plugin, and nothing of it stays. */
export function loadPlugin(plugin: Loadable, entry: Entry, origin = OWN): () => void {
  checkApi(plugin);
  const { name } = plugin;
  let loaded = true;
  const mine = new Set<Added<unknown>>();
  const adder =
    <P extends keyof Places>(place: P) =>
    (value: Places[P][number]["value"]) => {
      if (!loaded) return () => {}; // such as from a timer that the plugin did not clean up
      const added = { ...origin, plugin: name, value };
      mine.add(added);
      places.set({ ...places.get(), [place]: [...places.get()[place], added].sort(inPlace) });
      return () => {
        mine.delete(added);
        places.set({ ...places.get(), [place]: places.get()[place].filter((other) => other !== added) });
      };
    };
  const needNoOther = <T>(all: Added<T>[], same: (value: T) => boolean, what: string) => {
    if (loaded && all.some((added) => mine.has(added) && same(added.value))) throw new Error(`it has two ${what}`);
  };
  const addToolCard = adder("toolCards");
  const addPanel = adder("panels");
  const addCommand = adder("commands");
  const addTheme = adder("themes");
  const addTimelineItem = adder("timelineItems");
  const addComposerButton = adder("composerButtons");
  const addMachineSection = adder("machineSections");
  const addUpdateListener = adder("updateListeners");
  const end = (op: "stop_run" | "archive", session: string) =>
    fromHere(() => {
      needText(session, "the ID of the session");
      return window.hyperspanner.pluginEndsSession(origin.id, op, session);
    });
  const app: Hyperspanner = {
    addToolCard: (card) => {
      needText(card.tool, "the `tool` of a card");
      addToolCard(card);
    },
    addPanel: (panel) => {
      needText(panel.id, "the `id` of a panel");
      needText(panel.title, "the `title` of a panel");
      needNoOther(places.get().panels, (p) => p.id === panel.id, `panels with the ID "${panel.id}"`);
      addPanel(panel);
    },
    showPanel: (id) => {
      const panel = places.get().panels.find((added) => mine.has(added) && added.value.id === id);
      if (!panel) throw new Error(`The plugin “${name}” has no panel with the ID "${id}".`);
      setLayout({ open: true, selected: panelKey(panel) });
    },
    addCommand: (command) => {
      needText(command.name, "the `name` of a command");
      needText(command.description, "the `description` of a command");
      if (!/^[^\s/]+$/.test(command.name)) throw new Error(`the name "${command.name}" has a slash or a space`);
      if (command.key !== undefined) parseKey(command.key);
      needNoOther(places.get().commands, (c) => c.name === command.name, `commands with the name "${command.name}"`);
      addCommand(command);
    },
    addTheme: (theme) => {
      needText(theme.name, "the `name` of a theme");
      needColors(theme);
      addTheme(theme);
    },
    addTimelineItem: (item) => {
      needText(item.id, "the `id` of a timeline item");
      needNoOther(places.get().timelineItems, (i) => i.id === item.id, `timeline items with the ID "${item.id}"`);
      addTimelineItem(item);
    },
    addComposerButton: (button) => {
      needText(button.id, "the `id` of a button");
      needText(button.label, "the `label` of a button");
      needNoOther(places.get().composerButtons, (b) => b.id === button.id, `buttons with the ID "${button.id}"`);
      addComposerButton(button);
    },
    addMachineSection: (section) => {
      needText(section.id, "the `id` of a section");
      needText(section.title, "the `title` of a section");
      needNoOther(places.get().machineSections, (s) => s.id === section.id, `sections with the ID "${section.id}"`);
      addMachineSection(section);
    },
    callServer: <T>(name: string, ...args: unknown[]) =>
      fromHere(() => {
        needText(name, "the name of a function");
        return window.hyperspanner.callServerPart(origin.id, name, args) as Promise<T>;
      }),
    callMachine: <T>(on: { machine: string; wake?: boolean }, name: string, ...args: unknown[]) =>
      fromHere(() => {
        needText(on?.machine, "the ID of a machine");
        needText(name, "the name of a function");
        return window.hyperspanner.callMachinePart(origin.id, on.machine, on.wake === true, name, args) as Promise<T>;
      }),
    onUpdate: (update, missed) => addUpdateListener({ update, missed }),
    startSession: (session) =>
      fromHere(() => {
        needText(session?.machine, "the ID of the machine");
        needText(session.folder, "the folder");
        needText(session.message, "the message");
        return window.hyperspanner.pluginStartsSession(origin.id, session);
      }),
    readSession: (session, options = {}) =>
      fromHere(() => {
        needText(session, "the ID of the session");
        return window.hyperspanner.pluginReadsSession(origin.id, session, options);
      }),
    sendMessage: (session, text, { afterRun = false } = {}) =>
      fromHere(() => {
        needText(session, "the ID of the session");
        needText(text, "the message");
        return window.hyperspanner.pluginSendsMessage(origin.id, session, text, afterRun);
      }),
    stopRun: async (session) => void (await end("stop_run", session)),
    archiveSession: (session) => end("archive", session),
  };
  const remove = () => {
    loaded = false;
    const rest = Object.entries(places.get()).map(([place, all]) => [place, all.filter((added) => !mine.has(added))]);
    places.set(Object.fromEntries(rest));
  };
  let cleanup: ReturnType<Entry>;
  try {
    cleanup = entry(app);
    // A plugin in JavaScript, or one whose types nobody checked, can return anything.
    if (cleanup !== undefined && typeof cleanup !== "function")
      throw new Error("its entry function returned something other than a cleanup function");
  } catch (e) {
    remove();
    throw new Error(`The plugin “${name}” could not start: ${e instanceof Error ? e.message : e}`, { cause: e });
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

/** The app's own panels come after those of the plugins. */
export function usePanels(): Added<Panel>[] {
  const all = places.use((p) => p.panels);
  return useMemo(() => inOrder(all), [all]);
}

export const allPanels = (): Added<Panel>[] => inOrder(places.get().panels);

const inOrder = (panels: Added<Panel>[]) => [...panels.filter((p) => p.id), ...panels.filter((p) => !p.id)];

/** Whether the plugin that added this still runs, in the same version. */
export function isLoaded(added: Added<unknown>): boolean {
  return Object.values(places.get()).some((all) => (all as Added<unknown>[]).includes(added));
}

/** `key`: as `pressedKey` gives it, or null if there is none or another command has it. */
export type ActiveCommand = { added: Added<Command>; key: string | null };

/** Of the commands with one name or one key, the last one has it. */
function active(all: Added<Command>[]): ActiveCommand[] {
  const named = all.filter((c, i) => !all.slice(i + 1).some((later) => later.value.name === c.value.name));
  const keys = named.map(({ value }) => (value.key === undefined ? null : parseKey(value.key)));
  return named.map((added, i) => ({ added, key: keys.includes(keys[i] ?? null, i + 1) ? null : (keys[i] ?? null) }));
}

export const activeCommands = (): ActiveCommand[] => active(places.get().commands);

export function useCommands(): ActiveCommand[] {
  const all = places.use((p) => p.commands);
  return useMemo(() => active(all), [all]);
}

/** The last theme, as a plugin's card wins over those before it. */
export function useTheme(): Theme | undefined {
  return places.use((all) => all.themes.at(-1)?.value);
}

export function useTimelineItems(): Added<TimelineItem>[] {
  return places.use((all) => all.timelineItems);
}

export const updateListeners = (plugin: string): Added<UpdateListener>[] =>
  places.get().updateListeners.filter(({ id }) => id === plugin);

export function useComposerButtons(): Added<ComposerButton>[] {
  return places.use((all) => all.composerButtons);
}

/** The app's own come first, since they count as installed before all others. */
export function useMachineSections(): Added<MachineSection>[] {
  return places.use((all) => all.machineSections);
}
