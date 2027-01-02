import { useState } from "react";
import type { PluginRequest } from "../shared/api.ts";
import { Request, requestKey } from "./machines/requests.tsx";
import { pluginRequests } from "./store.ts";

/** How many notices show at once, so that the chat keeps its place. */
const MOST = 3;

/** What the agents ask the person for, also while the panel with the plugins is closed. */
export function RequestsThatAsk() {
  const requests = pluginRequests.use((requests) => requests);
  /** Those that the person has put off. A new commit on a branch asks again. */
  const [later, setLater] = useState<string[]>([]);
  const now = requests.filter((q) => !later.includes(nameOf(q)));
  if (!now.length) return null;
  return (
    <section className="requests" aria-label="Requests that wait for you">
      {now.slice(0, MOST).map((q) => (
        <Request key={requestKey(q)} request={q} onLater={() => setLater([...later, nameOf(q)])} />
      ))}
      {now.length > MOST && <p>There are {now.length - MOST} more in the panel “Plugins”.</p>}
    </section>
  );
}

const nameOf = (q: PluginRequest) => `${requestKey(q)} ${q.branch === undefined ? q.asked : q.commit}`;
