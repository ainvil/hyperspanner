// The app's own panel with the person's projects, which are folders of their repo on the server (server/docs/protocol.md).

import {
  addProject,
  Code,
  type Hyperspanner,
  keepProject,
  type Leaving,
  listMachines,
  type Machine,
  type Project,
  personalOutput,
  placeProject,
  projectOutput,
  type ScriptOutput,
  type Setup,
  setProjectUpdates,
  setUpdateTimes,
  takeProjectOff,
  type UpdateEvery,
  updatePersonal,
  updateProject,
  updateTimes,
  useMachineSetup,
  useProjectRequests,
  useProjects,
} from "hyperspanner";
import { type FormEvent, type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { time, useAgain } from "./again.ts";
import { SizeFields, stateOf, toSize, USUAL_SIZE } from "./created.tsx";
import { PlaceRequest, projectRequestKey } from "./requests.tsx";
import type { Run } from "./run.ts";
import { openInProject } from "./terminals.tsx";
import { TimeSelect } from "./times.tsx";

/** What the script begins with that the person writes. As long as it is only that, the project has no script. */
const EMPTY_SCRIPT = "#!/bin/bash\nset -eu\n";
const EMPTY_FORM = { name: "", repos: "", setup: EMPTY_SCRIPT, size: USUAL_SIZE, machine: null as string | null };

/** What the panel shows: the page of a project, the form for a new one, or else the list. */
type Shown = { project: string } | "new" | "list";
/** These outlive the panel, which the app mounts only while it shows. */
let lastShown: Shown = "list";
let lastForm = EMPTY_FORM;
/** Has the panel show this, while it is mounted. */
let showIn: ((shown: Shown) => void) | null = null;
let showProjects = (): void => {};

export function addProjects(app: Hyperspanner): void {
  app.addPanel({ id: "projects", title: "Projects", Panel: Projects });
  showProjects = () => app.showPanel("projects");
}

/** Shows the page of a project in the panel. */
function openProject(project: string): void {
  lastShown = { project };
  showIn?.(lastShown);
  showProjects();
}

const readLists = async () => {
  const [machines, times] = await Promise.all([listMachines(), updateTimes()]);
  return { machines, times };
};

function Projects() {
  const projects = useProjects();
  const requests = useProjectRequests();
  const { value: lists, problem: unread } = useAgain(readLists);
  const [failed, setFailed] = useState<string | null>(null);
  const [shown, setShownHere] = useState(lastShown);
  const show = (next: Shown, problem: string | null = null) => {
    lastShown = next;
    setShownHere(next);
    setFailed(problem);
  };
  useEffect(() => {
    showIn = setShownHere;
    return () => {
      showIn = null;
    };
  }, []);

  /** Runs what the person asked for. Returns false after an error or a no. */
  const run: Run = async (action) => {
    setFailed(null);
    try {
      return (await action()) !== false;
    } catch (e) {
      setFailed((e as Error).message);
      return false;
    }
  };

  const machines = lists?.machines ?? [];
  const project = typeof shown === "object" && projects.find((p) => p.name === shown.project);
  const problem = failed ?? unread;
  return (
    <div className="machines">
      {problem && (
        <p className="error projects-error" role="alert">
          {problem}
        </p>
      )}
      {lists &&
        (shown === "new" ? (
          <NewProjectForm
            machines={machines}
            run={run}
            projects={projects}
            onAdded={(name) => show({ project: name }, failed)}
            onCancel={() => show("list")}
          />
        ) : project ? (
          <ProjectPage
            key={project.name}
            project={project}
            machines={machines}
            usual={lists.times.projects}
            run={run}
            onBack={() => show("list")}
          />
        ) : (
          <>
            {requests.length > 0 && <h2>Requests that wait for you</h2>}
            {requests.map((q) => (
              <PlaceRequest key={projectRequestKey(q)} request={q} />
            ))}
            <h2>Projects</h2>
            {projects.length === 0 && (
              <p className="machines-quiet">
                You have no projects yet. A project has repos, and can have a script that gets a machine ready for them.
              </p>
            )}
            <ul aria-label="Projects">
              {projects.map((p) => (
                <li key={p.name}>
                  <button type="button" className="projects-open" onClick={() => show({ project: p.name })}>
                    {p.name}
                  </button>
                  <p className="machines-quiet">{whereIs(p, machines)}</p>
                </li>
              ))}
            </ul>
            <div className="machines-buttons">
              <button type="button" onClick={() => show("new")}>
                New project
              </button>
            </div>
            <h2>Updates</h2>
            <UpdateSelect
              label="Projects update themselves"
              value={lists.times.projects}
              onChoose={(every) => every !== null && void run(() => setUpdateTimes({ projects: every }))}
            />
            <UpdateSelect
              label="The folder “personal” updates itself"
              value={lists.times.personal}
              usual={lists.times.projects}
              onChoose={(personal) => void run(() => setUpdateTimes({ personal }))}
            />
            {machines.some((m) => m.setup) && (
              <>
                <h2>The folder “personal” on your machines</h2>
                <p className="machines-quiet">
                  Its scripts run on every machine, before those of the projects. They come from your repo.
                </p>
                <ul aria-label="The folder “personal” on your machines">
                  {machines.map(
                    (machine) =>
                      machine.setup && (
                        <li key={machine.id}>
                          <div className="machines-name">{machine.name}</div>
                          <PersonalState machine={machine} run={run} />
                        </li>
                      ),
                  )}
                </ul>
              </>
            )}
          </>
        ))}
    </div>
  );
}

/** In the list: the machine of the project, and how the project is. */
function whereIs({ machine, setup, leaving }: Project, machines: Machine[]): string {
  if (!machine) return "On no machine";
  const name = machines.find((m) => m.id === machine)?.name ?? "a machine";
  return `On ${name}. ${leaving ? LEAVING[leaving.step] : setupText(setup)}`;
}

const RUNNING: Record<NonNullable<Setup["step"]>, string> = {
  fetch: "The machine fetches your repo",
  clone: "The machine clones the repos",
  setup: "The script “setup” runs",
  update: "The script “update” runs",
  teardown: "The script “teardown” runs",
  looking: "The machine looks for what would be lost",
  deleting: "The machine deletes the project’s folder",
};
const FAILED: Record<NonNullable<Setup["step"]>, string> = {
  fetch: "The machine could not fetch your repo",
  clone: "The machine could not clone the repos",
  setup: "The script “setup” has failed",
  update: "The script “update” has failed",
  teardown: "The script “teardown” has failed",
  looking: "The machine could not look for what would be lost",
  deleting: "The machine could not delete the project’s folder",
};

function setupText(setup: Setup | null): string {
  if (!setup) return "Its machine has not said yet how far the setup is";
  const { state, step = "setup", ran, outOfDate } = setup;
  if (state === "running") return RUNNING[step];
  if (state === "failed") return FAILED[step];
  if (state === "waiting") return "Waits for its setup";
  if (outOfDate) return "Out of date, since your repo has changed";
  return ran ? `Up to date, since ${time(ran)}` : "Up to date";
}

const LEAVING: Record<Leaving["step"], string> = {
  looking: "The machine looks for what would be lost",
  asking: "It has not left the machine yet, since something would be lost",
  teardown: "It leaves the machine: its sessions are closed, and the script “teardown” runs",
  deleting: "The machine deletes the project’s folder",
  failed: "It could not leave the machine",
};

const DAY_MS = 24 * 60 * 60_000;

type StateProps = {
  setup: Setup | null;
  readOutput(): Promise<ScriptOutput>;
  onRun(): void;
};

/** How far the scripts of a project or of `personal/` are on a machine, with what they print. */
function SetupState({ setup, readOutput, onRun }: StateProps) {
  const [asked, setAsked] = useState(false);
  const running = setup?.state === "running";
  const waits = setup?.waitsSince && Date.now() - Date.parse(setup.waitsSince) > DAY_MS ? setup.waitsSince : null;
  return (
    <div className="projects-state">
      <p className={setup?.state === "failed" ? "machines-warning" : "machines-quiet"} role="status">
        {setupText(setup)}
      </p>
      {waits && (
        <p className="machines-quiet">
          An update has waited since {time(waits)} until no agent works on the machine. “Update” does not wait for that.
        </p>
      )}
      {setup?.state === "failed" && setup.error && <Code code={setup.error} />}
      {(running ? setup.step !== "fetch" : asked) && <LiveOutput read={readOutput} />}
      <div className="machines-buttons">
        {!running && setup?.state !== "waiting" && (
          <button type="button" onClick={onRun}>
            {setup?.state === "failed" ? "Run it again" : "Update"}
          </button>
        )}
        {!running && (
          <button type="button" onClick={() => setAsked(!asked)}>
            {asked ? "Hide the output" : "Show the output"}
          </button>
        )}
      </div>
    </div>
  );
}

export function PersonalState({ machine, run }: { machine: Machine; run: Run }) {
  const { id } = machine;
  // The list of the machines that the app follows is newer than the one that the panel reads.
  const setup = useMachineSetup(id);
  const read = useCallback(() => personalOutput(id), [id]);
  return <SetupState setup={setup} readOutput={read} onRun={() => void run(() => updatePersonal(id))} />;
}

/** The end of what the last script has printed, which the panel reads again as long as it shows. */
function LiveOutput({ read }: { read(): Promise<ScriptOutput> }) {
  const { value, problem } = useAgain(read);
  const box = useRef<HTMLPreElement>(null);
  const atEnd = useRef(true);
  const text = value?.output ?? "";
  // biome-ignore lint/correctness/useExhaustiveDependencies: it follows the text
  useLayoutEffect(() => {
    if (box.current && atEnd.current) box.current.scrollTop = box.current.scrollHeight;
  }, [text]);
  if (problem) return <p className="machines-quiet">The output cannot be read: {problem}</p>;
  if (!value) return null;
  if (!value.step) return <p className="machines-quiet">No script has run yet.</p>;
  return (
    <section className="projects-output" aria-label={`Output of ${value.step}`}>
      <p className="machines-quiet">
        {text ? `Output of “${value.step}”:` : `“${value.step}” has not printed anything.`}
      </p>
      {text && (
        <pre
          className="projects-printed"
          ref={box}
          onScroll={(e) => {
            const { scrollTop, scrollHeight, clientHeight } = e.currentTarget;
            atEnd.current = scrollHeight - scrollTop - clientHeight < 8;
          }}
        >
          {text}
        </pre>
      )}
    </section>
  );
}

type PageProps = {
  project: Project;
  machines: Machine[];
  /** The time for all projects. */
  usual: UpdateEvery;
  run: Run;
  onBack(): void;
};

function ProjectPage({ project, machines, usual, run, onBack }: PageProps) {
  const { name, repos, setup, leaving, updateEvery } = project;
  const machine = machines.find((m) => m.id === project.machine);
  const ofMachine = useMachineSetup(project.machine);
  const read = useCallback(() => projectOutput(name), [name]);
  const [target, setTarget] = useState<string | null>(null);
  return (
    <section aria-label={`Project ${name}`}>
      <div className="machines-buttons">
        <button type="button" onClick={onBack}>
          All projects
        </button>
      </div>
      <h2>{name}</h2>
      <ul className="projects-repos" aria-label="Repos">
        {repos.map((repo) => (
          <li key={repo}>{repo}</li>
        ))}
      </ul>
      {project.machine === null ? (
        <form
          className="projects-form"
          onSubmit={(e) => {
            e.preventDefault();
            void run(() => placeProject(name, chosen(target, machines)));
          }}
        >
          <p>It is on no machine.</p>
          <MachineChoice machines={machines} value={target} onChoose={setTarget} />
          <div className="machines-buttons">
            <button type="submit">Put it there…</button>
          </div>
        </form>
      ) : (
        <>
          <p>
            On <b>{machine?.name ?? "a machine"}</b>
            {machine && <span className="machines-quiet"> ({stateOf(machine)})</span>}
          </p>
          <div className="machines-buttons">
            <button type="button" onClick={() => project.machine && openInProject(name, project.machine)}>
              Open a terminal
            </button>
          </div>
          {leaving ? (
            <LeavingState name={name} leaving={leaving} readOutput={read} run={run} />
          ) : (
            <>
              <SetupState setup={setup} readOutput={read} onRun={() => void run(() => updateProject(name))} />
              {machine && ofMachine && ofMachine.state !== "done" && (
                <>
                  <h2>The folder “personal” on {machine.name}</h2>
                  {setup?.state === "waiting" && (
                    <p className="machines-quiet">The project waits until this has worked.</p>
                  )}
                  <PersonalState machine={machine} run={run} />
                </>
              )}
              <UpdateSelect
                label="Updates itself"
                value={updateEvery}
                usual={usual}
                onChoose={(every) => void run(() => setProjectUpdates(name, every))}
              />
              <div className="machines-buttons">
                <button type="button" onClick={() => void run(() => takeProjectOff(name))}>
                  Take it off the machine…
                </button>
              </div>
            </>
          )}
        </>
      )}
    </section>
  );
}

/** A project on the page of its machine. What works takes one line, and the rest is on the project's own page. */
export function ProjectOnMachine({ project, run }: { project: Project; run: Run }) {
  const { name, setup, leaving } = project;
  const read = useCallback(() => projectOutput(name), [name]);
  return (
    <li>
      <button
        type="button"
        className="projects-open"
        title="Show the project in the panel"
        onClick={() => openProject(name)}
      >
        {name}
      </button>
      {leaving ? (
        <LeavingState name={name} leaving={leaving} readOutput={read} run={run} />
      ) : setup?.state === "failed" || setup?.state === "running" ? (
        <SetupState setup={setup} readOutput={read} onRun={() => void run(() => updateProject(name))} />
      ) : (
        <p className="machines-quiet">{setupText(setup)}</p>
      )}
    </li>
  );
}

type LeavingProps = { name: string; leaving: Leaving; readOutput(): Promise<ScriptOutput>; run: Run };

function LeavingState({ name, leaving, readOutput, run }: LeavingProps) {
  const { step, skip, loss, error } = leaving;
  const off = (without?: boolean) => void run(() => takeProjectOff(name, without));
  const text = step === "asking" && loss?.unchecked ? "Nobody could look for what would be lost" : LEAVING[step];
  return (
    <div className="projects-state">
      <p className={step === "asking" || step === "failed" ? "machines-warning" : "machines-quiet"} role="status">
        {step === "teardown" && skip ? "It leaves the machine without its script “teardown”" : text}
      </p>
      {step === "failed" && error && <Code code={error} />}
      {step === "teardown" && !skip && <LiveOutput read={readOutput} />}
      {step !== "deleting" && (
        <div className="machines-buttons">
          {step === "asking" && (
            <button type="button" onClick={() => off()}>
              {loss?.unchecked ? "Take it off…" : "Show what, and take it off…"}
            </button>
          )}
          {step === "failed" && (
            <button type="button" onClick={() => off()}>
              Try again…
            </button>
          )}
          {(step === "failed" || step === "teardown") && !skip && (
            <button type="button" onClick={() => off(true)}>
              Take it off without “teardown”…
            </button>
          )}
          <button type="button" onClick={() => void run(() => keepProject(name))}>
            Keep it there
          </button>
        </div>
      )}
    </div>
  );
}

const NEW = "new";

const canTake = ({ state, deletion }: Machine) => state !== "gone" && (!deletion || deletion.step === "checking");

/** The machine that the form means: the one that the person has chosen, or else the first. Null is a new one. */
function chosen(value: string | null, machines: Machine[]): string | null {
  if (value === NEW) return null;
  const all = machines.filter(canTake);
  return (all.find((m) => m.id === value) ?? all[0])?.id ?? null;
}

type ChoiceProps = { machines: Machine[]; value: string | null; onChoose(value: string): void };

function MachineChoice({ machines, value, onChoose }: ChoiceProps) {
  return (
    <label>
      Machine
      <select value={chosen(value, machines) ?? NEW} onChange={(e) => onChoose(e.target.value)}>
        {machines.filter(canTake).map((m) => (
          <option key={m.id} value={m.id}>
            {m.name}
          </option>
        ))}
        <option value={NEW}>A new machine, which your server creates</option>
      </select>
    </label>
  );
}

type FormProps = {
  projects: Project[];
  machines: Machine[];
  run: Run;
  /** The project is in the repo. It can be on no machine, if that has failed. */
  onAdded(name: string): void;
  onCancel(): void;
};

function NewProjectForm({ projects, machines, run, onAdded, onCancel }: FormProps) {
  const [form, setFormHere] = useState(lastForm);
  const [adding, setAdding] = useState(false);
  /** The new name that the person has sent last. */
  const [sent, setSent] = useState<string | null>(null);
  const set = (patch: Partial<typeof form>) => {
    lastForm = { ...lastForm, ...patch };
    setFormHere(lastForm);
  };
  const { name, setup, size } = form;
  const repos = form.repos.split(/\s+/).filter(Boolean);
  const machine = chosen(form.machine, machines);
  const add = async (e: FormEvent) => {
    e.preventDefault();
    setAdding(true);
    const script = setup.trim() === EMPTY_SCRIPT.trim() ? "" : setup;
    const project = { name: name.trim(), repos, setup: script, size: machine === null ? toSize(size) : null };
    setSent(projects.some((p) => p.name === project.name) ? null : project.name);
    await run(() => addProject(project, machine));
    setAdding(false);
  };
  // Once the project is in the list, its page has the rest, also if it could not be put on a machine.
  const isThere = !adding && sent !== null && projects.some((p) => p.name === sent);
  // biome-ignore lint/correctness/useExhaustiveDependencies: onAdded is another function each time
  useEffect(() => {
    if (!isThere) return;
    lastForm = EMPTY_FORM;
    onAdded(sent);
  }, [isThere]);
  return (
    <form className="projects-form" aria-label="New project" onSubmit={(e) => void add(e)}>
      <h2>New project</h2>
      <Field label="Name" hint="Lower-case letters, digits, “-” and “_”.">
        <input value={name} maxLength={64} spellCheck={false} onChange={(e) => set({ name: e.target.value })} />
      </Field>
      <Field label="Addresses of its repos" hint="One in each line. A private repo needs a login on the machine.">
        <textarea
          rows={3}
          value={form.repos}
          spellCheck={false}
          placeholder="https://github.com/example/shop.git"
          onChange={(e) => set({ repos: e.target.value })}
        />
      </Field>
      <Field
        label="Script “setup”"
        hint="It runs on the machine after the repos are cloned, and can install what they need. You can leave it as it is."
      >
        <textarea rows={8} value={setup} spellCheck={false} onChange={(e) => set({ setup: e.target.value })} />
      </Field>
      <MachineChoice machines={machines} value={form.machine} onChoose={(machine) => set({ machine })} />
      {machine === null && <SizeFields size={size} onChange={(size) => set({ size })} />}
      <div className="machines-buttons">
        <button type="submit" disabled={adding || !name.trim() || !repos.length}>
          Add…
        </button>
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function Field({ label, hint, children }: { label: string; hint: string; children: ReactNode }) {
  return (
    <div>
      {/* biome-ignore lint/a11y/noLabelWithoutControl: the children are its control */}
      <label>
        {label}
        {children}
      </label>
      <p className="machines-quiet">{hint}</p>
    </div>
  );
}

const TIMES: UpdateEvery[] = [1, 7, 30, "never"];

function everyText(every: UpdateEvery): string {
  if (every === "never") return "never";
  if (every === 1) return "every day";
  return every === 7 ? "every week" : `every ${every} days`;
}

type UpdateProps = {
  label: string;
  value: UpdateEvery | null;
  /** The time for all projects, which null follows. */
  usual?: UpdateEvery;
  onChoose(every: UpdateEvery | null): void;
};

const UpdateSelect = ({ usual, ...props }: UpdateProps) => (
  <TimeSelect
    {...props}
    times={TIMES}
    text={everyText}
    usual={usual === undefined ? undefined : { of: "all projects", time: usual }}
  />
);
