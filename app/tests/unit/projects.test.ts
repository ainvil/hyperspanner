import { expect, test } from "vitest";
import { groupSessions, isCloned, setupProblem } from "../../src/renderer/sessions/projects.ts";
import type { MachineStatus, Project, Session, Setup } from "../../src/shared/api.ts";

const machine = (id: string): MachineStatus => ({
  id,
  name: `box ${id}`,
  asks: false,
  setup: null,
  web: null,
  connection: { state: "asleep" },
});
const project = (name: string, machines: string[]): Project => ({
  ...{ name, repos: [], folders: [], size: null, machine: null, machines },
  ...{ setup: null, updateEvery: null, leaving: null },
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

test("what can be missing in a project, and whether its repos are there", () => {
  const of = (setup: Partial<Setup> | null) => {
    const full = setup && { state: "waiting" as const, outOfDate: false, ...setup };
    return [setupProblem("shop", full)?.split(",")[0], isCloned({ ...project("shop", []), setup: full })];
  };
  const ran = "2027-01-01T12:00:00Z";
  expect(of(null)).toEqual(["“shop” is not set up yet", false]);
  expect(of({})).toEqual(["“shop” is not set up yet", false]);
  expect(of({ state: "running", step: "clone" })).toEqual(["“shop” is not set up yet", false]);
  expect(of({ state: "running", step: "setup" })).toEqual(["“shop” is not set up yet", true]);
  expect(of({ state: "failed", step: "clone" })).toEqual(["The setup of “shop” has failed", false]);
  expect(of({ state: "failed", step: "setup" })).toEqual(["The setup of “shop” has failed", true]);
  expect(of({ state: "failed", step: "update", ran })).toEqual(["The last update of “shop” has failed", true]);
  expect(of({ state: "running", step: "update", ran })).toEqual([undefined, true]);
  expect(of({ state: "done" })).toEqual([undefined, true]);
});
