// What the agents ask the person for: the changes of a branch, the link of a folder, or a machine for a project. The notices above
// the chat show the same as the panels with the plugins and with the projects.

import {
  acceptBranch,
  answerLinkRequest,
  answerProjectRequest,
  type BranchChanges,
  branchChanges,
  Diff,
  type FileChange,
  type PluginRequest,
  type ProjectRequest,
  refuseBranch,
  SessionLink,
  usePlugins,
} from "hyperspanner";
import { useCallback, useEffect, useState } from "react";

/** Names a request for as long as it waits. A branch keeps its name when it gets another commit. */
export const requestKey = (q: PluginRequest) => q.branch ?? `${q.machine} ${q.folder}`;

/** `onLater`: hides the request for now. */
export function Request({ request, onLater }: { request: PluginRequest; onLater?: () => void }) {
  const [looks, setLooks] = useState(false);
  const [problem, setProblem] = useState("");
  const [works, setWorks] = useState(false);
  /** The commit that the person has looked at. Their no is for that one, also if the branch has another one by now. */
  const [seen, setSeen] = useState("");
  const run = async (action: () => Promise<unknown>) => {
    setProblem("");
    setWorks(true);
    try {
      await action();
    } catch (e) {
      setProblem((e as Error).message);
    }
    setWorks(false);
  };
  const { machine, machineName, folder, branch } = request;
  const no = () =>
    branch === undefined ? answerLinkRequest(machine, folder, false) : refuseBranch(branch, seen || request.commit);
  return (
    <div className="request">
      <div className="request-head">
        {branch === undefined ? (
          <p role="status">
            <SessionLink session={request.session} name={request.title || "New session"} /> asks to link the folder{" "}
            <code>{folder}</code> on “{machineName}”. Its code then runs in your apps. {problem}
          </p>
        ) : (
          <p role="status">
            {machine
              ? `“${machineName}” asks to change your plugins or projects with the branch “${branch}”.`
              : `Somebody has pushed changes of your plugins or projects to the remote on “${machineName}”.`}{" "}
            Nothing of it runs before your yes. {problem}
          </p>
        )}
        <div className="machines-buttons">
          {branch === undefined ? (
            <button type="button" disabled={works} onClick={() => run(() => answerLinkRequest(machine, folder, true))}>
              Link…
            </button>
          ) : (
            <button type="button" aria-expanded={looks} onClick={() => setLooks(!looks)}>
              {looks ? "Hide the changes" : "Look at the changes"}
            </button>
          )}
          <button type="button" disabled={works} onClick={() => run(no)}>
            Say no
          </button>
          {onLater && (
            <button type="button" onClick={onLater}>
              Later
            </button>
          )}
        </div>
      </div>
      {looks && branch !== undefined && <Branch branch={branch} newest={request.commit} onSeen={setSeen} />}
    </div>
  );
}

export const projectRequestKey = (q: ProjectRequest) => `${q.project} ${q.machine}`;

