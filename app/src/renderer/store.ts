// What the window shows. The main process sends the changes, and the functions here ask it for more.

import type {
  Api,
  AppEvent,
  AppUpdate,
  Connection,
  Item,
  MachineStatus,
  Message,
  Plugin,
  PluginRequest,
  Project,
  ProjectRequest,
  Session,
  Terminal,
} from "../shared/api.ts";
import { addOlder, applyRecord, type Chat, EMPTY } from "./chat.ts";
import { toScreen } from "./components/screen.ts";
import { PluginLoader } from "./plugins/loader.ts";
import { deliverUpdate, noteReached } from "./plugins/updates.ts";
import { createState } from "./state.ts";

declare global {
  interface Window {
    hyperspanner: Api;
  }
}

export type Toast = { id: number; level: "info" | "warning" | "error"; text: string };

export type State = {
  connection: Connection;
  /** Null until the server has sent its list. */
  machines: MachineStatus[] | null;
  /** Those of all machines. Null until the first runner has sent its list. */
  sessions: Session[] | null;
  /** By the ID of the machine, the oldest first. A machine is missing until its runner has sent its list. */
  terminals: Record<string, Terminal[]>;
  /** Empty until the server has sent its list. */
  projects: Project[];
  /** The command that installs the server's version of the app, or null if this is that version. */
  appUpdate: AppUpdate | null;
  messages: Message[];
  chats: Record<string, Chat>;
  selected: string | null;
  toasts: Toast[];
  /** Whether the list of all of pi's sessions is open. */
  resuming: boolean;
  /** What the app does with a session, by its ID. It can take many minutes, and the session's other operations wait. */
  busy: Record<string, "archiving" | "restoring" | "deleting">;
  /** What the person has to know about a session since an operation on it, by its ID, until they have read it. */
  notes: Record<string, Note>;
};

export type Note = { level: "warning" | "error"; text: string };

const state = createState<State>({
  connection: { state: "connecting", error: null },
  machines: null,
  sessions: null,
  terminals: {},
  projects: [],
  appUpdate: null,
  messages: [],
  chats: {},
  selected: null,
  toasts: [],
  resuming: false,
  busy: {},
  notes: {},
});

const set = (patch: Partial<State>) => state.set({ ...state.get(), ...patch });

/** The function `pick` has to return the same value while nothing has changed: a part of the state, not a new object. */
export const useApp = state.use;

export function useChat(session: string): Chat {
  return useApp((s) => s.chats[session] ?? EMPTY);
}

export function chatOf(session: string): Chat {
  return state.get().chats[session] ?? EMPTY;
}

export const onScreen = ({ sessions, selected }: State): Session | null =>
  sessions?.find((s) => s.id === selected) ?? null;

export const sessionOnScreen = (): Session | null => onScreen(state.get());

/** The machine with this ID, unless the person has removed it. */
export const machineOf = ({ machines }: State, machine: string | undefined): MachineStatus | undefined =>
  machines?.find((m) => m.id === machine);

/** Whether the machine sleeps, or is about to be awake. */
export const sleeps = (machine: MachineStatus | undefined): boolean =>
  machine?.connection.state === "asleep" || machine?.connection.state === "waking";

/** Whether the person can go on with the machine's sessions: the app is connected to it, or wakes it. */
export const isReachable = (machine: MachineStatus | undefined): boolean =>
  machine?.connection.state === "connected" || sleeps(machine);

export const isConnected = (state: State, machine: string | undefined): boolean =>
  machineOf(state, machine)?.connection.state === "connected";

/** Where a new session starts if the person does not say: where the last one on screen was, or else where one can start. */
export function usualMachine(): MachineStatus | undefined {
  const { machines } = state.get();
  const last = localStorage.getItem(LAST_MACHINE);
  return (
    machines?.find((m) => m.id === last) ?? machines?.find((m) => m.connection.state === "connected") ?? machines?.[0]
  );
}

