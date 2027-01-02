// The types of the plugin API. A plugin imports them from the module `hyperspanner`.

import type { ComponentType } from "react";
import type {
  BranchChanges,
  ClientState,
  Conversation,
  ConversationItem,
  Deletion,
  FileChange,
  Item,
  ItemOf,
  JoinCommand,
  Leaving,
  Loss,
  Machine,
  MachineSize,
  MachineStatus,
  Need,
  NewProject,
  NewSession,
  Plugin,
  PluginChanges,
  PluginRequest,
  PluginState,
  Project,
  ProjectRequest,
  RepoRemote,
  ScriptOutput,
  ServerPart,
  Session,
  Setup,
  SignedInApp,
  SleepAfter,
  SSHSetup,
  Terminal,
  TerminalPlace,
  UpdateEvery,
  UpdateTimes,
} from "../../shared/api.ts";

export type {
  BranchChanges,
  Conversation,
  ConversationItem,
  Deletion,
  FileChange,
  Item,
  JoinCommand,
  Leaving,
  Loss,
  Machine,
  MachineSize,
  MachineStatus,
  Need,
  NewProject,
  NewSession,
  Plugin,
  PluginChanges,
  PluginRequest,
  PluginState,
  Project,
  ProjectRequest,
  RepoRemote,
  ScriptOutput,
  ServerPart,
  Session,
  Setup,
  SignedInApp,
  SleepAfter,
  SSHSetup,
  Terminal,
  TerminalPlace,
  UpdateEvery,
  UpdateTimes,
};
/** What the session's chat host says about it, such as its phase, its model and its queue (host/docs/protocol.md). */
export type SessionState = ClientState;
export type ToolItem = ItemOf<"tool">;

/** The version of this API. The file `plugin.json` names the one that the plugin is for. */
export const API_VERSION = 2;

/** The entry function. The function that it may return runs once the app has removed what the plugin added. */
// biome-ignore lint/suspicious/noConfusingVoidType: an entry function without a cleanup returns nothing
export type Entry = (app: Hyperspanner) => void | (() => void);

/** What a plugin can add. The app removes all of it when it reloads or removes the plugin. */
export type Hyperspanner = {
  addToolCard(card: ToolCard): void;
  addPanel(panel: Panel): void;
  /** Brings the plugin's panel with this `id` to the front, also if the person has hidden the panels. */
  showPanel(id: string): void;
  addCommand(command: Command): void;
  addTheme(theme: Theme): void;
  addTimelineItem(item: TimelineItem): void;
  addComposerButton(button: ComposerButton): void;
  addMachineSection(section: MachineSection): void;
  /**
   * Calls a function that the plugin's server part has added with `addFunction`, and returns its answer. The arguments and
   * the answer are JSON, each with at most 1 MiB. It fails with the error of the function, after a minute, or if the
   * server part does not run. If that one is still starting, the call waits for it.
   */
  callServer<T = unknown>(name: string, ...args: unknown[]): Promise<T>;
  /**
   * The same for the plugin's machine part, on the machine with this ID. If that one sleeps, the call fails, unless `wake`
   * is true: it then waits up to five minutes until the machine has started.
   */
  callMachine<T = unknown>(on: { machine: string; wake?: boolean }, name: string, ...args: unknown[]): Promise<T>;
  /**
   * Runs `listener` with each value that the plugin's server part or machine part sends with `sendUpdate`, and returns what
   * ends this. The second argument is the ID of the machine, or null for the server part.
   * Nobody keeps an update, so the app misses those that come while it is not connected. The app runs `missed` once it
   * reaches the server part again, also after a restart of that one: ask there for what the updates could have said. For a plugin without a server part,
   * it does so once it reaches the server again. It does not hear that a machine was cut off in between.
   */
  onUpdate(listener: (value: unknown, machine: string | null) => void, missed?: () => void): () => void;
  /**
   * These five are for what the plugin does by itself, and the hook `useSessions` lists the sessions. The app shows which plugin
   * started a session or sent a message, and its agent sees that a plugin wrote to it. For what the person does with the plugin, such as
   * a message that they have written in it, take the functions of the module instead.
   * This one starts a session with a first message, and returns its ID. The app does not show it on screen.
   * On each machine, a plugin can have 8 sessions of its own open. Within an hour, it can start sessions and send messages 100 times.
   * A machine that sleeps wakes up, as for the others except `readSession`. All wait while the machine is not connected.
   */
  startSession(session: NewSession): Promise<string>;
  /**
   * Returns the end of an open session's conversation, or what comes before an item. If its machine sleeps, this fails,
   * unless `wake` is true: it then waits until the machine has started.
   */
  readSession(session: string, options?: { before?: string; wake?: boolean }): Promise<Conversation>;
  /**
   * Sends a message to the agent of an open session. If the agent works, the message goes into its run, or waits for the end of the run
   * with `afterRun`. After 100 runs without a message of the person, a session takes no more.
   */
  sendMessage(session: string, text: string, options?: { afterRun?: boolean }): Promise<void>;
  /** Stops what the agent does now. */
  stopRun(session: string): Promise<void>;
  /** Returns what the person should know about the session's worktrees, if anything. It fails if work would be lost. */
  archiveSession(session: string): Promise<string[]>;
};