/** The request to put a project on a machine, whose `name` the person knows. */
export function PlaceRequest({
  request: { project, machine, by },
  name,
  onLater,
}: {
  request: ProjectRequest;
  name: string;
  onLater?: () => void;
}) {
  const [problem, setProblem] = useState("");
  const [works, setWorks] = useState(false);
  const answer = async (yes: boolean) => {
    setProblem("");
    setWorks(true);
    try {
      await answerProjectRequest(project, machine, yes);
    } catch (e) {
      setProblem((e as Error).message);
    }
    setWorks(false);
  };
  return (
    <div className="request">
      <div className="request-head">
        <p role="status">
          <SessionLink session={by.session} name={by.title || "New session"} /> on “{by.machineName}” asks to put the
          project <b>{project}</b> on “{name}”. Its scripts then run there, and the machine can read the secrets of the
          project. {problem}
        </p>
        <div className="machines-buttons">
          <button type="button" disabled={works} onClick={() => answer(true)}>
            Put it there…
          </button>
          <button type="button" disabled={works} onClick={() => answer(false)}>
            Say no
          </button>
          {onLater && (
            <button type="button" onClick={onLater}>
              Later
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

/**
 * All that the branch changes, and the button for the yes. What it shows stays while the person reads, also if the branch gets
 * another commit, the `newest`. Their yes does not count for that one.
 */
function Branch({ branch, newest, onSeen }: { branch: string; newest: string; onSeen: (commit: string) => void }) {
  const [changes, setChanges] = useState<BranchChanges | null>(null);
  const [problem, setProblem] = useState("");
  const [works, setWorks] = useState(false);
  const plugins = usePlugins();
  const read = useCallback(
    () =>
      branchChanges(branch).then(
        (changes) => {
          setChanges(changes);
          onSeen(changes.commit);
        },
        (e) => setProblem((e as Error).message),
      ),
    [branch, onSeen],
  );
  useEffect(() => {
    void read();
  }, [read]);
  const accept = async () => {
    if (!changes) return;
    setProblem("");
    setWorks(true);
    try {
      await acceptBranch(branch, changes);
    } catch (e) {
      setProblem((e as Error).message);
      await read();
    }
    setWorks(false);
  };
  const hidden = changes?.files.filter((file) => file.hidden) ?? [];
  const linked = plugins?.filter((p) => p.folder && changes?.plugins.some((c) => c.id === p.id)) ?? [];
  return (
    <section className="request-changes" aria-label={`Changes of ${branch}`}>
      {problem && (
        <p className="error request-error" role="alert">
          {problem}
        </p>
      )}
      {!changes && !problem && <p className="machines-quiet">Reading the changes…</p>}
      {changes && (
        <>
          <p>
            {changes.text} <span className="machines-quiet">{changes.author}</span>
          </p>
          <Summary changes={changes} />
          {linked.map((p) => (
            <p key={p.id} className="machines-quiet">
              The plugin “{p.name}” is linked to {p.folder}. That folder runs in place of this change until you end the
              link.
            </p>
          ))}
          {changes.files.some(({ path }) => !path.startsWith("plugins/")) && (
            <p className="machines-quiet">
              After your yes, your machines also run the scripts “setup” and “update” that the branch has in “personal”
              and in the folders of your projects, and the script “teardown” of a project that leaves its machine.
            </p>
          )}
          {hidden.length > 0 && (
            <p className="machines-warning">
              The app cannot show what changes in these files, since they are no text or too long:{" "}
              {hidden.map((file) => file.path).join(", ")}
            </p>
          )}
          {changes.problem && <p className="machines-warning">{changes.problem}</p>}
          <Files key={changes.commit + changes.main} files={changes.files} />
          <div className="machines-buttons">
            {changes.commit !== newest ? (
              <button type="button" onClick={() => void read()}>
                The branch has changed. Show the new changes
              </button>
            ) : (
              !changes.problem && (
                <button type="button" disabled={works} onClick={accept}>
                  {works ? "One moment…" : "Accept these changes…"}
                </button>
              )
            )}
          </div>
        </>
      )}
    </section>
  );
}

const PART = {
  app: "in your apps",
  server: "on your server",
  machine: "as your user on your machines",
  agent: "with the agent, as your user",
};

/** Names the scripts of a project that differ, or is empty. */
function scriptsText(project: string, files: FileChange[]): string {
  const scripts = ["setup", "update", "teardown"].flatMap((script) => {
    const file = files.find(({ path }) => path === `projects/${project}/${script}`);
    return file ? [`${script} (${file.change})`] : [];
  });
  return scripts.length ? ` Scripts: ${scripts.join(", ")}.` : "";
}

/** The plugins and projects that change, before the files in them. */
function Summary({ changes: { plugins, projects, files } }: { changes: BranchChanges }) {
  return (
    <ul aria-label="What changes">
      {plugins.map(({ id, change, parts, packages }) => (
        <li key={`plugin ${id}`}>
          The plugin <b>{id}</b> is {change}
          {parts.length > 0 && `, and runs ${parts.map((part) => PART[part]).join(" and ")}`}.
          {packages.length > 0 && ` Packages from npm: ${packages.map(packageText).join(", ")}.`}
        </li>
      ))}
      {projects.map(({ name, change, repos }) => (
        <li key={`project ${name}`}>
          The project <b>{name}</b> is {change}
          {repos && repos.length > 0 && `, with the repos ${repos.join(", ")}`}.{scriptsText(name, files)}
        </li>
      ))}
    </ul>
  );
}

const packageText = ({ name, before, after }: BranchChanges["plugins"][number]["packages"][number]) =>
  before && before === after
    ? `${name} ${after} (with other files)`
    : before && after
      ? `${name} ${before} → ${after}`
      : `${name} ${after || before}${after ? "" : " (removed)"}`;

/** How many files show at first, and with each click. Each one takes time to draw. */
const SOME = 50;

export function Files({ files }: { files: FileChange[] }) {
  const [shown, setShown] = useState(SOME);
  return (
    <>
      {files.slice(0, shown).map(({ path, change, diff, hidden, kind }) => (
        <div key={path}>
          <p className="plugins-folder">
            <code>{path}</code> {change}
            {kind && ` (${kind})`}
          </p>
          {diff && <Diff diff={diff} name={path} />}
          {hidden && <p className="machines-quiet">Not shown, since it is no text or too long.</p>}
        </div>
      ))}
      {files.length > shown && (
        <button type="button" onClick={() => setShown(shown + SOME)}>
          Show more of the {files.length} files
        </button>
      )}
    </>
  );
}
