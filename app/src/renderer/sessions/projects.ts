import type { MachineStatus, Project, Session } from "../../shared/api.ts";

/** The project that the session belongs to, also if the project has moved to another machine since. */
export const projectOf = (session: Session, projects: Project[]): Project | undefined =>
  projects.find((p) => p.name === session.project && p.machines.includes(session.machine));

/** `isProject`: whether these are the sessions of a project. The others are in a group for each machine. */
export type Group = { isProject: boolean; id: string; name: string; sessions: Session[] };

/** The projects in their order, and then the machines in theirs, each with its newest session first. */
export function groupSessions(sessions: Session[], projects: Project[], machines: MachineStatus[]): Group[] {
  const all = sessions.toReversed().map((session) => ({ session, project: projectOf(session, projects) }));
  const of = (is: (one: (typeof all)[number]) => boolean) => all.filter(is).map(({ session }) => session);
  return [
    ...projects.map((p) => ({
      isProject: true,
      id: p.name,
      name: p.name,
      sessions: of(({ project }) => project === p),
    })),
    ...machines.map((m) => ({
      isProject: false,
      id: m.id,
      name: m.name,
      sessions: of(({ session, project }) => !project && session.machine === m.id),
    })),
  ].filter((group) => group.sessions.length > 0);
}
