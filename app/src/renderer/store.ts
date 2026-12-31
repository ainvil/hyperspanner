// What the window shows. The main process sends the changes, and the functions here ask it for more.

import { useSyncExternalStore } from "react";
import type { Api, AppEvent, Connection, Item, Message, Session } from "../shared/api.ts";
import { addOlder, applyRecord, type Chat, EMPTY } from "./chat.ts";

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
  messages: Message[];
  chats: Record<string, Chat>;
  selected: string | null;
  toasts: Toast[];
};

let state: State = {
  connection: { state: "connecting", error: null },
  sessions: null,
  messages: [],
  chats: {},
  selected: null,
  toasts: [],
};
const listeners = new Set<() => void>();

function set(patch: Partial<State>): void {
  state = { ...state, ...patch };
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** The function `pick` has to return the same value while nothing has changed: a part of the state, not a new object. */
export function useApp<T>(pick: (state: State) => T): T {
  return useSyncExternalStore(subscribe, () => pick(state));
}

export function useChat(session: string): Chat {
  return useApp((s) => s.chats[session] ?? EMPTY);
}

export function chatOf(session: string): Chat {
  return state.chats[session] ?? EMPTY;
}

/** Starts a session and shows it, unless `wanted` says that the person went on with something else. */
export async function startSession(folder: string, wanted = () => true): Promise<void> {
  if (state.connection.state !== "connected") throw new Error("The app is not connected to the machine.");
  // With an ID of the app's own, a start that goes out twice makes one session.
  const id = crypto.randomUUID();
  await window.hyperspanner.sessionOp("start", id, folder);
  if (wanted()) select(id);
}

const SELECTED = "selected session";

export function listen(): void {
  window.hyperspanner.onEvent(receive);
  void window.hyperspanner.ready();
  select(localStorage.getItem(SELECTED));
}

function receive(event: AppEvent): void {
  switch (event.type) {
    case "connection":
      set({ connection: event.connection });
      break;
    case "messages":
      set({ messages: event.messages });
      break;
    case "sessions":
      set({ sessions: event.sessions });
      break;
    case "unreachable":
      setChat(event.session, { ...(state.chats[event.session] ?? EMPTY), unreachable: event.error });
      break;
    case "host": {
      const { session, rec } = event;
      if (rec.t === "toast") {
        toast(rec.level, rec.text);
        break;
      }
      const chat = applyRecord(state.chats[session] ?? EMPTY, rec);
      if (chat) setChat(session, chat);
      else void window.hyperspanner.resync(session);
    }
  }
}

function setChat(session: string, chat: Chat): void {
  set({ chats: { ...state.chats, [session]: chat } });
}

export function select(session: string | null): void {
  set({ selected: session });
  if (session) localStorage.setItem(SELECTED, session);
  else localStorage.removeItem(SELECTED);
  void window.hyperspanner.select(session);
}

const TOAST_MS = 8000;
let toasts = 0;

export function toast(level: Toast["level"], text: string): void {
  const id = ++toasts;
  set({ toasts: [...state.toasts, { id, level, text }] });
  setTimeout(() => set({ toasts: state.toasts.filter((t) => t.id !== id) }), TOAST_MS);
}

/** Shows why something that the person asked for did not work. */
export function report(e: unknown): void {
  toast("error", e instanceof Error ? e.message : String(e));
}

const loading = new Set<string>();

export async function loadOlder(session: string): Promise<void> {
  const chat = state.chats[session];
  const before = chat?.items[0]?.id;
  if (!before || !chat.hasOlder || chat.behind || loading.has(session)) return;
  loading.add(session);
  try {
    const page = (await window.hyperspanner.hostOp(session, "history", { before })) as {
      items: Item[];
      hasOlder: boolean;
    };
    const now = state.chats[session];
    if (now && now.host === chat.host) setChat(session, addOlder(now, before, page));
  } catch {
    // The connection ended. The list asks again when the person scrolls there again.
  } finally {
    loading.delete(session);
  }
}
