import type { MachineStatus, Project, Session } from "../../shared/api.ts";

/** The project that the session belongs to, also if the project has moved to another machine since. */
export const projectOf = (session: Session, projects: Project[]): Project | undefined =>
  projects.find((p) => p.name === session.project && p.machines.includes(session.machine));

/** `project`: whether these are the sessions of a project. The others are in a group for each machine. */
export type Group = { project: boolean; id: string; name: string; sessions: Session[] };

/** The projects in their order, and then the machines in theirs, each with its newest session first. */
export function groupSessions(sessions: Session[], projects: Project[], machines: MachineStatus[]): Group[] {
  const all = sessions.toReversed().map((session) => ({ session, project: projectOf(session, projects) }));
  const of = (is: (one: (typeof all)[number]) => boolean) => all.filter(is).map(({ session }) => session);
  return [
    ...projects.map((p) => ({ project: true, id: p.name, name: p.name, sessions: of(({ project }) => project === p) })),
    ...machines.map((m) => ({
      project: false,
      id: m.id,
      name: m.name,
      sessions: of(({ session, project }) => !project && session.machine === m.id),
    })),
  ].filter((group) => group.sessions.length > 0);
}

/** The name of a repo's folder in the folder of its project, as the server's protocol says. */
export function repoFolder(address: string): string {
  return (
    address
      .replace(/\/+$/, "")
      .replace(/\.git$/, "")
      .split(/[/:]/)
      .at(-1) ?? ""
  );
}
