// The app's own sections on the page of a machine.

import {
  Code,
  type Hyperspanner,
  letReachOthers,
  type Machine,
  type MachineSize,
  type MachineStatus,
  newJoinCommand,
  removeMachine,
  renameMachine,
  SessionLink,
  setMachineSleepAfter,
  setUpSSH,
  sleepAfter,
  sshSetup,
  updateMachine,
  useMachines,
  useProjects,
  useSessions,
} from "hyperspanner";
import { type FormEvent, type ReactNode, useEffect, useState } from "react";
import { useAgain } from "./again.ts";
import { canDelete, DeleteButton, isDeleting, Needs, Notices, Power, SleepSelect, stepOf } from "./created.tsx";
import { closeOffer, noteToken, offerCommand, useOffer } from "./offer.ts";
import { PersonalState, ProjectOnMachine } from "./projects.tsx";
import { useRun } from "./run.ts";

export function addMachineSections(app: Hyperspanner): void {
  app.addMachineSection({ id: "overview", title: "Overview", Section: Overview });
  app.addMachineSection({ id: "sessions", title: "Sessions", Section: Sessions });
  app.addMachineSection({ id: "projects", title: "Projects", Section: ProjectsHere });
  app.addMachineSection({ id: "settings", title: "Settings", Section: Settings });
}

type Props = { machine: Machine };

const Failed = ({ text }: { text: string | null }) =>
  text && (
    <p className="error" role="alert">
      {text}
    </p>
  );

/** The overview of the page that shows. */
let overview: HTMLElement | null = null;

/** For a button further down whose result shows in the overview, which can be out of sight. */
function goToOverview(): void {
  overview?.scrollIntoView();
  overview?.focus({ preventScroll: true });
}

function Overview({ machine }: Props) {
  const { id, update, size, state, needs } = machine;
  const { failed, run } = useRun();
  const { value: ssh, problem } = useAgain(sshSetup);
  const status = useMachines()?.find((m) => m.id === id);
  const error = status?.connection.state === "connecting" ? status.connection.error : null;
  const updating = update && !update.error ? `Updating to version ${update.version}` : null;
  // The head of the page has the state in a word, so this adds only what that leaves out.
  const more = updating ?? stepOf(machine) ?? error;
  const host = ssh?.hosts[id];
  return (
    <div
      className="machine-overview"
      tabIndex={-1}
      ref={(el) => {
        overview = el;
      }}
    >
      <Failed text={failed ?? problem} />
      <Command machine={machine} />
      {status && <OtherVersion status={status} />}
      {update?.error && (
        <div className="machine-notice">
          <p className="machines-warning">
            The runner could not update itself to version {update.version} of your server, and goes on in its old
            version.
          </p>
          <Code code={update.error} />
          <div className="machines-buttons">
            <button type="button" onClick={() => void run(() => updateMachine(id))}>
              Try again
            </button>
          </div>
        </div>
      )}
      {machine.sameKey && (
        <div className="machine-notice">
          <p className="machines-warning">
            The server refused a second computer with the key of this machine. It may be a clone. To use both, add the
            clone as a machine of its own.
          </p>
        </div>
      )}
      {machine.backend && <Notices machine={machine} run={run} />}
      <dl className="machine-facts">
        {more && <Fact name="State">{more}</Fact>}
        {size && <Fact name="Size">{sizeText(size)}</Fact>}
        {state === "running" && !isDeleting(machine) && needs && (
          <Fact name="Kept awake by">{needs.length ? <Needs needs={needs} /> : "Nothing"}</Fact>
        )}
        <Fact name="Web">
          {status?.web ? (
            <>
              <code>{status.web}</code>
              <span className="machines-quiet"> for each port</span>
            </>
          ) : (
            <span className="machines-quiet">Your server has no web addresses.</span>
          )}
        </Fact>
        {ssh && (
          <Fact name="SSH">
            {ssh.on && host ? (
              <code>ssh {host}</code>
            ) : ssh.on ? (
              <span className="machines-quiet">The machine has no name for SSH yet.</span>
            ) : (
              <span className="machine-inline">
                <span className="machines-quiet">Not set up on this computer</span>
                <button type="button" onClick={() => void run(setUpSSH)}>
                  Set up SSH…
                </button>
              </span>
            )}
          </Fact>
        )}
      </dl>
      {machine.backend && <Power machine={machine} run={run} />}
    </div>
  );
}

const Fact = ({ name, children }: { name: string; children: ReactNode }) => (
  <div>
    <dt>{name}</dt>
    <dd>{children}</dd>
  </div>
);

const number = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });

const sizeText = ({ cpus, memoryMiB, diskGiB }: MachineSize) =>
  `${cpus} processor${cpus === 1 ? "" : "s"}, ${number.format(memoryMiB / 1024)} GiB of memory, ${number.format(diskGiB)} GiB of disk`;

