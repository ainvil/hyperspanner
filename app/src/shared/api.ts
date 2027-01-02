// What the window and the main process say to each other.

import type { ClientState } from "../../../host/src/chat.ts";
import type { SavedList, SavedSession } from "../../../host/src/saved.ts";
import type { SessionRef } from "../../../host/src/sender.ts";
import type { WireItem } from "../../../host/src/timeline.ts";

export type { ClientState, SavedList, SavedSession };

/** The same type, with the `id` of a `Session` wherever a host names a session by its pair of IDs. */
type WithAppIds<T> = T extends SessionRef ? string : { [K in keyof T]: WithAppIds<T[K]> };
export type Item = WithAppIds<WireItem>;
export type ItemOf<K extends Item["kind"]> = Extract<Item, { kind: K }>;

/**
 * A session in the list of a runner (runner/docs/protocol.md). `id`: names the session over all machines.
 * `machine`: the machine's ID. `created`: as an ISO time. A runner that has not updated itself yet does not send it.
 * `project`: the name of the folder in `~/projects` that `folder` is or lies in. An older runner does not send it.
 */
export type Session = {
  id: string;
  machine: string;
  /** As in "2027-01-31T12:00:00Z". There is no time of its last activity. */
  created?: string;
  folder: string;
  project?: string;
  /** Nobody has closed it. */
  open: boolean;
  /** Its chat host runs, whether the agent works or not. */
  running: boolean;
  title: string | null;
  /**
   * What its agent does, such as "idle" while it waits for a message, or "working". It is null without a chat host.
   * host/docs/protocol.md has them all, as the `phase` of `ChatState`.
   */
  phase: string | null;
  file: string | null;
  /** A question of one of pi's extensions waits for an answer. */
  asks: boolean;
  /** The ID of the session that started it, or null if the person did. An older runner does not send it. */
  startedBy?: string | null;
  /** The ID of the plugin that started it, or null if none did. */
  startedByPlugin?: string | null;
  /** Whether the chat host keeps the agent from editing files in a main checkout. An older runner does not send it. */
  guard?: boolean;
  /** Those that are there, the oldest first. An older runner does not send them. */
  worktrees?: Worktree[];
  /** The app has asked for the session's host, which can first have to wait for its machine to start. */
  opening?: boolean;
};

/**
 * A terminal that runs on a machine (runner/docs/protocol.md). `id`: names it over all machines. `machine`: the machine's
 * ID. `folder`: the one in which it started. `session`: the `id` of the one that the person opened it from, if they did.
 * `created`: as an ISO time.
 */
export type Terminal = { id: string; machine: string; folder: string; session?: string; created: string };

/** Where a terminal starts: in a folder of a machine, or where the agent of a session runs its commands. */
export type TerminalPlace = { machine: string; folder: string } | { session: string };

/**
 * What a terminal sends. `reset`: clear all before this `data`. `seen`: another window answers, or has answered, the
 * questions of programs in this data.
 */
export type TerminalRecord =
  { t: "size"; cols: number; rows: number } | { t: "output"; reset?: boolean; seen?: boolean; data: Uint8Array };

/** What a window sends to a terminal. `ack`: it has shown so many more bytes of the output. */
export type TerminalInput =
  { t: "input"; text: string } | { t: "size"; cols: number; rows: number } | { t: "ack"; bytes: number };

/** What a plugin gives to start a session. `machine`: its ID. `model`: as in "anthropic/claude-opus-4-5", or pi's default without one. */
export type NewSession = { machine: string; folder: string; message: string; title?: string; model?: string };

/**
 * A part of a session's conversation, without what the agent thinks and without the output of tools. `question`: what the
 * session asks the person now. `items`: the oldest first. `hasOlder`: `before` gets the ones before them.
 */
export type Conversation = {
  title: string | null;
  phase: string | null;
  question: string | null;
  items: ConversationItem[];
  hasOlder: boolean;
};

/**
 * `created`: as an ISO time. `text`: for a tool, the title of the call. `status`: of a tool. `from`: who sent a message of the
 * kind "user", if not the person, which is the title of a session or the ID of a plugin.
 */