/** Starts a session and shows it, unless `wanted` says that the person went on with something else. */
export async function startSession(
  folder: string,
  machine = usualMachine()?.id,
  file?: string,
  wanted = () => true,
): Promise<void> {
  const on = machineOf(state.get(), machine);
  if (!on) throw new Error(machine ? "This machine is not in your list of machines." : "You have no machine yet.");
  if (!isReachable(on)) throw new Error(`The app is not connected to “${on.name}”.`);
  const id = await window.hyperspanner.startSession(on.id, folder, file);
  if (wanted()) select(id);
}

const SELECTED = "selected session";
/** The ID of the machine whose session was on screen last. */
const LAST_MACHINE = "last machine";

/** The newest list of the installed plugins, or null until the server has sent one. */
export const installed = createState<Plugin[] | null>(null);
/** What the agents ask the person for, the oldest request first. */
export const pluginRequests = createState<PluginRequest[]>([]);
/** The same for the projects that they ask to put on a machine. */
export const projectRequests = createState<ProjectRequest[]>([]);
const plugins = new PluginLoader((url) => import(/* @vite-ignore */ url));

export function listen(): void {
  window.addEventListener("error", (e) => plugins.uncaught(e.error, e.filename));
  window.addEventListener("unhandledrejection", (e) => plugins.uncaught(e.reason));
  window.hyperspanner.onEvent(receive);
  void window.hyperspanner.ready();
  select(localStorage.getItem(SELECTED), false); // the start of the app does not wake a machine
}

function receive(event: AppEvent): void {
  switch (event.type) {
    case "connection":
      set({ connection: event.connection });
      if (event.connection.state !== "connected") noteReached([]);
      break;
    case "machines":
      set({ machines: event.machines });
      break;
    case "app-update":
      set({ appUpdate: event.update });
      break;
    case "messages":
      set({ messages: event.messages });
      break;
    case "plugins":
      installed.set(event.plugins);
      plugins.update(event.plugins);
      noteReached(event.plugins);
      break;
    case "plugin-requests":
      pluginRequests.set(event.requests);
      break;
    case "plugin-update":
      deliverUpdate(event.plugin, event.value, event.machine);
      break;
    case "project-requests":
      projectRequests.set(event.requests);
      break;
    case "projects":
      set({ projects: event.projects });
      break;
    case "sessions":
      set({ sessions: event.sessions });
      break;
    case "terminals":
      set({ terminals: event.terminals });
      break;
    case "terminal":
      toScreen(event.terminal, event.rec);
      break;
    case "unreachable":
      setChat(event.session, { ...(state.get().chats[event.session] ?? EMPTY), unreachable: event.error });
      break;
    case "host": {
      const { session, rec } = event;
      if (rec.t === "toast") {
        if (!isInChat(rec.text)) toast(rec.level, rec.text);
        break;
      }
      const chat = applyRecord(state.get().chats[session] ?? EMPTY, rec);
      if (chat) setChat(session, chat);
      else void window.hyperspanner.resync(session);
    }
  }
}

function setChat(session: string, chat: Chat): void {
  set({ chats: { ...state.get().chats, [session]: chat } });
}

/** Shows the session. `open`: the person has chosen it, which wakes its machine. */
export function select(session: string | null, open = true): void {
  set({ selected: session });
  if (session) localStorage.setItem(SELECTED, session);
  else localStorage.removeItem(SELECTED);
  const machine = sessionOnScreen()?.machine;
  if (machine) localStorage.setItem(LAST_MACHINE, machine);
  void window.hyperspanner.select(session, open);
}

export function setResuming(resuming: boolean): void {
  set({ resuming });
}

const TOAST_MS = 8000;
let toasts = 0;

export function toast(level: Toast["level"], text: string): void {
  const id = ++toasts;
  set({ toasts: [...state.get().toasts, { id, level, text }] });
  setTimeout(() => closeToast(id), TOAST_MS);
}

export function closeToast(id: number): void {
  set({ toasts: state.get().toasts.filter((t) => t.id !== id) });
}

/** Shows why something that the person asked for did not work, unless the chat on screen says it already. */
export function report(e: unknown): void {
  const text = e instanceof Error ? e.message : String(e);
  if (!isInChat(text)) toast("error", text);
}

