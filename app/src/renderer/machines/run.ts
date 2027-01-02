import { useState } from "react";

export type Run = (action: () => Promise<unknown>) => Promise<boolean>;

/** Runs what the person asks for, and keeps why it did not work. `run` returns false after an error or a no. */
export function useRun(): { failed: string | null; run: Run; setFailed(why: string | null): void } {
  const [failed, setFailed] = useState<string | null>(null);
  const run: Run = async (action) => {
    setFailed(null);
    try {
      return (await action()) !== false;
    } catch (e) {
      setFailed((e as Error).message);
      return false;
    }
  };
  return { failed, run, setFailed };
}