export type ConversationItem = {
  id: string;
  kind: "user" | "assistant" | "tool" | "notice";
  created: string;
  text: string;
  status?: string;
  error?: string;
  from?: string;
  fromSessionId?: string;
  fromPlugin?: string;
};

/** `checkout`: the repo's main checkout. `branch`: the one that the worktree is on now, or empty if it is on none. */
export type Worktree = { checkout: string; path: string; branch: string };

/** An archived session, which is not in the list of sessions. `archived`: when archiving began, as an ISO time. */
export type ArchivedSession = Pick<Session, "id" | "machine" | "folder" | "title"> & {
  archived: string;
  worktrees: { checkout: string; branch: string; commit: string }[];
};

/** Work in a worktree that archiving would lose. `problem`: why the runner could not look into it, or empty. */
export type LostWork = { path: string; changes: string[]; commits: string[]; problem: string };

/** An installed plugin in the server's list (server/docs/protocol.md), which has the plugin that was installed last at its end. */
export type Plugin = {
  id: string;
  name: string;
  api: number;
  /** Names the last build of its app part that worked. Null if there is none, as for a plugin without an app part, or if it is off. */
  hash: string | null;
  /** When that build came, as an ISO time. */
  changed: string | null;
  /** Why there is no build of the files in the linked folder as they are now. */
  error: string | null;
  /** When the plugin was installed, as an ISO time. */
  created: string;
  /**
   * The linked folder and the ID of its machine, or null without a link. The server builds the folder after each saved
   * change, and that build runs in place of any other.
   */
  machine: string | null;
  folder: string | null;
  /** Without a link, the plugin goes on with what the branch `main` has, or with the last build of an old mod. */
  stays: boolean;
  /** The person has turned the plugin off, so no part of it runs. */
  off: boolean;
  /** How its server part is, which runs in the plugin host beside the server. Null if it has none, or if the plugin is off. */
  server: ServerPart | null;
  /** Whether its machine part can run, or waits for the person's yes. Null if it has none, or if the plugin is off. */
  machinePart: "asks" | "allowed" | null;
  /** The same for its part for the agent: skills, extensions and prompts that pi has in each session. */
  agentPart: "asks" | "allowed" | null;
};

/**
 * `asks`: it waits for the person's yes. `no_host`: no plugin host has joined the server yet. `error`: why its program has
 * ended, after which it starts again by itself.
 */
export type ServerPart = {
  state: "asks" | "no_host" | "not_connected" | "starting" | "running" | "failed";
  error: string;
};

/** A commit on `main` that changed the plugin (server/docs/protocol.md). `current`: `main` has the same files now. */
export type PluginState = { commit: string; time: string; author: string; text: string; current: boolean };

/**
 * What would change on the branch `main`, which is at the commit `main` now, or empty. `to` is the hash of the linked
 * folder's source, or the commit of an earlier state, which is then in `state`.
 */
export type PluginChanges = {
  main: string;
  to: string;
  state: PluginState | null;
  files: FileChange[];
  packages: PackageChange[];
  /** What the plugin has after the change. */
  parts: ("app" | "server" | "machine" | "agent")[];
  /** Why this cannot be done, or empty. */
  problem: string;
};

/**
 * A file that differs. `hidden`: its content differs, but `diff` is empty, since it is no text or too long. `kind` is empty for
 * a plain file, and otherwise "program", "link" or "module", or says what it was and is, as in "file → program". Only the changes
 * of a branch have it.
 */
export type FileChange = {
  path: string;
  change: "added" | "removed" | "changed";
  diff: string;
  hidden: boolean;
  kind: string;
};

/** A package from npm that differs in the lock file. A version is empty on the side that lacks it. */
export type PackageChange = { name: string; before: string; after: string };

/**
 * What an agent asks the person for, and what runs only after their yes: that `main` moves to the `commit` of a `branch`, or
 * the link of a `folder` on its machine, for which the `session` asks. `asked`: as an ISO time.
 *
 * What somebody has pushed to the repo's remote asks in the same way, with a branch. Then `machine` is empty, and `machineName` is
 * the host of the remote.
 */
