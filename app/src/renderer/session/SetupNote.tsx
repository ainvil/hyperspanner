import type { Session } from "../../shared/api.ts";
import { projectOf, setupProblem } from "../sessions/projects.ts";
import { machineOf, useApp } from "../store.ts";

/** Below the header: what can be missing for the agent, since the machine or a project there is not set up completely. */
export function SetupNote({ session }: { session: Session }) {
  const projects = useApp((s) => s.projects);
  const machine = useApp((s) => machineOf(s, session.machine));
  const own = projectOf(session, projects);
  const problems = [
    // Null can also mean that the runner is an older one, which never says it.
    machine?.setup ? setupProblem(machine.name, machine.setup) : null,
    ...projects
      .filter((p) => p.machine === session.machine && !p.leaving && p.setup && (!own || own === p))
      .map((p) => setupProblem(p.name, p.setup)),
  ].filter(Boolean);
  if (!problems.length) return null;
  return (
    <div className="session-note" data-level="warning" role="status">
      <p className="session-note-text">{[...problems, "The panel “Projects” shows more."].join("\n")}</p>
    </div>
  );
}
