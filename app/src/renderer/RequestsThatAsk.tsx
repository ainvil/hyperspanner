import { Fragment, type ReactNode, useState } from "react";
import type { PluginRequest, ProjectRequest } from "../shared/api.ts";
import { PlaceRequest, projectRequestKey, Request, requestKey } from "./machines/requests.tsx";
import { pluginRequests, projectRequests, useApp } from "./store.ts";

/** How many notices show at once, so that the chat keeps its place. */
const MOST = 3;

type Notice = { key: string; asked: string; name: string; show: (onLater: () => void) => ReactNode };

/** What the agents ask the person for, also while the panels with the plugins and the projects are closed. The oldest request comes first. */
export function RequestsThatAsk() {
  const forPlugins = pluginRequests.use((requests) => requests);
  const forProjects = projectRequests.use((requests) => requests);
  const machines = useApp((s) => s.machines);
  /** Those that the person has put off. A new commit on a branch asks again. */
  const [later, setLater] = useState<string[]>([]);
  const all: Notice[] = [
    ...forPlugins.map((q) => ({
      key: requestKey(q),
      asked: q.asked,
      name: nameOf(q),
      show: (onLater: () => void) => <Request request={q} onLater={onLater} />,
    })),
    ...forProjects.map((q) => ({
      key: `project ${projectRequestKey(q)}`,
      asked: q.asked,
      name: `project ${projectRequestKey(q)} ${q.asked}`,
      show: (onLater: () => void) => <PlaceRequest request={q} name={machineOf(q, machines)} onLater={onLater} />,
    })),
  ];
  const now = all.filter(({ name }) => !later.includes(name)).sort((a, b) => Date.parse(a.asked) - Date.parse(b.asked));
  if (!now.length) return null;
  return (
    <section className="requests" aria-label="Requests that wait for you">
      {now.slice(0, MOST).map(({ key, name, show }) => (
        <Fragment key={key}>{show(() => setLater([...later, name]))}</Fragment>
      ))}
      {now.length > MOST && <p>There are {now.length - MOST} more in the panels “Plugins” and “Projects”.</p>}
    </section>
  );
}

const nameOf = (q: PluginRequest) => `${requestKey(q)} ${q.branch === undefined ? q.asked : q.commit}`;

const machineOf = (q: ProjectRequest, machines: { id: string; name: string }[] | null) =>
  machines?.find((m) => m.id === q.machine)?.name ?? "a machine";