export type PluginRequest = { machine: string; machineName: string; asked: string } & (
  | { branch: string; commit: string; folder?: undefined }
  | { folder: string; session: string; title: string; branch?: undefined }
);

/**
 * What an agent asks the person for: that a `project` comes to the machine with the ID `machine` and this name, which can then read the project's
 * secrets. `by`: the session that asks, with the ID and the name of its own machine. `asked`: as an ISO time.
 */
export type ProjectRequest = {
  project: string;
  machine: string;
  machineName: string;
  asked: string;
  by: { machine: string; machineName: string; session: string; title: string };
};

/** The repo on another server, such as GitHub, to which `main` goes too. The times are ISO times. */
export type RepoRemote = {
  address: string;
  /** When the server last saw what the remote has, or null. */
  looked: string | null;
  /** When the server last pushed there, or null. */
  pushed: string | null;
  /** The remote has the same `main`, as of the last look. */
  current: boolean;
  /** Why the last try failed, or what the person has to do, or empty. */
  problem: string;
  /** Whether the remote has commits that wait for the person's yes, or have got a no. Empty if there are none. */
  request: "asks" | "refused" | "";
};

/** What the yes to a branch would change on `main`, which is at the commit `main` now, or empty. */
export type BranchChanges = {
  branch: string;
  commit: string;
  main: string;
  /** Who made the commit, and why, as they wrote it. */
  author: string;
  text: string;
  /** The machine that pushed the branch, or the host of the remote. */
  machineName: string;
  /** All files of the repo that differ. */
  files: FileChange[];
  /** `parts`: what the plugin has after the change. */
  plugins: {
    id: string;
    change: FileChange["change"];
    parts: PluginChanges["parts"];
    packages: PackageChange[];
  }[];
  /** `repos`: those after the change, or null if they stay or the project goes. `scripts`: those that differ. */
  projects: {
    name: string;
    change: FileChange["change"];
    repos: string[] | null;
    scripts: { name: string; change: FileChange["change"] }[];
  }[];
  /** Why the person cannot say yes, or empty. */
  problem: string;
};

/**
 * A project in the server's list (server/docs/protocol.md), which is in the order of the names. `folders`: the name of the
 * folder of each of its repos. `size`: that of a new machine for it, or null if its `project.json` has none.
 * `machine`: the ID of the one that it is on. `machines`: the IDs of all that have or had it. `setup`: how far it is set
 * up on its machine, or null if that one has not said it. `updateEvery`: null if it follows the time for all projects.
 * `leaving`: how far it is on its way off its machine.
 */
export type Project = {
  name: string;
  repos: string[];
  folders: string[];
  size: MachineSize | null;
  machine: string | null;
  machines: string[];
  setup: Setup | null;
  updateEvery: UpdateEvery | null;
  leaving: Leaving | null;
};
/**
 * How far a project is set up, or what a machine needs before all projects. `step`: the one that runs or has failed.
 * `error`: why, with the end of its output. `ran`: when a setup or an update has worked last. `waitsSince`: since when an
 * automatic update waits for the agents on the machine. Both are ISO times.
 */
export type Setup = {
  state: "waiting" | "running" | "failed" | "done";
  step?: "fetch" | "clone" | "setup" | "update" | "teardown" | "looking" | "deleting";
  error?: string;
  ran?: string;
  waitsSince?: string;
  outOfDate: boolean;
};
/** The days between two automatic updates. */
export type UpdateEvery = number | "never";
/** The times of all `projects` and of the folder `personal`, which follows that of the projects with null. */
export type UpdateTimes = { projects: UpdateEvery; personal: UpdateEvery | null };
/**
 * While the step is `asking`, the person has not confirmed the `loss` yet, and the project stays in use. `skip`: it leaves
 * without its script `teardown`. `error`: why the last step has failed.
 */
export type Leaving = {
  id: string;
  step: "looking" | "asking" | "teardown" | "deleting" | "failed";
  skip?: boolean;
  loss: Loss | null;
  error?: string;
};
/** What the person fills in. `setup`: the script, or empty for none. `size`: null if no machine is made for it. */
export type NewProject = { name: string; repos: string[]; setup: string; size: MachineSize | null };
/** The end of what the script of a `step` has printed, which runs or has run last. Both are empty if none has run. */
export type ScriptOutput = { step: string; output: string };

