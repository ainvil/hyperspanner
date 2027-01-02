// The app's own panel with the person's plugins, which the server holds.

import {
  allowServerPart,
  Code,
  linkPlugin,
  listMachines,
  type Machine,
  movePlugin,
  type Plugin,
  pluginLog,
  removePlugin,
  type ServerPart,
  unlinkPlugin,
  usePlugins,
} from "hyperspanner";
import { type FormEvent, useEffect, useState } from "react";

/** The panel reads the machines again this often, so that their names and connections are right. */
const AGAIN_MS = 2000;

export function Plugins() {
  const plugins = usePlugins();
  const [machines, setMachines] = useState<Machine[] | null>(null);
  const [unread, setUnread] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let current = true;
    const read = async () => {
      try {
        setMachines(await listMachines());
        setUnread(null);
      } catch (e) {
        setUnread((e as Error).message);
      }
      if (current) timer = setTimeout(read, AGAIN_MS);
    };
    void read();
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, []);

  /** Runs what the person asked for. Returns false after an error or a no. */
  const run = async (action: () => Promise<boolean>): Promise<boolean> => {
    setFailed(null);
    try {
      return await action();
    } catch (e) {
      setFailed((e as Error).message);
      return false;
    }
  };

  const problem = failed ?? unread;
  return (
    <div className="machines">
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      {plugins && (
        <>
          <h2>Plugins</h2>
          {plugins.length === 0 && (
            <p className="machines-quiet">
              You have no plugins. Link the folder of one below, with its file <code>plugin.json</code>.
            </p>
          )}
          <ul aria-label="Plugins">
            {plugins.map((plugin) => (
              <PluginRow
                key={plugin.id}
                plugin={plugin}
                machines={machines}
                onLink={(machine, folder) => run(() => movePlugin(plugin.id, machine, folder))}
                onUnlink={() => void run(() => unlinkPlugin(plugin.id))}
                onRemove={() => void run(() => removePlugin(plugin.id))}
                onAllow={() => void run(() => allowServerPart(plugin.id))}
              />
            ))}
          </ul>
          <h2>Link a plugin’s folder</h2>
          <LinkForm machines={machines ?? []} onLink={(...to) => run(() => linkPlugin(...to))} />
        </>
      )}
    </div>
  );
}

const time = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

type RowProps = {
  plugin: Plugin;
  /** Null until the app has read them. */
  machines: Machine[] | null;
  onLink(machine: string, folder: string): Promise<boolean>;
  onUnlink(): void;
  onRemove(): void;
  onAllow(): void;
};

const SERVER_PART: Record<ServerPart["state"], string> = {
  asks: "waits for your yes",
  no_host:
    "cannot run, since no plugin host has joined your server. Your server has a page “Plugin host” that says how to add one",
  not_connected: "cannot be reached, since the plugin host is not connected to your server",
  starting: "starts",
  running: "runs",
  failed: "has ended, and starts again by itself",
};

function PluginRow({ plugin, machines, onLink, onUnlink, onRemove, onAllow }: RowProps) {
  const [moving, setMoving] = useState(false);
  const [withLog, setWithLog] = useState(false);
  const { server } = plugin;
  const machine = machines?.find((m) => m.id === plugin.machine)?.name ?? "a machine that is not in the list";
  return (
    <li>
      <div className="machines-name">{plugin.name}</div>
      <p className="plugins-folder">
        {plugin.folder}
        {machines && ` on ${machine}`}
      </p>
      <p className="machines-quiet">
        {plugin.linked ? "Linked" : "Not linked"}.{" "}
        {plugin.changed ? `Last change: ${time(plugin.changed)}` : "No build yet"}
      </p>
      {plugin.error && <Code code={plugin.error} />}
      {server && <p className="machines-quiet">Its server part {SERVER_PART[server.state]}.</p>}
      {server?.error && <Code code={server.error} />}
      {server && withLog && <Log plugin={plugin.id} />}
      {moving && (
        <LinkForm
          machines={machines ?? []}
          from={plugin}
          onLink={async (...to) => {
            const linked = await onLink(...to);
            if (linked) setMoving(false);
            return linked;
          }}
        />
      )}
      <div className="machines-buttons">
        {server?.state === "asks" && (
          <button type="button" onClick={onAllow}>
            Allow the server part…
          </button>
        )}
        {server && server.state !== "asks" && (
          <button type="button" onClick={() => setWithLog(!withLog)}>
            {withLog ? "Hide the log" : "Show the log"}
          </button>
        )}
        <button type="button" onClick={() => setMoving(!moving)}>
          {moving ? "Cancel" : plugin.linked ? "Change the folder" : "Link again"}
        </button>
        {plugin.linked && (
          <button type="button" onClick={onUnlink}>
            End the link…
          </button>
        )}
        <button type="button" onClick={onRemove}>
          Remove…
        </button>
      </div>
    </li>
  );
}

/** What the server part has printed, read again while it shows. */
function Log({ plugin }: { plugin: string }) {
  const [log, setLog] = useState<string | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let current = true;
    const read = async () => {
      try {
        setLog(await pluginLog(plugin));
        setProblem(null);
      } catch (e) {
        setProblem((e as Error).message);
      }
      if (current) timer = setTimeout(read, AGAIN_MS);
    };
    void read();
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [plugin]);
  return (
    <section aria-label="Log of the server part">
      {problem && <p className="error">{problem}</p>}
      {log === "" && <p className="machines-quiet">It has not printed anything yet.</p>}
      {log && <Code code={log} />}
    </section>
  );
}

type LinkFormProps = {
  machines: Machine[];
  /** The form starts with this plugin's folder. */
  from?: Plugin;
  onLink(machine: string, folder: string): Promise<boolean>;
};

function LinkForm({ machines, from, onLink }: LinkFormProps) {
  const [chosen, setChosen] = useState(from?.machine);
  const [folder, setFolder] = useState(from?.folder ?? "");
  const machine = machines.find((m) => m.id === chosen) ?? machines.find((m) => m.connected) ?? machines[0];
  const link = async (e: FormEvent) => {
    e.preventDefault();
    if (machine && folder.trim() && (await onLink(machine.id, folder.trim()))) setFolder("");
  };
  return (
    <form className="plugins-link" onSubmit={link}>
      <select aria-label="Machine" value={machine?.id} onChange={(e) => setChosen(e.target.value)}>
        {machines.map((m) => (
          <option key={m.id} value={m.id}>
            {m.connected ? m.name : `${m.name} (not connected)`}
          </option>
        ))}
      </select>
      <input
        aria-label="Folder of the plugin"
        placeholder="~/plugins/clock"
        value={folder}
        maxLength={1000}
        spellCheck={false}
        onChange={(e) => setFolder(e.target.value)}
      />
      <button type="submit" disabled={!machine || !folder.trim()}>
        Link…
      </button>
    </form>
  );
}
