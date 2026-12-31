// A session's chat, built from the records of its host (host/docs/protocol.md).

import { patchItems } from "../../../host/src/delta.ts";
import type { ClientState, HostRecord, Item } from "../shared/api.ts";
import { hostId } from "../shared/pictures.ts";

type Page = { items: Item[]; hasOlder: boolean };

export type Chat = Page & {
  state: ClientState | null;
  /** Why the host does not serve this app: it speaks another version. */
  refused: string | null;
  /** Why the app cannot reach the host, though it runs. The app goes on trying. */
  unreachable: string | null;
  /** The host's process. The ID of an item is only unique within it. */
  host: string | null;
  /** The host that `items` come from. While `behind` is set, that is the one before. */
  itemsHost: string | null;
  sameHost: boolean;
  seq: number;
  /** How many snapshots have come: each one begins anew what the app has to confirm. */
  snapshots: number;
  /** The host's own items while it still reads the session's history. Until then, `items` are the ones of before. */
  behind: Page | null;
};

export const EMPTY: Chat = {
  state: null,
  items: [],
  hasOlder: false,
  refused: null,
  unreachable: null,
  host: null,
  itemsHost: null,
  sameHost: false,
  seq: 0,
  snapshots: 0,
  behind: null,
};

/** The chat after the record, or null if a record before this one is missing. The app then needs a new snapshot. */
export function applyRecord(chat: Chat, rec: HostRecord): Chat | null {
  switch (rec.t) {
    case "refused":
      return { ...EMPTY, refused: rec.reason };
    case "welcome": {
      const host = hostId(rec.host);
      return { ...chat, refused: null, unreachable: null, host, sameHost: host === chat.host };
    }
    case "snapshot": {
      const { state, seq, items, hasOlder } = rec;
      const page = { items, hasOlder };
      const next = { ...chat, state, seq, snapshots: chat.snapshots + 1 };
      if (state.historyPending && chat.items.length) return { ...next, behind: page };
      return {
        ...next,
        behind: null,
        itemsHost: chat.host,
        ...(chat.sameHost ? withOlder(chat, page) : page),
        sameHost: true,
      };
    }
    case "patch": {
      if (!chat.state || rec.seq !== chat.seq + 1) return null;
      const target = chat.behind ?? chat;
      const items = patchItems(target.items, rec.upsert, rec.remove);
      if (!items) return null;
      const next = { ...chat, state: { ...chat.state, ...rec.state }, seq: rec.seq };
      const page = { items, hasOlder: target.hasOlder };
      // The host sends a snapshot with the history, or says that there will be none.
      return chat.behind && next.state.historyPending
        ? { ...next, behind: page }
        : { ...next, ...page, itemsHost: chat.host, behind: null };
    }
    default:
      return chat;
  }
}

/**
 * A snapshot has the newest items only. The app keeps its older ones if the snapshot begins with one that it has.
 * If more has come meanwhile than a snapshot holds, there is a gap, and the older ones go.
 */
function withOlder(chat: Page, page: Page): Page {
  const first = page.items[0];
  const at = first ? chat.items.findIndex((it) => it.id === first.id) : -1;
  return at > 0 ? { items: [...chat.items.slice(0, at), ...page.items], hasOlder: chat.hasOlder } : page;
}

/** Puts a page of older items before `before`, unless the timeline begins with another one by now. */
export function addOlder(chat: Chat, before: string, page: Page): Chat {
  if (chat.items[0]?.id !== before) return chat;
  return { ...chat, items: [...page.items, ...chat.items], hasOlder: page.hasOlder };
}
