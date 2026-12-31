import { useSyncExternalStore } from "react";

/** A value that components follow. */
export type State<T> = {
  get(): T;
  set(value: T): void;
  /** The function `pick` has to return the same value while nothing has changed: a part of the state, not a new object. */
  use<P>(pick: (value: T) => P): P;
};

export function createState<T>(value: T): State<T> {
  const listeners = new Set<() => void>();
  const subscribe = (listener: () => void) => {
    listeners.add(listener);
    return () => listeners.delete(listener);
  };
  return {
    get: () => value,
    set: (next) => {
      value = next;
      for (const listener of listeners) listener();
    },
    use: (pick) => useSyncExternalStore(subscribe, () => pick(value)),
  };
}
