// The types of the mod API. A mod imports them from the module `hyperspanner`.

import type { ComponentType } from "react";
import type { ClientState, Item, ItemOf, Session } from "../../shared/api.ts";

export type { Item, Session };
/** What the session's chat host says about it, such as its phase, its model and its queue (host/docs/protocol.md). */
export type SessionState = ClientState;
export type ToolItem = ItemOf<"tool">;

/** The version of this API. A mod names the one that it is for. */
export const API_VERSION = 1;

/** What `mod.json` says. `entry`: the file whose default export is the entry function. */
export type Manifest = { name: string; api: number; entry: string };

/** The entry function. The function that it may return runs once the app has removed what the mod added. */
// biome-ignore lint/suspicious/noConfusingVoidType: an entry function without a cleanup returns nothing
export type Entry = (app: Hyperspanner) => void | (() => void);

/** What a mod can add. The app removes all of it when it reloads or removes the mod. */
export type Hyperspanner = {
  addToolCard(card: ToolCard): void;
  addPanel(panel: Panel): void;
  addCommand(command: Command): void;
  addTheme(theme: Theme): void;
  addTimelineItem(item: TimelineItem): void;
  addComposerButton(button: ComposerButton): void;
};

/**
 * Draws the calls of one of pi's tools.
 * A mod's card wins over the app's own for the same tool. Of two mods, the one whose folder's name comes last wins.
 */
export type ToolCard = {
  /** The tool's name, in any case, such as `bash` or `mcp__figma__get_file`. `*`: each tool that no card names. */
  tool: string;
  /** It draws the call again with each change, from the first one: until the agent has written the call, much is empty. */
  Card: ComponentType<{ item: ToolItem }>;
};

/**
 * Shows to the right of the chat, under a tab with the title. `id`: another one for each panel of the mod.
 * The app mounts it only while it shows, also while no session is on screen.
 */
export type Panel = { id: string; title: string; Panel: ComponentType };

/** Runs from the slash menu, or with its key. */
export type Command = {
  /** Without the slash. */
  name: string;
  description: string;
  /** Such as `Mod+Shift+K`, where `Mod` is ⌘ on a Mac and Ctrl elsewhere. */
  key?: string;
  /** `session`: the one on screen. */
  run(session: Session | null): void | Promise<void>;
};

export type ThemeColor =
  | "canvas" // the background of the chat
  | "side" // the background of the list of sessions
  | "raised" // the background of code, output and the person's messages
  | "line"
  | "ink"
  | "quiet" // text that matters less
  | "petrol" // the accent: buttons, focus, and what is running
  | "on-petrol" // text on the accent
  | "amber" // warnings
  | "red" // errors, and removed lines
  | "green" // added lines
  | "code-comment"
  | "code-keyword"
  | "code-string"
  | "code-constant"
  | "code-function";

/** Each colour is any CSS colour. `light-dark(…, …)` gives one for each mode. The app's own stays where one is missing. */
export type Theme = { name: string; colors: Partial<Record<ThemeColor, string>> };

/** Shows below each item of the timeline that `after` picks. */
export type TimelineItem = {
  id: string;
  /** `items`: the whole timeline, as far as the app has it. */
  after(item: Item, items: Item[]): boolean;
  View: ComponentType<{ item: Item }>;
};

/** Shows at the text box. */
export type ComposerButton = {
  id: string;
  /** What the button does, for its tooltip and for screen readers. */
  label: string;
  Icon: ComponentType;
  run(composer: { text: string; setText(text: string): void }, session: Session): void | Promise<void>;
};
