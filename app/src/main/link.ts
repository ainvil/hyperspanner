import { LineFramer, MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import type { AppUpdate, Connection } from "../shared/api.ts";

/** The connection to the runner, as the client sees it. */
export interface Link {
  /** Connects, now and again each time after the connection has ended. */
  start(): void;
  stop(): void;
  send(rec: object): void;
}

export type LinkEvents = {
  record(rec: unknown): void;
  /** The connection has ended, or did not come about. While it is `connecting`, the link tries again by itself. */
  down(connection: Exclude<Connection, { state: "connected" }>): void;
  /** The server has another version of the app, which this command installs, or null if it has the same one. */
  appUpdate(update: AppUpdate | null): void;
};

/** The waits before the next tries. The last one repeats. */
export const RETRY_MS = [500, 1000, 2000, 5000];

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
