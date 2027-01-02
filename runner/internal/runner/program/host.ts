// The way to the plugin host for run.ts and program.ts: lines of JSON over the output and the input of the process.

import { writeSync } from "node:fs";
import { createInterface } from "node:readline";

const OUTPUT = 1;

export function tell(record: object): void {
  writeSync(OUTPUT, `${JSON.stringify(record)}\n`);
}

const waiting = new Map<number, { resolve: (value: string) => void; reject: (error: Error) => void }>();
let last = 0;

/** Asks the plugin host for something, which answers with a record that has the same ID. */
export function ask(record: object): Promise<string> {
  const id = ++last;
  return new Promise((resolve, reject) => {
    waiting.set(id, { resolve, reject });
    tell({ ...record, id });
  });
}

/** Takes the answers. The input ends with the program that has started this one, and then this one ends too. */
export function listen(): void {
  createInterface({ input: process.stdin })
    .on("line", (line) => {
      const { id, value, error }: { id: number; value?: string; error?: string } = JSON.parse(line);
      const asked = waiting.get(id);
      waiting.delete(id);
      if (error === undefined) asked?.resolve(value ?? "");
      else asked?.reject(new Error(error));
    })
    .on("close", () => process.exit());
}
