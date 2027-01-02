import { type Hyperspanner, SessionLink, useMachines } from "hyperspanner";
import { type FormEvent, useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { Issue, Settings, Shown } from "./server.ts";

/**
 * The issues whose session is starting, with an empty text, or has failed to start, with what went wrong. This outlives
 * the panel, which the app mounts only while it shows.
 */
let starts: ReadonlyMap<string, string> = new Map();
const followers = new Set<() => void>();
function setStart(key: string, state?: string) {
  const next = new Map(starts);
  if (state === undefined) next.delete(key);
  else next.set(key, state);
  starts = next;
  for (const follower of followers) follower();
}
const follow = (follower: () => void) => {
  followers.add(follower);
  return () => void followers.delete(follower);
};

async function start(app: Hyperspanner, { repo, machine, folder }: Settings, { number, title, url }: Issue) {
  const message = `Work on the issue #${number} of ${repo}: “${title}”\nRead it with its comments first: ${url}`;
  const session = await app.startSession({ machine, folder, title, message });
  await app.callServer("started", repo, number, session);
}

function Issues({ app }: { app: Hyperspanner }) {
  const [settings, setSettings] = useState<Settings | null>(); // null if there are none yet
  const [shown, setShown] = useState<Shown>();
  const [editing, setEditing] = useState(false);
  const [problem, setProblem] = useState("");
  const states = useSyncExternalStore(follow, () => starts);
  const asked = useRef(0);

  const load = useCallback(async () => {
    const turn = ++asked.current;
    // Answers can arrive in another order, so only those of the last load count.
    const last = () => turn === asked.current;
    try {
      const saved = await app.callServer<Settings | undefined>("settings");
      if (last()) setSettings(saved ?? null);
      const next = saved && (await app.callServer<Shown>("show"));
      if (!last()) return;
      setShown(next);
      setProblem("");
    } catch (error) {
      if (last()) setProblem((error as Error).message);
    }
  }, [app]);
  useEffect(() => {
    void load();
    return app.onUpdate(load, load);
  }, [app, load]);

  const startFor = async (key: string, settings: Settings, issue: Issue) => {
    if (starts.get(key) === "") return;
    setStart(key, "");
    try {
      await start(app, settings, issue);
      setStart(key);
    } catch (error) {
      setStart(key, (error as Error).message);
    }
  };

  const save = async (next: Settings) => {
    try {
      await app.callServer("save", next);
    } catch (error) {
      return setProblem((error as Error).message);
    }
    setShown(undefined);
    setEditing(false);
    await load();
  };

  return (
    <>
      {problem && <p role="alert">{problem}</p>}
      {(editing || settings === null) && <SettingsForm settings={settings} save={save} />}
      {settings && !editing && (
        <p>
          {settings.repo}{" "}
          <button type="button" onClick={load}>
            Refresh
          </button>{" "}
          <button type="button" onClick={() => setEditing(true)}>
            Settings
          </button>
        </p>
      )}
      {shown?.issues.length === 0 && <p>No open issues</p>}
      <ul aria-label="Issues">
        {shown?.issues.map((issue) => {
          const key = `${shown.settings.repo}#${issue.number}`;
          const state = states.get(key);
          return (
            <li key={key} style={{ marginBottom: 8 }}>
              <a href={issue.url} target="_blank" rel="noreferrer">
                #{issue.number}
              </a>{" "}
              {issue.title}{" "}
              <button type="button" disabled={state === ""} onClick={() => startFor(key, shown.settings, issue)}>
                {state === "" ? "Starting…" : "Start a session"}
              </button>{" "}
              {issue.session && <SessionLink session={issue.session} name="Its session" />}
              {state && <p role="alert">{state}</p>}
            </li>
          );
        })}
      </ul>
      {shown?.more && <p>There are more issues than these.</p>}
    </>
  );
}

function SettingsForm({ settings, save }: { settings?: Settings | null; save(settings: Settings): void }) {
  const machines = useMachines();
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const fields = new FormData(event.currentTarget);
    const text = (name: string) => String(fields.get(name)).trim();
    save({ repo: text("repo"), machine: text("machine"), folder: text("folder") });
  };
  if (!machines) return null;
  return (
    <form onSubmit={submit} style={{ display: "grid", gap: 8, marginBottom: 12 }}>
      <label>
        Repo <input name="repo" required placeholder="owner/name" defaultValue={settings?.repo} />
      </label>
      <label>
        Machine for the sessions{" "}
        <select name="machine" required defaultValue={settings?.machine}>
          {machines.map(({ id, name }) => (
            <option key={id} value={id}>
              {name}
            </option>
          ))}
        </select>
      </label>
      <label>
        Folder there <input name="folder" required placeholder="~/projects/name" defaultValue={settings?.folder} />
      </label>
      <button type="submit">Save</button>
    </form>
  );
}

export default function gitHubIssues(app: Hyperspanner) {
  app.addPanel({ id: "issues", title: "GitHub issues", Panel: () => <Issues app={app} /> });
}