/** The server has the app in another `version`, which the command installs. */
export type AppUpdate = { version: string; command: string };

/** The app's connection to the server. */
export type Connection =
  /** `error`: why the last try failed. */
  | { state: "connecting"; error: string | null }
  | { state: "connected" }
  | { state: "no-server"; file: string; problem: string } // the settings file that has to name it, and what is wrong
  /** `signingIn`: the app waits for the browser. `problem`: why the last sign-in ended or did not work. */
  | { state: "signed-out"; server: string; signingIn: boolean; problem: string | null }
  /** The server speaks another version of its protocol than the app. The command updates the app. */
  | { state: "wrong-version"; version: number; app: number; appInstallCommand: string };

/** The app's connection to the runner of one machine, which goes through the server. */
export type MachineConnection =
  | { state: "connecting"; error: string | null }
  | { state: "updating" } // the runner restarts for an update, and the app connects again
  | { state: "asleep" } // the server has shut it down, and starts it again once somebody needs it
  | { state: "waking" }
  | { state: "connected" }
  /** The same for the runner's protocol. The commands update the app, and the runner on the machine. */
  | {
      state: "wrong-version";
      version: number;
      app: number;
      appInstallCommand: string;
      runnerInstallCommand: string;
    };

/**
 * One of the person's machines, and how the app is connected to it. `asks`: its deletion waits for the person's answer.
 * `setup`: how far it is with what comes before all projects, or null if its runner has not said it.
 * `web`: the form of its web addresses, with `{port}` in place of the port, or null if the server has none.
 */
export type MachineStatus = {
  id: string;
  name: string;
  asks: boolean;
  setup: Setup | null;
  web: string | null;
  connection: MachineConnection;
};

/**
 * A message that has no good answer yet. The app sends a `waiting` one by itself.
 * `unknown`: its chat host ended before it answered, so the message may not have arrived.
 */
export type Message = Content & { id: string; session: string } & MessageState;
/** `followUp`: pi gets it after the run. Without it, the message steers the run, or starts one. */
export type Content = { text: string; followUp?: boolean; pictures?: Picture[] };
/** A picture of a message: a file of the app's outbox, or an attachment that the host has already, by its path there. */
export type Picture = { file: string } | { path: string };
/** A picture that the window adds to a message. */
export type NewPicture = { type: string; bytes: Uint8Array } | { path: string };
export type MessageState = { state: "waiting" } | { state: "unknown" } | { state: "failed"; error: string };

/**
 * A machine on the server. `created`: when the person added it, as an ISO time.
 * `sameKey`: the server has just refused a second runner with the key of this one, as after a VM was cloned.
 * `unusedToken`: a runner can still join with the token that the person got last.
 * `reachesOthers`: its agents may manage the person's other machines and the sessions there.
 * `update`: its runner updates itself to this version of the server, or could not, for the reason in `error`.
 */
export type Machine = {
  id: string;
  name: string;
  created: string;
  connected: boolean;
  sameKey: boolean;
  unusedToken: boolean;
  reachesOthers: boolean;
  update: { version: string; error?: string } | null;
  // The server's protocol says more about these. All but the `setup` are null for a machine that joined with a command.
  /** The program that has created it. */
  backend: string | null;
  size: MachineSize | null;
  wanted: "running" | "stopped" | null;
  state: "creating" | "joining" | "running" | "stopped" | "gone" | null;
  /** Why the last action failed. */
  error: string | null;
  /** The machine's own time, or null if it follows the one for all machines. */
  sleepAfter: SleepAfter | null;
  /** What keeps it awake, or null if the server does not know it. */
  needs: Need[] | null;
  deletion: Deletion | null;
  /** How far the machine is with what comes before all projects, also for one that has joined with a command. */
  setup: Setup | null;
};
export type MachineSize = { cpus: number; memoryMiB: number; diskGiB: number };
/** How long after its last use a machine goes to sleep, in minutes. */
export type SleepAfter = number | "never";
/**
 * `session`: the `id` of a `Session`. The runner's protocol lists the kinds, and what the `text` says for each. The
 * server adds the kind `web`, whose `text` is a web address.
 */
