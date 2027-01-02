import { Autocomplete } from "@base-ui/react/autocomplete";
import { Dialog } from "@base-ui/react/dialog";
import { useEffect, useRef, useState } from "react";
import type { Project } from "../../shared/api.ts";
import { machineProblem } from "../ConnectionBar.tsx";
import { isReachable, machineOf, report, sessionOnScreen, sleeps, startSession, useApp } from "../store.ts";
import { MachineSelect, useChosenMachine } from "./MachineSelect.tsx";
import { isCloned, projectOf, setupProblem } from "./projects.ts";
import { Select } from "./Select.tsx";

export function NewSession() {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger className="button new-session">New session</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="backdrop" />
        <Dialog.Popup className="dialog">
          <Dialog.Title className="dialog-title">New session</Dialog.Title>
          <StartForm onStarted={() => setOpen(false)} />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

/**
 * The name of the project in which the next session probably starts: that of the one on screen, or an empty text if it has
 * none. Without a session on screen, it is the first project in which one can start.
 */
function usualProject(projects: Project[]): string {
  const session = sessionOnScreen();
  return (session ? projectOf(session, projects) : (projects.find((p) => p.machine) ?? projects[0]))?.name ?? "";
}

/** Starts a session in a project, or in any folder of a machine. */
function StartForm({ onStarted }: { onStarted: () => void }) {
  const projects = useApp((s) => s.projects);
  const [chosen, setChosen] = useState(() => usualProject(projects));
  const project = projects.find((p) => p.name === chosen);
  const repos = project?.folders ?? [];
  /**
   * What the person can choose from in the project. The empty text is the project's folder itself, which is there before the
   * repos are, so an agent can also work in it if they could not be cloned.
   */
  const inProject = project && !isCloned(project) ? ["", ...repos] : repos.length > 1 ? [...repos, ""] : repos;
  const [chosenRepo, setRepo] = useState<string | null>(null);
  const repo = inProject.find((r) => r === chosenRepo) ?? inProject[0];

  const sessions = useApp((s) => s.sessions);
  const [chosenMachine, setMachine] = useChosenMachine();
  const ofProject = useApp((s) => machineOf(s, project?.machine ?? undefined));
  const machine = project ? ofProject : chosenMachine;
  const there = sessions?.filter((s) => s.machine === machine?.id) ?? [];
  const folders = [...new Set(there.toReversed().map((s) => s.folder))];
  const [typed, setTyped] = useState<string | null>(null);
  const typedFolder = typed ?? folders[0] ?? "~/";
  const folder = project ? `~/projects/${project.name}${repo ? `/${repo}` : ""}` : typedFolder;
  const incomplete = project?.machine ? setupProblem(project.name, project.setup) : null;
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const reachable = isReachable(machine);
  /** Counts up with each start, and once the person goes on with another choice or without the dialog. */
  const attempt = useRef(0);
  useEffect(
    () => () => {
      attempt.current++;
    },
    [],
  );
  const choose = (set: (value: string) => void) => (value: string) => {
    set(value);
    attempt.current++;
    setStarting(false);
    setError(null);
  };

  const start = async (e: React.FormEvent) => {
    e.preventDefault();
    if (starting || !machine || !reachable) return;
    setStarting(true);
    setError(null);
    const mine = ++attempt.current;
    const wanted = () => attempt.current === mine;
    try {
      await startSession(folder.trim(), machine.id, undefined, wanted);
      if (wanted()) onStarted();
    } catch (e) {
      if (!wanted()) return report(e);
      setError((e as Error).message);
      setStarting(false);
    }
  };

  return (
    <form onSubmit={start}>
      {projects.length > 0 && (
        <Select id="project" label="Project" value={project?.name ?? ""} onChoose={choose(setChosen)}>
          {projects.map(({ name }) => (
            <option key={name}>{name}</option>
          ))}
          <option value="">No project</option>
        </Select>
      )}
      {inProject.length > 1 && (
        <Select id="repo" label="Repo" value={repo ?? ""} onChoose={choose(setRepo)}>
          {inProject.map((name) => (
            <option key={name} value={name}>
              {name || (repos.length > 1 ? "All of them, in the project’s folder" : "None, only the project’s folder")}
            </option>
          ))}
        </Select>
      )}
      {!project && <MachineSelect machine={machine} onChoose={choose(setMachine)} />}
      {!project && <FolderInput folder={typedFolder} folders={folders} onType={setTyped} />}
      {project && !project.machine && (
        <p className="machine-problem" role="status">
          “{project.name}” is on no machine, so a session cannot start in it. The panel “Projects” can put it on one.
        </p>
      )}
      {incomplete && (
        <p className="machine-problem" role="status">
          {incomplete}
        </p>
      )}
      {project && machine && !reachable && (
        <p className="machine-problem" role="status">
          {machineProblem(machine)}
        </p>
      )}
      {machine && sleeps(machine) && (
        <p className="machine-sleeps" role="status">
          {machine.connection.state === "waking"
            ? machineProblem(machine)
            : `“${machine.name}” is asleep. It wakes up for the session.`}
        </p>
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      <div className="dialog-buttons">
        <Dialog.Close className="button">Cancel</Dialog.Close>
        <button type="submit" className="button primary" disabled={starting || !reachable || !folder.trim()}>
          {starting ? "Starting…" : "Start"}
        </button>
      </div>
    </form>
  );
}

type FolderProps = { folder: string; folders: string[]; onType: (folder: string) => void };

/** Any folder of a machine. It suggests those `folders` that match what the person has typed. */
function FolderInput({ folder, folders, onType }: FolderProps) {
  const matches = folders.filter((f) => f !== folder && f.toLowerCase().includes(folder.toLowerCase()));
  const [suggesting, setSuggesting] = useState(false);
  return (
    <Autocomplete.Root
      items={folders}
      filteredItems={matches}
      value={folder}
      onValueChange={onType}
      open={suggesting && matches.length > 0}
      onOpenChange={setSuggesting}
      openOnInputClick
    >
      <label htmlFor="folder">Folder on the machine</label>
      <Autocomplete.Input id="folder" className="input" spellCheck={false} autoFocus />
      <Autocomplete.Portal>
        <Autocomplete.Positioner className="suggestions-at" sideOffset={4}>
          <Autocomplete.Popup className="popup suggestions">
            <Autocomplete.List>
              {(item: string) => (
                <Autocomplete.Item key={item} value={item} className="popup-item">
                  {item}
                </Autocomplete.Item>
              )}
            </Autocomplete.List>
          </Autocomplete.Popup>
        </Autocomplete.Positioner>
      </Autocomplete.Portal>
    </Autocomplete.Root>
  );
}
