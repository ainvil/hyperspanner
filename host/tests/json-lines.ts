import { existsSync, readFileSync } from "node:fs";

/** The records of a file with one JSON object per line, except a last one that is only half written. None if the file doesn't exist. */
export function jsonLines(path: string): Record<string, any>[] {
  if (!existsSync(path)) return [];
  const lines = readFileSync(path, "utf8").split("\n");
  const last = lines.pop()!;
  const records = lines.filter(Boolean).map((l) => JSON.parse(l));
  try {
    // It can be whole: the file of a chat's messages has the line break before each record.
    records.push(JSON.parse(last));
  } catch {}
  return records;
}
