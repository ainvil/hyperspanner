// What the panels in this folder share.

import { useEffect, useState } from "react";

/** How often a panel reads again what no event brings, such as the connections of the machines or the output of a script. */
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

export const time = (iso: string) =>
  new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

type TimeProps = {
  label: string;
  value: number | "never" | null;
  /** What the person can choose from, and how it reads. */
  times: (number | "never")[];
  text(time: number | "never"): string;
  /** What null follows, if the person can choose that. */
  usual?: { of: string; time: number | "never" };
  onChoose(time: number | "never" | null): void;
};

/** The person chooses when something happens by itself, or that it does not. */
export function TimeSelect({ label, value, times, text, usual, onChoose }: TimeProps) {
  const all = value === null || times.includes(value) ? times : [value, ...times];
  return (
    <label className="machines-sleep">
      {label}
      <select
        value={String(value)}
        onChange={(e) => {
          const { value } = e.target;
          onChoose(value === "null" ? null : value === "never" ? value : Number(value));
        }}
      >
        {usual && (
          <option value="null">
            as {usual.of}: {text(usual.time)}
          </option>
        )}
        {all.map((time) => (
          <option key={time} value={time}>
            {text(time)}
          </option>
        ))}
      </select>
    </label>
  );
}
