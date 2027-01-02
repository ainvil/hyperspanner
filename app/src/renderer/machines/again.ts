import { useEffect, useRef, useState } from "react";

/** The app reads what shows again this often, such as the connections of the machines or the output of a script. */
const AGAIN_MS = 2000;

type Read<T> = { value: T | null; problem: string | null; readAgain(): Promise<void> };

/**
 * What `read` returned last, and why it cannot be read now. It is read again as long as the component shows, and at once
 * with `readAgain`, such as after a change.
 */
export function useAgain<T>(read: () => Promise<T>): Read<T> {
  const [value, setValue] = useState<T | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const readNow = useRef(async () => {});
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let current = 0;
    const again = async () => {
      const turn = ++current;
      clearTimeout(timer);
      try {
        const next = await read();
        if (turn !== current) return; // a later one has begun, or the component has gone
        setValue(next);
        setProblem(null);
      } catch (e) {
        if (turn !== current) return;
        setProblem((e as Error).message);
      }
      timer = setTimeout(again, AGAIN_MS);
    };
    readNow.current = again;
    void again();
    return () => {
      current = -1;
      readNow.current = async () => {};
      clearTimeout(timer);
    };
  }, [read]);
  return { value, problem, readAgain: () => readNow.current() };
}

export const time = (iso: string) =>
  new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