/**
 * Draws the calls of one of pi's tools.
 * A plugin's card wins over the app's own for the same tool. Of two plugins, the one that was installed last wins.
 */
export type ToolCard = {
  /** The tool's name, in any case, such as `bash` or `mcp__figma__get_file`. `*`: each tool that no card names. */
  tool: string;
  /** It draws the call again with each change, from the first one: until the agent has written the call, much is empty. */
  Card: ComponentType<{ item: ToolItem }>;
};

/**
 * Shows to the right of the chat, under a tab with the title. `id`: another one for each panel of the plugin.
 * The app mounts it only while it shows, also while no session is on screen.
 */
export type Panel = { id: string; title: string; Panel: ComponentType };

/**
 * Runs from the slash menu, or with its key.
 * Of two commands with one name or one key, a plugin's wins over the app's own and pi's. Of two plugins, the one that
 * was installed last wins.
 */
export type Command = {
  /** Without the slash, and without a space. */
  name: string;
  description: string;
  /**
   * Such as `Mod+Shift+K`, where `Mod` is ⌘ on a Mac and Ctrl elsewhere. The other modifiers are `Ctrl` and `Alt`.
   * The key is a letter, a digit, F1 to F12, or one with a name, such as `Enter` or `ArrowUp`.
   * A key that the text box uses itself, such as `Mod+Z`, does not run the command from there.
   */
  key?: string;
  /** `session`: the one on screen, which the slash menu always has. */
  run(session: Session | null): void | Promise<void>;
};

export const THEME_COLORS = [
  "canvas", // the background of the chat
  "side", // the background of the list of sessions
  "raised", // the background of code, output and the person's messages
  "line",
  "ink",
  "quiet", // text that matters less
  "petrol", // the accent: buttons, focus, and what is running
  "on-petrol", // text on the accent
  "amber", // warnings
  "red", // errors, and removed lines
  "green", // added lines
  "code-comment",
  "code-keyword",
  "code-string",
  "code-constant",
  "code-function",
] as const;
export type ThemeColor = (typeof THEME_COLORS)[number];

/**
 * Each colour is any CSS colour. `light-dark(…, …)` gives one for each mode. The app's own stays where one is missing.
 * The window has it while the plugin is there. Of several themes, only the last one counts, by the folders' names.
 */
export type Theme = { name: string; colors: Partial<Record<ThemeColor, string>> };

/** Shows below each item of the timeline that `after` picks. */
export type TimelineItem = {
  id: string;
  /** The app asks again after each change. `items`: the whole timeline, as far as the app has it. */
  after(item: Item, items: Item[]): boolean;
  View: ComponentType<{ item: Item }>;
};

/** Shows next to the text box. */
export type ComposerButton = {
  id: string;
  /** What the button does, for its tooltip and for screen readers. */
  label: string;
  Icon: ComponentType;
  /** `text`: what the text box holds, also if it has changed since the click. */
  run(composer: { text: string; setText(text: string): void }, session: Session): void | Promise<void>;
};

/** Shows on the page of each machine, below the app's own sections. */
export type MachineSection = {
  id: string;
  title: string;
  /** `machine`: as `listMachines` returns it. The app draws the section again after each change of it. */
  Section: ComponentType<{ machine: Machine }>;
};