/** Whether the chat on screen shows this error: above its text box, as its last item, or at a message that was not sent. */
function isInChat(error: string): boolean {
  const session = sessionOnScreen();
  if (!session) return false;
  const { state: host, items } = chatOf(session.id);
  const last = items.at(-1);
  const shown = [
    session.running ? host?.error : null,
    last?.kind === "notice" ? last.text : last?.kind === "assistant" ? last.error : null,
    ...state.get().messages.map((m) => (m.session === session.id && m.state === "failed" ? m.error : null)),
  ];
  return shown.some((text) => text?.includes(error));
}

/** Without a note, the session has none any more. */
export function setNote(session: string, note?: Note): void {
  const { [session]: _, ...others } = state.get().notes;
  set({ notes: note ? { ...others, [session]: note } : others });
}

async function whileBusy<T>(session: string, what: State["busy"][string], run: () => Promise<T>): Promise<T> {
  set({ busy: { ...state.get().busy, [session]: what } });
  try {
    return await run();
  } finally {
    const { [session]: _, ...others } = state.get().busy;
    set({ busy: others });
  }
}

/** Starts the session's host. `before`: warnings that the person has to see too. */
export async function openSession(session: string, before: string[] = []): Promise<void> {
  const warnings = [...new Set([...before, ...(await window.hyperspanner.sessionOp("open", session))])];
  setNote(session, warnings.length ? { level: "warning", text: warnings.join("\n\n") } : undefined);
}

type Named = Pick<Session, "id" | "title">;

/** `what`: what did not work. The whole error stays at the session, since it can have the output of a script. */
function keepError({ id, title }: Named, what: string, e: unknown, warnings: string[] = []): void {
  setNote(id, { level: "error", text: [e instanceof Error ? e.message : String(e), ...warnings].join("\n\n") });
  toast("error", `“${title ?? "New session"}” ${what}.`);
}

export async function archiveSession(session: Named): Promise<void> {
  const { id } = session;
  if (state.get().busy[id]) return;
  setNote(id);
  try {
    const warnings = await whileBusy(id, "archiving", () => window.hyperspanner.archiveSession(id));
    if (!warnings?.length) return;
    setNote(id, { level: "warning", text: warnings.join("\n\n") }); // it shows in the list of archived sessions
    toast(
      "warning",
      `“${session.title ?? "New session"}” is archived, with a warning in the list of archived sessions.`,
    );
  } catch (e) {
    keepError(session, "is not archived", e);
  }
}

/** Restores an archived session, and opens it. `wanted`: whether the person still waits for it. Then it also shows it. */
export async function restoreSession(session: Named, wanted: () => boolean): Promise<void> {
  const { id } = session;
  if (state.get().busy[id]) return;
  setNote(id);
  let warnings: string[] | null = null;
  try {
    await whileBusy(id, "restoring", async () => {
      warnings = await window.hyperspanner.sessionOp("restore", id);
      if (wanted()) select(id);
      else toast("info", `“${session.title ?? "New session"}” is back in the list.`);
      await openSession(id, warnings);
    });
  } catch (e) {
    keepError(session, warnings ? "is back in the list, but did not open" : "is not restored", e, warnings ?? []);
  }
}

/** Deletes an archived session for good, if the person says yes. */
export async function deleteArchivedSession(session: Named): Promise<void> {
  const { id } = session;
  if (state.get().busy[id]) return;
  try {
    const deleted = await whileBusy(id, "deleting", () => window.hyperspanner.deleteArchivedSession(id));
    if (deleted) setNote(id);
  } catch (e) {
    keepError(session, "is not deleted", e);
  }
}

const loading = new Set<string>();

export async function loadOlder(session: string): Promise<void> {
  const chat = state.get().chats[session];
  const before = chat?.items[0]?.id;
  if (!before || !chat.hasOlder || chat.behind || loading.has(session)) return;
  loading.add(session);
  try {
    const page = (await window.hyperspanner.hostOp(session, "history", { before })) as {
      items: Item[];
      hasOlder: boolean;
    };
    const now = state.get().chats[session];
    if (now && now.host === chat.host) setChat(session, addOlder(now, before, page));
  } catch {
    // The connection ended. The list asks again when the person scrolls there again.
  } finally {
    loading.delete(session);
  }
}