function Command({ machine: { id, unusedToken } }: Props) {
  const offer = useOffer(id);
  // biome-ignore lint/correctness/useExhaustiveDependencies: a command that came after the list is to take note of it too
  useEffect(() => noteToken(id, unusedToken), [id, unusedToken, offer]);
  if (!offer) return null;
  return (
    <section className="machine-notice" aria-label="Command for the machine">
      <p>Run this on the machine:</p>
      <Code code={offer.command} />
      <p className="machines-quiet">
        It installs the runner, or updates it, and joins the machine. It works once, and for ten minutes, until{" "}
        {new Date(offer.until).toLocaleTimeString(undefined, { timeStyle: "short" })}.
      </p>
      <div className="machines-buttons">
        <button type="button" onClick={closeOffer}>
          Close
        </button>
      </div>
    </section>
  );
}

function OtherVersion({ status: { connection } }: { status: MachineStatus }) {
  if (connection.state !== "wrong-version") return null;
  const { version, app, appInstallCommand, runnerInstallCommand } = connection;
  return (
    <section className="machine-notice" aria-label="Different versions">
      <p className="machines-warning">
        The runner on the machine speaks version {version} of the protocol, and this app speaks version {app}. The
        sessions there go on.
      </p>
      <p>
        {version > app
          ? "Run this in a terminal on this Mac to install the app that belongs to the server."
          : "The machine updates its runner by itself, which takes about a minute, and the app then connects to it. If nothing changes, run this on the machine."}
      </p>
      <Code code={version > app ? appInstallCommand : runnerInstallCommand} />
    </section>
  );
}

function Sessions({ machine: { id } }: Props) {
  const sessions = useSessions()
    ?.filter((s) => s.machine === id)
    .toReversed();
  if (!sessions?.length) return <p className="machines-quiet">No sessions.</p>;
  return (
    <ul className="machine-rows" aria-label="Sessions of the machine">
      {sessions.map((s) => (
        <li key={s.id}>
          <SessionLink session={s.id} />
          <span className="machines-quiet" title={s.folder}>
            {s.folder.split("/").findLast(Boolean) ?? s.folder}
            {!s.open && ", closed"}
          </span>
        </li>
      ))}
    </ul>
  );
}

function ProjectsHere({ machine }: Props) {
  const { failed, run } = useRun();
  const projects = useProjects().filter((p) => p.machine === machine.id);
  if (!projects.length && !machine.setup) return <p className="machines-quiet">No projects.</p>;
  return (
    <>
      <Failed text={failed} />
      {projects.length === 0 && <p className="machines-quiet">No projects.</p>}
      <ul className="machine-projects" aria-label="Projects on the machine">
        {projects.map((project) => (
          <ProjectOnMachine key={project.name} project={project} run={run} />
        ))}
        {machine.setup && (
          <li>
            <div className="machines-name">The folder “personal” of your repo</div>
            <PersonalState machine={machine} run={run} />
          </li>
        )}
      </ul>
    </>
  );
}

function Settings({ machine }: Props) {
  const { id, state, backend } = machine;
  const { failed, run } = useRun();
  const { value: after, problem } = useAgain(sleepAfter);
  const [name, setName] = useState<string | null>(null);
  const isNew = name !== null && name.trim() !== "" && name.trim() !== machine.name;
  const rename = async (e: FormEvent) => {
    e.preventDefault();
    if (isNew && (await run(() => renameMachine(id, name.trim())))) setName(null);
  };
  const joined = state === "running" || state === "stopped";
  return (
    <>
      <Failed text={failed ?? problem} />
      <form className="machine-name" onSubmit={rename}>
        <label>
          Name
          <input
            value={name ?? machine.name}
            maxLength={100}
            spellCheck={false}
            onChange={(e) => setName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key !== "Escape" || name === null) return;
              e.preventDefault(); // else the page goes back to the chat
              setName(null);
            }}
          />
        </label>
        <button type="submit" disabled={!isNew}>
          Rename
        </button>
      </form>
      {joined && !isDeleting(machine) && after !== null && (
        <SleepSelect
          label="Goes to sleep"
          value={machine.sleepAfter}
          usual={after}
          onChoose={(time) => void run(() => setMachineSleepAfter(id, time))}
        />
      )}
      <label className="machines-others">
        <input
          type="checkbox"
          checked={machine.reachesOthers}
          onChange={(e) => void run(() => letReachOthers(id, e.target.checked))}
        />
        Its agents may manage my machines
      </label>
      <div className="machines-buttons">
        {/* The server gives one that it creates its token itself. */}
        {state !== "creating" && state !== "joining" && state !== "gone" && (
          <button
            type="button"
            onClick={() =>
              void run(async () => {
                const command = await newJoinCommand(id);
                if (!command) return;
                offerCommand(command);
                goToOverview();
              })
            }
          >
            New command…
          </button>
        )}
        {(!backend || state === "gone") && (
          <button type="button" onClick={() => void run(() => removeMachine(id))}>
            Remove…
          </button>
        )}
        {canDelete(machine) && <DeleteButton machine={machine} run={run} onDone={goToOverview} />}
      </div>
    </>
  );
}
