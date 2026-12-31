// What the person has opened. The timeline drops the rows that are off screen, and with them the state of their components.

import { createContext, useContext, useState } from "react";
import type { Item } from "../../shared/api.ts";

const kept = new Map<string, unknown>();

/** The item that the components are in. */
export const ItemContext = createContext<Item | null>(null);

/** As `useState`, but the value outlives the row. `name`: which value of the item it is. */
export function useKept<T>(name: string, initial: T): [T, (value: T) => void] {
  const item = useContext(ItemContext);
  const [own, setOwn] = useState<{ value: T } | null>(null);
  // Another process of the chat host can use an item's ID again, for an item of another time.
  const key = item && `${item.id} ${item.ts} ${name}`;
  const value = own ? own.value : key && kept.has(key) ? (kept.get(key) as T) : initial;
  return [
    value,
    (next) => {
      if (key) kept.set(key, next);
      setOwn({ value: next });
    },
  ];
}