export type Need = { kind: string; session?: string; text?: string };
/**
 * How far the deletion of a machine is. While it is `asking`, the person has not confirmed the `loss` yet. `by`: the
 * agent that asked for it. In the step `checking`, the server looks for what would be lost, before it asks the person
 * for that agent. In these two steps, the machine goes on as before.
 */
export type Deletion = {
  id: string;
  step: "checking" | "looking" | "asking" | "archiving" | "deleting";
  loss: Loss | null;
  by?: Asker;
};
/** The `session` of an agent on a `machine`, with the names that they had as it asked. The `title` can be empty. */
export type Asker = { machine: string; machineName: string; session: string; title: string };
/** What would be lost with a machine (server/docs/protocol.md). */
export type Loss = {
  /** Why nobody could look at the machine, or empty. */
  unchecked: string;
  /** The server cannot delete the machine, and only takes it from the list. */
  forgets: boolean;
  sessions: { id: string; title: string | null; work: LostWork[]; transcript: boolean; problem: string }[];
  repos: LostWork[];
};
/** A machine that was deleted, with the sessions that were archived before. `removed`: as an ISO time. */
export type DeletedMachine = { id: string; name: string; removed: string; sessions: ArchivedSession[] };
/** One of the person's signed-in apps. `used`: when it was connected last. `self`: it is this app. */
export type SignedInApp = { id: string; name: string; created: string; used: string; self: boolean };
/**
 * What the person runs on a machine to install its runner and to join it. The command has a token, which works once and
 * for ten minutes. `machine`: its ID.
 */
export type JoinCommand = { machine: string; command: string };

/**
 * SSH from this computer to the person's machines. `on`: the `line` is in their `~/.ssh/config`. `hosts`: the name of each
 * machine for SSH, by the machine's ID, once the server has sent them.
 */
export type SSHSetup = { on: boolean; line: string; hosts: Record<string, string> };

export type SessionOp = "open" | "close" | "remove" | "restore";

/** A record of a chat host, as far as the window reads it (host/docs/protocol.md). */
export type HostRecord =
  | { t: "welcome"; host: { pid: number; startedAt: number } }
  | { t: "snapshot"; seq: number; state: ClientState; items: Item[]; hasOlder: boolean }
  | { t: "patch"; seq: number; state: Partial<ClientState>; upsert: Record<string, unknown>[]; remove: string[] }
  | { t: "refused"; reason: string }
  | { t: "toast"; level: "info" | "warning" | "error"; text: string }
  | { t: "bye"; reason: string };

/** What the main process tells the window. */
export type AppEvent =
  | { type: "connection"; connection: Connection }
  /** In the order in which the person added them. */
  | { type: "machines"; machines: MachineStatus[] }
  /** The sessions of all machines, the oldest first. A machine that is cut off keeps those of its last list. */
  | { type: "sessions"; sessions: Session[] }
  /** By the ID of the machine, the oldest first. A machine is missing until its runner has sent its list. */
  | { type: "terminals"; terminals: Record<string, Terminal[]> }
  /** From a terminal that the window shows. */
  | { type: "terminal"; terminal: string; rec: TerminalRecord }
  /** The command that installs the server's version of the app, or null if this is that version. */
  | { type: "app-update"; update: AppUpdate | null }
  | { type: "plugins"; plugins: Plugin[] }
  /** Those that wait for the person, the oldest one first. */
  | { type: "plugin-requests"; requests: PluginRequest[] }
  | { type: "projects"; projects: Project[] }
  /** Those that wait for the person, the oldest one first. */
  | { type: "project-requests"; requests: ProjectRequest[] }
  /** The server part of this plugin has sent the `value`, or its machine part on the `machine` with this ID. */
  | { type: "plugin-update"; plugin: string; value: unknown; machine: string | null }
  | { type: "messages"; messages: Message[] }
  | { type: "unreachable"; session: string; error: string }
  | { type: "host"; session: string; rec: HostRecord };

