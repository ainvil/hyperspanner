// What the server's list of machines says beyond the one that it sends by itself, such as what has failed or keeps one awake.

import { useEffect } from "react";
import type { Machine } from "../../shared/api.ts";
import { createState } from "../state.ts";

/** The server does not tell of each change, such as a lost connection, so the app reads the list this often. */
const AGAIN_MS = 2000;

/** Null until the first answer. `problem`: why the list cannot be read now. */
const details = createState<{ machines: Machine[] | null; problem: string | null }>({ machines: null, problem: null });

let asked = 0;
let answered = 0;

/** Reads the list. An answer that is older than the last one does not count. This never fails. */
export async function readMachines(): Promise<void> {
  const ask = ++asked;
  let now: Machine[] | null = null;
  let problem: string | null = null;
  try {
    now = await window.hyperspanner.listMachines();
  } catch (e) {
    problem = (e as Error).message;
  }
  if (ask < answered) return;
  answered = ask;
  const before = details.get();
  const machines = now ? keepSame(before.machines, now) : before.machines;
  if (machines !== before.machines || problem !== before.problem) details.set({ machines, problem });
}

/** A machine without a change stays the same object, so that what draws it need not do so again. */
export function keepSame(before: Machine[] | null, now: Machine[]): Machine[] {
  const kept = now.map((machine) => {
    const old = before?.find(({ id }) => id === machine.id);
    return old && JSON.stringify(old) === JSON.stringify(machine) ? old : machine;
  });
  const isSame = before?.length === kept.length && kept.every((machine, i) => machine === before[i]);
  return isSame ? before : kept;
}

/** Keeps the list up to date while the component shows and the person can see the window. */
export function useFollowMachines(): void {
  useEffect(() => {
    const read = () => {
      if (!document.hidden) void readMachines();
    };
    read();
    const timer = setInterval(read, AGAIN_MS);
    document.addEventListener("visibilitychange", read);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", read);
    };
  }, []);
}

export const useMachine = (id: string): Machine | undefined =>
  details.use(({ machines }) => machines?.find((m) => m.id === id));

export const useMachinesProblem = (): string | null => details.use(({ problem }) => problem);
