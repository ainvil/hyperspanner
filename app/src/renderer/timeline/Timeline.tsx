import { LegendList, type LegendListRef } from "@legendapp/list/react";
import { useEffect, useMemo, useRef } from "react";
import type { Item, Message, Session } from "../../shared/api.ts";
import type { Chat } from "../chat.ts";
import { loadOlder, useApp } from "../store.ts";
import { ItemView } from "./ItemView.tsx";
import { PendingMessage } from "./PendingMessage.tsx";

type Row = { key: string; item: Item } | { key: string; message: Message };

/** The items, then the messages without an answer that are not among them yet. */
export function rowsOf(items: Item[], messages: Message[], session: string): Row[] {
  const arrived = new Set<string>();
  const rows: Row[] = items.map((item) => {
    if (item.kind !== "user" || !item.message) return { key: item.id, item };
    arrived.add(item.message);
    return { key: item.message, item };
  });
  for (const message of messages)
    if (message.session === session && !arrived.has(message.id)) rows.push({ key: message.id, message });
  return rows;
}

const FOLLOW_AGAIN_MS = 100;

/**
 * Brings the list back to its end while it follows the end. If many items arrive during one of its own scrolls, the
 * list stops where that scroll led, and does not try again. It no longer follows once the person scrolls up.
 */
function keepAtEnd(list: LegendListRef): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const check = () => {
    timer = undefined;
    const { isFollowingEnd, distanceFromEnd } = list.getState();
    if (!isFollowingEnd || distanceFromEnd <= 1) return;
    void list.scrollToEnd({ animated: false });
    later();
  };
  const later = () => {
    timer ??= setTimeout(check, FOLLOW_AGAIN_MS);
  };
  const state = list.getState();
  const stops = [state.listen("totalSize", later), state.listen("isAtEnd", later)];
  return () => {
    for (const stop of stops) stop();
    clearTimeout(timer);
  };
}

export function Timeline({ session, chat }: { session: Session; chat: Chat }) {
  const messages = useApp((s) => s.messages);
  const rows = useMemo(() => rowsOf(chat.items, messages, session.id), [chat.items, messages, session.id]);
  const list = useRef<LegendListRef>(null);
  const empty = !rows.length;
  useEffect(() => (empty || !list.current ? undefined : keepAtEnd(list.current)), [empty]);
  if (empty) return <div className="timeline" />;
  return (
    <LegendList
      ref={list}
      className="timeline"
      data={rows}
      extraData={session.running}
      keyExtractor={(row) => row.key}
      renderItem={({ item: row }) =>
        "item" in row ? (
          <ItemView item={row.item} />
        ) : (
          <PendingMessage message={row.message} running={session.running} />
        )
      }
      estimatedItemSize={90}
      initialScrollAtEnd
      maintainScrollAtEnd
      maintainVisibleContentPosition={{ data: true, size: true }}
      onStartReached={() => void loadOlder(session.id)}
    />
  );
}
