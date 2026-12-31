import { LegendList } from "@legendapp/list/react";
import { useMemo } from "react";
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

export function Timeline({ session, chat }: { session: Session; chat: Chat }) {
  const messages = useApp((s) => s.messages);
  const rows = useMemo(() => rowsOf(chat.items, messages, session.id), [chat.items, messages, session.id]);
  if (!rows.length) return <div className="timeline" />;
  return (
    <LegendList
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
