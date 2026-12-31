// The command `sessions`: lists and searches all of pi's saved sessions for the runner, which keeps it running while a
// person has the list open (docs/protocol.md, "The command sessions").
import { homedir } from "node:os";
import { createInterface } from "node:readline";
import { sessionSource } from "./providers/pi/sessions.ts";
import type { Match, SessionList } from "./sessions.ts";
import { Replaced, SessionCatalog } from "./sessions.ts";

/** A row of the list. The `cwd` is the folder that the session ran in. A row has a `match` if a message is why it was found. */
export type SavedSession = {
  path: string;
  name: string | null;
  firstMessage: string;
  modified: number;
  cwd: string | null;
  match?: Match;
};
/** The first of the sessions that were found, and in `total` how many there are. */
export type SavedList = { sessions: SavedSession[]; total: number; loading: SessionList["loading"] };

/** An answer goes over the network at each key. Someone who doesn't see the session in as many rows types another word. */
const MAX_ROWS = 200;

export function serveSessions(): void {
  const catalog = new SessionCatalog(sessionSource(homedir(), []), homedir(), () => null);
  const answer = async ({ id, query, refresh }: { id: number; query?: string; refresh?: boolean }) => {
    let res: object;
    try {
      const { sessions, loading } = await catalog.list("all", { query, refresh, view: "list" });
      const rows = sessions.slice(0, MAX_ROWS).map(({ path, name, firstMessage, modified, cwd, match }) => ({
        path,
        name,
        firstMessage,
        modified,
        cwd,
        match,
      }));
      const data: SavedList = { sessions: rows, total: sessions.length, loading };
      res = { id, ok: true, data };
    } catch (e) {
      if (!(e instanceof Replaced)) console.error(e); // for the runner's log
      res = { id, ok: false, error: e instanceof Error ? e.message : String(e) };
    }
    process.stdout.write(`${JSON.stringify(res)}\n`);
  };
  createInterface({ input: process.stdin })
    .on("line", (line) => void answer(JSON.parse(line)))
    .on("close", () => process.exit(0));
}
