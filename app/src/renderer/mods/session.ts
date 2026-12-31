// How a mod reads the session on screen, and what it can do there.

import type { Item, Session } from "../../shared/api.ts";
import { EMPTY } from "../chat.ts";
import { useApp } from "../store.ts";
import type { SessionState } from "./api.ts";

/** The session on screen. */
export function useSession(): Session | null {
  return useApp((s) => s.sessions?.find((x) => x.id === s.selected)) ?? null;
}

/** Null until the session's chat host has answered. */
export function useSessionState(): SessionState | null {
  return useApp((s) => s.chats[s.selected ?? ""]?.state ?? null);
}

/** The items of the timeline, oldest first, as far as the app has loaded them. */
export function useTimeline(): Item[] {
  return useApp((s) => (s.chats[s.selected ?? ""] ?? EMPTY).items);
}

/**
 * Gives an error the place of the call, since it comes from the main process. If the mod does not catch it, the app
 * finds the mod by that place.
 */
async function fromHere<T>(run: () => Promise<T>): Promise<T> {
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
