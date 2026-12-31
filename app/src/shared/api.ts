// What the window and the main process say to each other.

import type { ClientState } from "../../../host/src/chat.ts";
import type { SavedList, SavedSession } from "../../../host/src/saved.ts";
import type { WireItem } from "../../../host/src/timeline.ts";

export type { ClientState, SavedList, SavedSession };
export type Item = WireItem;
export type ItemOf<K extends Item["kind"]> = Extract<Item, { kind: K }>;

/** A session in the runner's list (runner/docs/protocol.md). */
export type Session = {
  id: string;
  folder: string;
  open: boolean;
  running: boolean;
  title: string | null;
  phase: string | null;
  file: string | null;
};

export type Connection =
  | { state: "connecting"; error: string | null } // `error`: why the last try failed
  | { state: "connected" }
  | { state: "no-machine"; file: string; problem: string } // the settings file that has to name it, and what is wrong
  | { state: "wrong-version"; runner: number; app: number };

/**
 * A message that has no good answer yet. The app sends a `waiting` one by itself.
 * `unknown`: its chat host ended before it answered, so the message may not have arrived.
 */
export type Message = { id: string; session: string; text: string } & MessageState;
export type MessageState = { state: "waiting" } | { state: "unknown" } | { state: "failed"; error: string };

export type SessionOp = "start" | "open" | "close" | "remove";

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
  | { type: "sessions"; sessions: Session[] }
  | { type: "messages"; messages: Message[] }
  | { type: "unreachable"; session: string; error: string }
  | { type: "host"; session: string; rec: HostRecord };

/** All that the window can do: `window.hyperspanner`. */
export type Api = {
  /** Asks for the current state, which comes as events. The window calls it once it listens. */
  ready(): Promise<void>;
  onEvent(listener: (event: AppEvent) => void): void;
  /** Names the session on screen: the app is attached to that one. */
  select(session: string | null): Promise<void>;
  /** Asks for the session's snapshot again, after a record was missed. */
  resync(session: string): Promise<void>;
  /** Fails with the runner's error text. While there is no connection, it waits for one. */
  sessionOp(op: SessionOp, session: string, folder?: string, file?: string): Promise<void>;
  /**
   * All of pi's sessions on the machine that have the words of `query`. The machine keeps what it read until
   * `closeSavedSessions`. `refresh`: look for new ones first. While there is no connection, it waits for one.
   */
  savedSessions(query: string, refresh: boolean): Promise<SavedList>;
  closeSavedSessions(): Promise<void>;
  /** Any operation of the session's host but `send`. It fails if the connection ends. */
  hostOp(session: string, op: string, args?: Record<string, unknown>): Promise<unknown>;
  send(session: string, text: string): Promise<void>;
  /** Sends a failed or unknown message as a new one. */
  sendAgain(message: string): Promise<void>;
  discard(message: string): Promise<void>;
};
