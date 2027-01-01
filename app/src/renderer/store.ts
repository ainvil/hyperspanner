// What the window shows. The main process sends the changes, and the functions here ask it for more.

import type { Api, AppEvent, AppUpdate, Connection, Item, Message, Mod, Session } from "../shared/api.ts";
import { addOlder, applyRecord, type Chat, EMPTY } from "./chat.ts";
import { ModLoader } from "./mods/loader.ts";
import { createState } from "./state.ts";

declare global {
  interface Window {
    hyperspanner: Api;
  }
}

export type Toast = { id: number; level: "info" | "warning" | "error"; text: string };

export type State = {
  connection: Connection;
  /** Null until the runner has sent its list. */
  sessions: Session[] | null;
  /** The command that installs the server's version of the app, or null if this is that version. */
  appUpdate: AppUpdate | null;
  messages: Message[];
  chats: Record<string, Chat>;
  selected: string | null;
  toasts: Toast[];
  /** Whether the list of all of pi's sessions is open. */
  resuming: boolean;
};

const state = createState<State>({
  connection: { state: "connecting", error: null },
  sessions: null,
  appUpdate: null,
  messages: [],
  chats: {},
  selected: null,
  toasts: [],
  resuming: false,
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

/** Starts a session and shows it, unless `wanted` says that the person went on with something else. */
export async function startSession(folder: string, wanted = () => true): Promise<void> {
  if (state.get().connection.state !== "connected") throw new Error("The app is not connected to the machine.");
  // With an ID of the app's own, a start that goes out twice makes one session.
  const id = crypto.randomUUID();
  await window.hyperspanner.sessionOp("start", id, folder);
  if (wanted()) select(id);
}

const SELECTED = "selected session";

/** The newest list of the installed mods, or null until the server has sent one. */
export const installed = createState<Mod[] | null>(null);
const mods = new ModLoader((url) => import(/* @vite-ignore */ url));

export function listen(): void {
  window.addEventListener("error", (e) => mods.uncaught(e.error, e.filename));
  window.addEventListener("unhandledrejection", (e) => mods.uncaught(e.reason));
  window.hyperspanner.onEvent(receive);
  void window.hyperspanner.ready();
  select(localStorage.getItem(SELECTED));
}

function receive(event: AppEvent): void {
  switch (event.type) {
    case "connection":
      set({ connection: event.connection });
      break;
    case "app-update":
      set({ appUpdate: event.update });
      break;
    case "messages":
      set({ messages: event.messages });
      break;
    case "mods":
      installed.set(event.mods);
      mods.update(event.mods);
      break;
    case "sessions":
      set({ sessions: event.sessions });
      break;
    case "unreachable":
      setChat(event.session, { ...(state.get().chats[event.session] ?? EMPTY), unreachable: event.error });
      break;
    case "host": {
      const { session, rec } = event;
      if (rec.t === "toast") {
        toast(rec.level, rec.text);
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

export function select(session: string | null): void {
  set({ selected: session });
  if (session) localStorage.setItem(SELECTED, session);
  else localStorage.removeItem(SELECTED);
  void window.hyperspanner.select(session);
}

export function setResuming(resuming: boolean): void {
  set({ resuming });
}

const TOAST_MS = 8000;
let toasts = 0;

export function toast(level: Toast["level"], text: string): void {
  const id = ++toasts;
  set({ toasts: [...state.get().toasts, { id, level, text }] });
  setTimeout(() => set({ toasts: state.get().toasts.filter((t) => t.id !== id) }), TOAST_MS);
}

/** Shows why something that the person asked for did not work. */
export function report(e: unknown): void {
  toast("error", e instanceof Error ? e.message : String(e));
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