/** All that the window can do: `window.hyperspanner`. */
export type Api = {
  /** Opens the server's login page in the browser. How it goes comes as the `connection`. */
  signIn(): Promise<void>;
  endSignIn(): Promise<void>;
  /** Asks for the current state, which comes as events. The window calls it once it listens. */
  ready(): Promise<void>;
  onEvent(listener: (event: AppEvent) => void): void;
  /**
   * Names the session on screen: the app is attached to that one. `open`: the person has opened it, which wakes its
   * machine.
   */
  select(session: string | null, open?: boolean): Promise<void>;
  /** The person uses the session, such as with a key or a click, which keeps its machine awake for a while. */
  use(session: string): Promise<void>;
  /** Asks for the session's snapshot again, after a record was missed. */
  resync(session: string): Promise<void>;
  /**
   * Starts a session in a folder of the machine, and returns its ID. `file`: the saved session to go on with. It fails
   * with the runner's error text. While there is no connection to the machine, it waits for one. A machine that sleeps
   * wakes up for it.
   */
  startSession(machine: string, folder: string, file?: string): Promise<string>;
  /** Fails and waits in the same way. Returns warnings for the person, which only `open` and `restore` can have. */
  sessionOp(op: SessionOp, session: string): Promise<string[]>;
  /**
   * Archives the session, which can take many minutes, and returns warnings for the person. If work would be lost, it
   * asks the person in a dialog of the system first, and returns null after a no.
   */
  archiveSession(session: string): Promise<string[] | null>;
  /**
   * The archived sessions of the machine, the one that was archived last first. Without a connection to the machine, they
   * come from the server's last list.
   */
  archivedSessions(machine: string): Promise<ArchivedSession[]>;
  /** Asks the person in a dialog of the system, and then deletes the archived session for good. Returns whether it did. */
  deleteArchivedSession(session: string): Promise<boolean>;
  /** Turns the guard of the main checkouts on or off for a session. */
  setGuard(session: string, on: boolean): Promise<void>;
  /**
   * All of pi's sessions on the machine that have the words of `query`. The machine keeps what it read until
   * `closeSavedSessions`. `refresh`: look for new ones first. While there is no connection, it waits for one.
   */
  savedSessions(machine: string, query: string, refresh: boolean): Promise<SavedList>;
  closeSavedSessions(machine: string): Promise<void>;
  /** Starts a terminal, and returns its ID. It fails and waits as `startSession` does, and wakes the machine too. */
  openTerminal(place: TerminalPlace): Promise<string>;
  /** Ends the terminal and all that runs in it. */
  closeTerminal(terminal: string): Promise<void>;
  /**
   * The window shows this terminal from now on, or no longer. While it does, it gets the terminal's records, each time
   * from a `reset` on that begins the last part of the output. After a lost connection, they come again by themselves.
   */
  showTerminal(terminal: string, shows: boolean): Promise<void>;
  /** Without a connection to the terminal, this gets lost: a command must not run later than the person expects. */
  toTerminal(terminal: string, rec: TerminalInput): Promise<void>;
  /** Opens a link that a program in the terminal has printed. One to a port of `localhost` leads to the terminal's machine. */
  openTerminalLink(terminal: string, url: string): Promise<void>;
  /**
   * Any operation of the session's host but `send`. While the app attaches to the selected session, it waits. It fails
   * if the connection ends. An answer to a question wakes the session's machine, and waits until the host is there.
   */
  hostOp(session: string, op: string, args?: Record<string, unknown>): Promise<unknown>;
  send(session: string, message: { text: string; followUp?: boolean; pictures?: NewPicture[] }): Promise<void>;
  /** Sends a failed or unknown message as a new one. */
  sendAgain(message: string): Promise<void>;
  discard(message: string): Promise<void>;

  // The person's machines and apps. Without a server in the settings, all of these fail. Where the person has to say yes in a dialog of
  // the system, a no changes nothing, and gives null or false.
  listMachines(): Promise<Machine[]>;
  /** Asks the person. */
  addMachine(name: string): Promise<JoinCommand | null>;
  renameMachine(machine: string, name: string): Promise<void>;
  /** Lets the agents of a machine manage the sessions on the person's other machines, or no longer. Asks the person before it lets them. */
  letReachOthers(machine: string, allowed: boolean): Promise<boolean>;
  /** Asks the person. The machine's runner stays connected until another one joins with the new token. */
  newJoinCommand(machine: string): Promise<JoinCommand | null>;
  /** Has the machine's runner try an update again that has failed. */
  updateMachine(machine: string): Promise<void>;
  /** Asks the person. */
  removeMachine(machine: string): Promise<boolean>;
  /** Asks the person, and then has the server create the machine, which takes a while. Returns whether it does. */
  createMachine(name: string, size: MachineSize): Promise<string | null>;
  /** Starts a machine that the server has created, or has the server try again what has failed. */
  startMachine(machine: string): Promise<void>;
  /** Shuts it down, whatever runs there. */
  stopMachine(machine: string): Promise<void>;
  /**
   * Deletes a machine that the server has created, in steps (server/docs/protocol.md). Asks the person before the first
   * one, and again with the whole loss if the deletion is `asking`.
   */
  deleteMachine(machine: string): Promise<boolean>;
  /** Gives up the deletion of a machine. */
  keepMachine(machine: string): Promise<void>;
  /** When the machines go to sleep that have no time of their own. */
  sleepAfter(): Promise<SleepAfter>;
  setSleepAfter(after: SleepAfter): Promise<void>;
  /** Null: the machine follows the time for all machines. */
  setMachineSleepAfter(machine: string, after: SleepAfter | null): Promise<void>;
  /** The machines that were deleted and have archived sessions, the one that was deleted last first. */
  deletedMachines(): Promise<DeletedMachine[]>;
  sshSetup(): Promise<SSHSetup>;
  /** Asks the person, and then gives each machine a name for the programs on this computer that use SSH. */
  setUpSSH(): Promise<boolean>;
  /** Asks the person, and then takes that back. */
  undoSSH(): Promise<boolean>;
  listApps(): Promise<SignedInApp[]>;
  /** Asks the person. */
  removeApp(app: string): Promise<boolean>;

  // The plugins on the server. The list comes as an event. The person has to say yes in a dialog of the system to each of these
  // that returns a boolean.
  /** Installs the plugin in a folder of a connected machine. The name of the folder is its ID. */
  linkPlugin(machine: string, folder: string): Promise<boolean>;
  /** Links the plugin to another folder. Its last build stays until that folder has one. */
  movePlugin(plugin: string, machine: string, folder: string): Promise<boolean>;
  /** Ends the link. The plugin goes on only if `main` has it, or if it is an old mod: see `stays`. */
  unlinkPlugin(plugin: string): Promise<boolean>;
  removePlugin(plugin: string): Promise<boolean>;
  /** Lets the plugin's server part run: as it is now, and with each later change until the link ends. */
  allowServerPart(plugin: string): Promise<boolean>;
  /** The same for its machine part, on all machines of the person. */
  allowMachinePart(plugin: string): Promise<boolean>;
  /** The same for its part for the agent, in the sessions on all machines of the person. */
  allowAgentPart(plugin: string): Promise<boolean>;
  /** The earlier states of the plugin on `main`, the newest one first. */
  pluginHistory(plugin: string): Promise<PluginState[]>;
  /** What publishing the linked folder would change, or going back to the state with this commit. */
  pluginChanges(plugin: string, commit?: string): Promise<PluginChanges>;
  /** Commits the linked folder to `main`. Fails if anything has changed since the person saw these changes. */
  publishPlugin(plugin: string, seen: Pick<PluginChanges, "main" | "to">): Promise<boolean>;
  /** Gives the plugin its earlier files on `main`, and ends its link. Fails as `publishPlugin` does. */
  goBackWithPlugin(plugin: string, seen: Pick<PluginChanges, "main" | "to">): Promise<boolean>;
  /** What the yes to this branch would change. */
  branchChanges(branch: string): Promise<BranchChanges>;
  /** Moves `main` to the branch's commit. Fails if the branch or `main` has changed since the person saw these changes. */
  acceptBranch(branch: string, seen: Pick<BranchChanges, "commit" | "main">): Promise<boolean>;
  /** Says no to this commit of the branch, without a question. The agents learn of it, and the next push asks again. */
  refuseBranch(branch: string, commit: string): Promise<void>;
  /** The remote of the person's repo, or null. */
  repoRemote(): Promise<RepoRemote | null>;
  /** Has the server push `main` to this address, now and after each change. The person has to say yes. */
  setRepoRemote(address: string): Promise<boolean>;
  /** Ends that. The remote keeps what it has. */
  removeRepoRemote(): Promise<boolean>;
  /** Has the server fetch from the remote and push to it now, without a question. Returns how the remote is after that. */
  syncRepoRemote(): Promise<RepoRemote | null>;
  /** Answers the request for a link of this folder. Only a yes asks the person in a dialog. */
  answerLinkRequest(machine: string, folder: string, yes: boolean): Promise<boolean>;
  /** Stops the plugin in all apps and on the server, without a question. */
  turnPluginOff(plugin: string): Promise<void>;
  turnPluginOn(plugin: string): Promise<boolean>;
  /** The end of what the server part has printed, or the machine part on the machine with this ID. It needs no yes. */
  pluginLog(plugin: string, machine?: string): Promise<string>;
  /**
   * Calls a function of the plugin's server part, and returns its answer. It fails with the function's own error, or after
   * a minute. It needs no yes.
   */
  callServerPart(plugin: string, name: string, args: unknown[]): Promise<unknown>;
  /** The same for its machine part on a machine. With `wake`, it first waits until a machine that sleeps has started. */
  callMachinePart(plugin: string, machine: string, wake: boolean, name: string, args: unknown[]): Promise<unknown>;

  // The person's projects. The list comes as an event. Those that return a boolean ask the person in a dialog of the system.
  /**
   * Commits a new project to `main`, and puts it on a machine. With null, the server creates one of the project's `size`,
   * with the project's name.
   */
  addProject(project: NewProject, machine: string | null): Promise<boolean>;
  /** Puts a project that is on no machine on this one, or with null on a new one. */
  placeProject(project: string, machine: string | null): Promise<boolean>;
  /** Answers the request to put this project on this machine. Only a yes asks the person in a dialog. */
  answerProjectRequest(project: string, machine: string, yes: boolean): Promise<boolean>;
  /**
   * Takes a project off its machine, in steps (server/docs/protocol.md). Asks the person before the first one, and again
   * with the whole loss if the project's `leaving` is `asking`. `skip`: without its script `teardown`.
   */
  takeProjectOff(project: string, skip?: boolean): Promise<boolean>;
  /** Has the project stay on its machine after all. */
  keepProject(project: string): Promise<void>;
  /** Runs the project's scripts now, which wakes its machine. */
  updateProject(project: string): Promise<void>;
  /** The same for the scripts in `personal/` on a machine. */
  updatePersonal(machine: string): Promise<void>;
  updateTimes(): Promise<UpdateTimes>;
  setUpdateTimes(times: Partial<UpdateTimes>): Promise<void>;
  /** Null: the project follows the time for all projects. */
  setProjectUpdates(project: string, every: UpdateEvery | null): Promise<void>;
  /** Asks the machine of the project, which has to be awake. */
  projectOutput(project: string): Promise<ScriptOutput>;
  /** The same for the scripts in `personal/` on a machine. */
  personalOutput(machine: string): Promise<ScriptOutput>;

  /**
   * These four are for what a plugin does and not the person: the runner holds the plugin to its limits, and the session
   * shows which plugin it was. They wait for a connection to the machine, and wake it unless their comment says otherwise.
   * This one starts a session, sends its first message, and returns its ID.
   */
  pluginStartsSession(plugin: string, session: NewSession): Promise<string>;
  /** Without `wake`, it fails if the machine sleeps or falls asleep before the answer. */
  pluginReadsSession(
    plugin: string,
    session: string,
    options: { before?: string; wake?: boolean },
  ): Promise<Conversation>;
  pluginSendsMessage(plugin: string, session: string, text: string, afterRun: boolean): Promise<void>;
  /** Stops the run of the session's agent, or archives the session. Returns warnings, which only `archive` can have. */
  pluginEndsSession(plugin: string, op: "stop_run" | "archive", session: string): Promise<string[]>;
};
