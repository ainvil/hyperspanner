// The part of the panel with the plugins that shows the remote of the person's repo.

import { type RepoRemote, removeRepoRemote, repoRemote, setRepoRemote, syncRepoRemote } from "hyperspanner";
import { type FormEvent, useState } from "react";
import { time, useAgain } from "./again.ts";

export function Remote() {
  const { value: remote, problem: unread } = useAgain(repoRemote);
  const [failed, setFailed] = useState("");
  const [works, setWorks] = useState(false);
  const [changes, setChanges] = useState(false);
  /** Returns false after an error or a no. */
  const run = async (action: () => Promise<unknown>): Promise<boolean> => {
    setFailed("");
    setWorks(true);
    try {
      return (await action()) !== false;
    } catch (e) {
      setFailed((e as Error).message);
      return false;
    } finally {
      setWorks(false);
    }
  };
  const set = async (address: string) => {
    if (await run(() => setRepoRemote(address))) setChanges(false);
  };
  const problem = failed || unread;
  return (
    <section aria-label="Remote of your repo">
      <h2>Remote of your repo</h2>
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      {remote ? (
        <>
          <p className="plugins-folder">{remote.address}</p>
          <State remote={remote} />
          {changes && <AddressForm works={works} from={remote.address} onSet={set} />}
          <div className="machines-buttons">
            <button type="button" disabled={works} onClick={() => run(syncRepoRemote)}>
              {works ? "One moment…" : "Fetch and push now"}
            </button>
            <button type="button" onClick={() => setChanges(!changes)}>
              {changes ? "Cancel" : "Change the address"}
            </button>
            <button type="button" disabled={works} onClick={() => run(removeRepoRemote)}>
              Remove…
            </button>
          </div>
        </>
      ) : (
        <>
          <p className="machines-quiet">
            Your server can push your repo to another one, such as a private one on GitHub, after each change.
          </p>
          <AddressForm works={works} onSet={set} />
        </>
      )}
    </section>
  );
}

function State({ remote: { looked, pushed, current, problem, request } }: { remote: RepoRemote }) {
  return (
    <>
      {problem && <p className="machines-warning">{problem}</p>}
      {!problem && request === "asks" && (
        <p className="machines-warning">The remote has changes that wait for your answer.</p>
      )}
      {!problem && request === "refused" && (
        <p className="machines-quiet">The remote has changes to which you have said no.</p>
      )}
      <p className="machines-quiet">
        {current && !problem && "The remote has all of your repo. "}
        {pushed ? `Last push: ${time(pushed)}. ` : "Nothing pushed yet. "}
        {looked ? `Last fetch: ${time(looked)}.` : "Not reached yet."}
      </p>
    </>
  );
}

type FormProps = { works: boolean; from?: string; onSet(address: string): Promise<void> };

function AddressForm({ works, from = "", onSet }: FormProps) {
  const [address, setAddress] = useState(from);
  const set = (e: FormEvent) => {
    e.preventDefault();
    void onSet(address);
  };
  return (
    <form className="plugins-link" onSubmit={set}>
      <input
        aria-label="Address of the remote"
        placeholder="https://github.com/example/plugins.git"
        value={address}
        maxLength={1000}
        spellCheck={false}
        onChange={(e) => setAddress(e.target.value)}
      />
      <button type="submit" disabled={works || !address.trim()}>
        Set…
      </button>
    </form>
  );
}
