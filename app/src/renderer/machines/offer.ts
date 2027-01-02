import type { JoinCommand } from "hyperspanner";
import { useSyncExternalStore } from "react";

const TOKEN_MS = 10 * 60_000;

/** `seen`: the server has said that a runner can still join with the command's token. */
type Offer = JoinCommand & { until: number; seen: boolean };

/** The last command that the person got. It outlives the machine's page, which the app mounts only while it shows. */
let last: Offer | null = null;
const listeners = new Set<() => void>();

function set(offer: Offer | null): void {
  last = offer;
  for (const listener of listeners) listener();
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export const offerCommand = (command: JoinCommand): void =>
  set({ ...command, until: Date.now() + TOKEN_MS, seen: false });

export const closeOffer = (): void => set(null);

/** Takes note of what the server says about the machine's token. Once that was used or has ended, the command is of no use. */
export function noteToken(machine: string, unused: boolean): void {
  if (last?.machine !== machine) return;
  if (unused && !last.seen) set({ ...last, seen: true });
  else if (!unused && last.seen) set(null);
}

export function useOffer(machine: string): Offer | null {
  const offer = useSyncExternalStore(subscribe, () => last);
  return offer?.machine === machine ? offer : null;
}
