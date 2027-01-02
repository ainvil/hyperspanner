import { LineFramer, MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import type { MachineConnection } from "../shared/api.ts";

/** The connection to the runner of one machine, as the client sees it. */
export interface Link {
  /** Connects, now and again each time after the connection has ended. */
  start(): void;
  stop(): void;
  send(rec: object): void;
  /** Ends the wait before the next try. */
  hurry(): void;
}

type Down = Extract<MachineConnection, { state: "connecting" | "updating" | "asleep" | "waking" }>;

export type LinkEvents = {
  record(rec: unknown): void;
  /**
   * The connection has ended, or did not come about. The link tries again by itself. `notStarted`: this try was one that
   * wakes the machine, and its runner is not there.
   */
  down(connection: Down, notStarted?: boolean): void;
  /** Whether the next try wakes the machine if it sleeps. */
  wakes(): boolean;
};

/** The waits before the next tries. The last one repeats. */
export const RETRY_MS = [500, 1000, 2000, 5000];

/** The wait while the machine starts. */
export const WAKING_MS = 1000;

/** How long a request waits for a machine that starts. */
export const STARTS_MS = 5 * 60_000;

/** Splits what comes from the runner into its records. */
export function recordFramer(record: (rec: unknown) => void): LineFramer {
  const framer = new LineFramer(MAX_RECORD_BYTES + 1024); // the runner wraps a host's record
  framer.onLine = (line) => {
    let rec: unknown;
    try {
      rec = JSON.parse(line);
    } catch {
      return; // not a record
    }
    record(rec);
  };
  return framer;
}
