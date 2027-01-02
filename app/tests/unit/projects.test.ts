import { expect, test } from "vitest";
import { groupSessions } from "../../src/renderer/sessions/projects.ts";
import type { MachineStatus, Project, Session } from "../../src/shared/api.ts";

const machine = (id: string): MachineStatus => ({
  id,
  name: `box ${id}`,
  asks: false,
  connection: { state: "asleep" },
});
const project = (name: string, machines: string[]): Project => ({
  name,
  folders: [],
  machine: null,
  machines,
  setup: null,
});
const session = (id: string, machine: string, project?: string) => ({ id, machine, project }) as Session;

test("each session is in the group of its project, or else in that of its machine", () => {
  const sessions = [
    session("1", "m1", "shop"),
    session("2", "m2", "shop"), // the project was there before
    session("3", "m3", "shop"), // and never here
    session("4", "m1", "none"), // a folder that is no project
    session("5", "m1"),
    session("6", "m1", "blog"),
    session("7", "m1", "shop"),
  ];
  const projects = [project("blog", ["m1"]), project("empty", ["m1"]), project("shop", ["m2", "m1"])];
  const groups = groupSessions(sessions, projects, ["m1", "m2", "m3"].map(machine));
  expect(groups.map((g) => [g.isProject, g.name, ...g.sessions.map((s) => s.id)])).toEqual([
    [true, "blog", "6"],
    [true, "shop", "7", "2", "1"],
    [false, "box m1", "5", "4"],
    [false, "box m3", "3"],
  ]);
});
