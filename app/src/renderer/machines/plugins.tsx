// The app's own panel with the person's plugins, which the server holds.

import {
  allowAgentPart,
  allowMachinePart,
  allowServerPart,
  Code,
  goBackWithPlugin,
  linkPlugin,
  listMachines,
  type Machine,
  movePlugin,
  type Plugin,
  type PluginChanges,
  type PluginState,
  pluginChanges,
  pluginHistory,
  pluginLog,
  publishPlugin,
  removePlugin,
  type ServerPart,
  turnPluginOff,
  turnPluginOn,
  unlinkPlugin,
  usePluginRequests,
  usePlugins,
} from "hyperspanner";
import { type FormEvent, useCallback, useEffect, useState } from "react";
import { Files, Request, requestKey } from "./requests.tsx";

/** The panel reads the machines again this often, so that their names and connections are right. */
const AGAIN_MS = 2000;

/** What `read` returned last, and why it cannot be read now. It is read again as long as the component shows. */
function useAgain<T>(read: () => Promise<T>): { value: T | null; problem: string | null } {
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

export function Plugins() {
  const plugins = usePlugins();
  const requests = usePluginRequests();
  const { value: machines, problem: unread } = useAgain(listMachines);
  const [failed, setFailed] = useState<string | null>(null);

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
          {requests.length > 0 && <h2>Requests of agents</h2>}
          {requests.map((q) => (
            <Request key={requestKey(q)} request={q} />
          ))}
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
                onAllowMachine={() => void run(() => allowMachinePart(plugin.id))}
                onAllowAgent={() => void run(() => allowAgentPart(plugin.id))}
                onTurn={() =>
                  void run(async () => {
                    if (plugin.off) return turnPluginOn(plugin.id);
                    await turnPluginOff(plugin.id);
                    return true;
                  })
                }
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
  onAllowMachine(): void;
  onAllowAgent(): void;
  /** Turns the plugin off or on. */
  onTurn(): void;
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

function PluginRow({ plugin, machines, onLink, onUnlink, onRemove, onTurn, ...allow }: RowProps) {
  const { onAllow, onAllowMachine, onAllowAgent } = allow;
  const [moving, setMoving] = useState(false);
  const [withLog, setWithLog] = useState(false);
  const [shows, setShows] = useState<"publish" | "history" | null>(null);
  const toggle = (what: "publish" | "history") => setShows(shows === what ? null : what);
  const [withMachineLog, setWithMachineLog] = useState(false);
  const { server, machinePart, agentPart } = plugin;
  const machine = machines?.find((m) => m.id === plugin.machine)?.name ?? "a machine that is not in the list";
  return (
    <li>
      <div className="machines-name">{plugin.name}</div>
      {plugin.folder && (
        <p className="plugins-folder">
          {plugin.folder}
          {machines && ` on ${machine}`}
        </p>
      )}
      {plugin.off && <p className="machines-warning">Turned off. No part of it runs.</p>}
      <p className="machines-quiet">
        {plugin.folder ? "Linked" : "Not linked"}.{" "}
        {plugin.changed ? `Last change: ${time(plugin.changed)}` : "No build yet"}
      </p>
      {plugin.error && <Code code={plugin.error} />}
      {server && <p className="machines-quiet">Its server part {SERVER_PART[server.state]}.</p>}
      {server?.error && <Code code={server.error} />}
      {server && withLog && <Log plugin={plugin.id} />}
      {machinePart && (
        <p className="machines-quiet">
          Its machine part {machinePart === "asks" ? "waits for your yes" : "runs on each machine where it is called"}.
        </p>
      )}
      {machinePart === "allowed" && withMachineLog && <MachineLog plugin={plugin.id} machines={machines ?? []} />}
      {agentPart && (
        <p className="machines-quiet">
          Its part for the agent{" "}
          {agentPart === "asks" ? "waits for your yes" : "is in each session that starts on your machines"}.
        </p>
      )}
      {shows === "publish" && <Changes plugin={plugin.id} onDone={() => setShows(null)} />}
      {shows === "history" && <History plugin={plugin.id} />}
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
        {machinePart === "asks" && (
          <button type="button" onClick={onAllowMachine}>
            Allow the machine part…
          </button>
        )}
        {agentPart === "asks" && (
          <button type="button" onClick={onAllowAgent}>
            Allow the part for the agent…
          </button>
        )}
        {machinePart === "allowed" && (
          <button type="button" onClick={() => setWithMachineLog(!withMachineLog)}>
            {withMachineLog ? "Hide the log of a machine" : "Show the log of a machine"}
          </button>
        )}
        {plugin.folder && plugin.changed && (
          <button type="button" aria-expanded={shows === "publish"} onClick={() => toggle("publish")}>
            {shows === "publish" ? "Do not publish" : "Publish"}
          </button>
        )}
        <button type="button" aria-expanded={shows === "history"} onClick={() => toggle("history")}>
          {shows === "history" ? "Hide the history" : "Show the history"}
        </button>
        <button type="button" onClick={onTurn}>
          {plugin.off ? "Turn on…" : "Turn off"}
        </button>
        <button type="button" onClick={() => setMoving(!moving)}>
          {moving ? "Cancel" : plugin.folder ? "Change the folder" : "Link a folder"}
        </button>
        {plugin.folder && (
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

const message = (e: unknown) => (e as Error).message;

/**
 * What publishing the folder changes, or going back to the state with this commit, and the button for it. What it shows stays
 * while the person reads. If the plugin changes meanwhile, their yes does not count, and it shows the changes anew.
 */
function Changes({ plugin, commit, onDone }: { plugin: string; commit?: string; onDone(): void }) {
  const [changes, setChanges] = useState<PluginChanges | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [works, setWorks] = useState(false);
  const read = useCallback(
    () => pluginChanges(plugin, commit).then(setChanges, (e) => setProblem(message(e))),
    [plugin, commit],
  );
  useEffect(() => {
    void read();
  }, [read]);
  const change = async () => {
    if (!changes) return;
    setProblem(null);
    setWorks(true);
    try {
      if (await (commit ? goBackWithPlugin : publishPlugin)(plugin, changes)) onDone();
    } catch (e) {
      setProblem(message(e));
      await read();
    }
    setWorks(false);
  };
  const same = changes?.files.length === 0;
  return (
    <section className="plugins-changes" aria-label="Changes">
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      {!changes && !problem && <p className="machines-quiet">Reading the changes…</p>}
      {changes?.problem && <p className="machines-warning">{changes.problem}</p>}
      {same && <p className="machines-quiet">Your repo already has the plugin like this.</p>}
      {changes && <Files files={changes.files} />}
      {changes && !same && !changes.problem && (
        <div className="machines-buttons">
          <button type="button" disabled={works} onClick={change}>
            {works ? "One moment…" : commit ? "Go back to this…" : "Publish these changes…"}
          </button>
        </div>
      )}
    </section>
  );
}

/** The states of the plugin on `main`. */
function History({ plugin }: { plugin: string }) {
  const [states, setStates] = useState<PluginState[] | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [chosen, setChosen] = useState<string | null>(null);
  const read = useCallback(() => {
    pluginHistory(plugin).then(setStates, (e) => setProblem(message(e)));
  }, [plugin]);
  useEffect(read, [read]);
  const done = () => {
    setChosen(null);
    read();
  };
  return (
    <section aria-label="History">
      {problem && <p className="error">{problem}</p>}
      {states?.length === 0 && <p className="machines-quiet">You have not published this plugin yet.</p>}
      <ol className="plugins-history" aria-label="States">
        {states?.map(({ commit, time: at, author, text, current }) => (
          <li key={commit}>
            <p>
              {text} <span className="machines-quiet">{`${author}, ${time(at)}`}</span>
            </p>
            {current ? (
              <p className="machines-quiet">This is how your repo has it now.</p>
            ) : (
              <div className="machines-buttons">
                <button type="button" onClick={() => setChosen(chosen === commit ? null : commit)}>
                  {chosen === commit ? "Hide the changes" : "Show what changes"}
                </button>
              </div>
            )}
            {chosen === commit && !current && <Changes plugin={plugin} commit={commit} onDone={done} />}
          </li>
        ))}
      </ol>
    </section>
  );
}

/** What the machine part has printed on one of the machines. */
function MachineLog({ plugin, machines }: { plugin: string; machines: Machine[] }) {
  const [chosen, setChosen] = useState<string>();
  const machine = machines.find((m) => m.id === chosen) ?? machines.find((m) => m.connected) ?? machines[0];
  if (!machine) return null;
  return (
    <>
      <MachineSelect label="Machine of the log" machines={machines} value={machine.id} onChoose={setChosen} />
      <Log key={machine.id} plugin={plugin} machine={machine.id} />
    </>
  );
}

/** What the server part has printed, or the machine part on this machine, read again while it shows. */
function Log({ plugin, machine }: { plugin: string; machine?: string }) {
  const { value: log, problem } = useAgain(useCallback(() => pluginLog(plugin, machine), [plugin, machine]));
  return (
    <section aria-label={machine ? "Log of the machine part" : "Log of the server part"}>
      {problem && <p className="error">{problem}</p>}
      {log === "" && <p className="machines-quiet">It has not printed anything yet.</p>}
      {log && <Code code={log} />}
    </section>
  );
}

type SelectProps = { label: string; machines: Machine[]; value?: string; onChoose(machine: string): void };

function MachineSelect({ label, machines, value, onChoose }: SelectProps) {
  return (
    <select aria-label={label} value={value} onChange={(e) => onChoose(e.target.value)}>
      {machines.map((m) => (
        <option key={m.id} value={m.id}>
          {m.connected ? m.name : `${m.name} (not connected)`}
        </option>
      ))}
    </select>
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
      <MachineSelect label="Machine" machines={machines} value={machine?.id} onChoose={setChosen} />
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
