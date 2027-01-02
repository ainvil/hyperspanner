// How a plugin reads the session on screen, and what it can do there.

import type { Item, Session } from "../../shared/api.ts";
import { EMPTY } from "../chat.ts";
import * as store from "../store.ts";
import type { SessionState } from "./api.ts";

/** The session on screen. */
export function useSession(): Session | null {
  return store.useApp(store.onScreen);
}

/** Null until the session's chat host has answered. */
export function useSessionState(): SessionState | null {
  return store.useApp((s) => s.chats[s.selected ?? ""]?.state ?? null);
}

/** The items of the timeline, oldest first, as far as the app has loaded them. */
export function useTimeline(): Item[] {
  return store.useApp((s) => (s.chats[s.selected ?? ""] ?? EMPTY).items);
}

/** The same items, for a function that is not a component, such as a command. */
export function timelineOf(session: string): Item[] {
  return store.chatOf(session).items;
}

/**
 * Gives an error the place of the call, since it comes from the main process. If the plugin does not catch it, the app
 * finds the plugin by that place.
 */
export async function fromHere<T>(run: () => Promise<T>): Promise<T> {
  const here = new Error();
  try {
    return await run();
  } catch (e) {
    const { message } = e as Error;
    throw Object.assign(new Error(message, { cause: e }), { stack: here.stack?.replace("Error", `Error: ${message}`) });
  }
}

/** Sends a message, as the text box does. It waits in the timeline until the chat host has it. */
export function sendMessage(session: string, text: string): Promise<void> {
  return fromHere(() => window.hyperspanner.send(session, { text }));
}

/** Any other operation of the chat host, such as `abort` or `set_model` (host/docs/protocol.md). */
export function request(session: string, op: string, args?: Record<string, unknown>): Promise<unknown> {
  return fromHere(() => window.hyperspanner.hostOp(session, op, args));
}

/**
 * Starts a session in this folder of a machine, and shows it. `machine`: its ID. Without one, it is the machine of the
 * session on screen, or else the one used last.
 */
export function startSession(folder: string, machine?: string): Promise<void> {
  return fromHere(() => store.startSession(folder, machine));
}

/** Opens the list of all of pi's sessions on a machine, where the person can search and choose one. */
export function openSavedSessions(): void {
  store.setResuming(true);
}

/** Shows a short message for a few seconds. */
export function showToast(level: "info" | "warning" | "error", text: string): void {
  store.toast(level, String(text));
}
