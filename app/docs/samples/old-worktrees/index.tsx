import { type Hyperspanner, type MachineStatus, machineProblem, useMachines } from "hyperspanner";
import { useCallback, useEffect, useRef, useState } from "react";
import type { Found } from "./machine.ts";

function OldWorktrees({ app }: { app: Hyperspanner }) {
  return useMachines()?.map((machine) => <OnMachine key={machine.id} app={app} machine={machine} />);
}

function OnMachine({ app, machine }: { app: Hyperspanner; machine: MachineStatus }) {
  const [found, setFound] = useState<Found[]>();
  const [chosen, setChosen] = useState<string[]>([]);
  const [problems, setProblems] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const asked = useRef(0);
  const { id, name, connection } = machine;
  const connected = connection.state === "connected";
  const asleep = connection.state === "asleep";

  /** `before`: what has gone wrong until now. Only the button wakes the machine up. */
  const look = useCallback(
    async (before: string[] = []) => {
      const turn = ++asked.current;
      // A slow answer must not replace that of a later look.
      const last = () => turn === asked.current;
      setBusy(true);
      setProblems(before);
      setChosen([]);
      const next: Found[] = [];
      const problems = [...before];
      try {
        for (const repo of await app.callMachine<string[]>({ machine: id, wake: true }, "repos")) {
          try {
            next.push(...(await app.callMachine<Found[]>({ machine: id }, "find", repo)));
          } catch (error) {
            problems.push(`${repo}: ${(error as Error).message}`);
          }
          if (!last()) return;
          setFound([...next]);
          setProblems([...problems]);
        }
        if (last()) setFound(next);
      } catch (error) {
        if (last()) setProblems([...problems, (error as Error).message]);
      }
      if (last()) setBusy(false);
    },
    [app, id],
  );
  useEffect(() => {
    if (connected) void look();
  }, [connected, look]);

  const remove = async () => {
    setBusy(true);
    const failed: string[] = [];
    for (const { repo, path } of found?.filter(({ path }) => chosen.includes(path)) ?? [])
      await app
        .callMachine({ machine: id }, "remove", repo, path)
        .catch((error: Error) => failed.push(`${path} was not removed. ${error.message}`));
    await look(failed);
  };
  const choose = (path: string, yes: boolean) =>
    setChosen((paths) => (yes ? [...paths, path] : paths.filter((other) => other !== path)));

  return (
    <section aria-label={name}>
      <h2>{name}</h2>
      {!connected && <p>{machineProblem(machine)}</p>}
      {problems.map((problem) => (
        <p key={problem} role="alert">
          {problem}
        </p>
      ))}
      {found?.length === 0 && !busy && <p>No old worktrees</p>}
      <ul style={{ listStyle: "none", padding: 0 }}>
        {found?.map(({ path, branch, days, keep, ignored }) => (
          <li key={path} style={{ marginBottom: 8, overflowWrap: "anywhere" }}>
            <label>
              <input
                type="checkbox"
                disabled={busy || keep !== null}
                checked={chosen.includes(path)}
                onChange={(event) => choose(path, event.target.checked)}
              />{" "}
              {path}
            </label>
            <br />
            <small>
              {branch || "On no branch"}, unused for {days} days. {keep && `It stays: ${keep}.`}
              {!keep && ignored.length > 0 && `Files that Git ignores go too: ${ignored.join(", ")}`}
            </small>
          </li>
        ))}
      </ul>
      {chosen.length > 0 && (
        <button type="button" disabled={busy} onClick={remove}>
          Remove {chosen.length === 1 ? "1 worktree" : `${chosen.length} worktrees`}
        </button>
      )}{" "}
      <button type="button" disabled={busy || !(connected || asleep)} onClick={() => look()}>
        {busy ? "Working…" : asleep ? "Wake it up and look" : "Look again"}
      </button>
    </section>
  );
}

export default function oldWorktrees(app: Hyperspanner) {
  app.addPanel({ id: "worktrees", title: "Old worktrees", Panel: () => <OldWorktrees app={app} /> });
}
