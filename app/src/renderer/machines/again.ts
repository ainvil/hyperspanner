import { useEffect, useState } from "react";

/** A panel reads the machines again this often, so that their names and connections are right. */
const AGAIN_MS = 2000;

/** What `read` returned last, and why it cannot be read now. It is read again as long as the component shows. */
export function useAgain<T>(read: () => Promise<T>): { value: T | null; problem: string | null } {
  const [value, setValue] = useState<T | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let current = true;
    const again = async () => {
      try {
        setValue(await read());
        setProblem(null);
      } catch (e) {
        setProblem((e as Error).message);
      }
      if (current) timer = setTimeout(again, AGAIN_MS);
    };
    void again();
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [read]);
  return { value, problem };
}
