import { expect, test } from "vitest";
import { keepSame } from "../../src/renderer/machine/details.ts";
import { standingOf, warningsOf } from "../../src/renderer/machine/standing.ts";
import type { Machine, MachineConnection, MachineStatus, Project, Setup } from "../../src/shared/api.ts";

const status = (patch: Partial<MachineStatus> = {}): MachineStatus => ({
  ...{ id: "m1", name: "box", asks: false, setup: null, web: null, connection: { state: "connected" } },
  ...patch,
});
const machine = (patch: Partial<Machine> = {}): Machine => ({
  ...{ id: "m1", name: "box", created: "2027-01-01T00:00:00Z", connected: true, sameKey: false, unusedToken: false },
  ...{ reachesOthers: false, update: null, backend: "fake", size: null, wanted: "running", state: "running" },
  ...{ error: null, sleepAfter: null, needs: [], deletion: null, setup: null },
  ...patch,
});
const project = (name: string, patch: Partial<Project>): Project => ({
  ...{ name, repos: [], folders: [], size: null, machine: "m1", machines: ["m1"] },
  ...{ setup: null, updateEvery: null, leaving: null },
  ...patch,
});
const failed = (step?: Setup["step"]): Setup => ({ state: "failed", step, outOfDate: false });

test("a machine has words and a mark for each state, also before the app has read the list", () => {
  const words = (connection: MachineConnection, patch?: Partial<Machine>) => {
    const standing = standingOf(status({ connection }), patch && machine(patch));
    return `${standing.mark}: ${standing.words}`;
  };
  const lost: MachineConnection = { state: "connecting", error: "not connected" };
  expect(words({ state: "connected" })).toBe("on: Connected");
  expect(words({ state: "asleep" })).toBe("asleep: Asleep");
  expect(words({ state: "waking" })).toBe("moves: Waking up");
  expect(words({ state: "connecting", error: null })).toBe("off: Connecting");
  expect(words(lost)).toBe("off: Not connected");
  // The app has no connection to these, and the server knows why.
  expect(words(lost, { state: "creating" })).toBe("moves: Being created");
  expect(words(lost, { state: "joining" })).toBe("moves: Being set up");
  expect(words(lost, { state: "gone" })).toBe("off: Gone");
  expect(words({ state: "asleep" }, { state: "stopped", wanted: "running" })).toBe("moves: Starts");
  expect(words({ state: "connected" }, { wanted: "stopped" })).toBe("moves: Shuts down");
  const deletion = (step: "asking" | "deleting") => ({ deletion: { id: "d", step, loss: null } });
  expect(words({ state: "connected" }, deletion("deleting"))).toBe("moves: Being deleted");
  expect(words({ state: "connected" }, deletion("asking"))).toBe("on: Connected");
});

test("each thing that a machine needs from the person is a warning, and nothing else is", () => {
  expect(warningsOf(status(), undefined, [])).toEqual([]);
  const fine = [project("shop", { setup: { state: "done", outOfDate: false } }), project("new", {})];
  expect(warningsOf(status({ connection: { state: "asleep" } }), machine(), fine)).toEqual([]);
  // While a machine is set up, the error is that of an earlier try.
  expect(warningsOf(status(), machine({ state: "joining", error: "no" }), [])).toEqual([]);
  expect(warningsOf(status(), machine({ update: { version: "2" } }), [])).toEqual([]);

  const all = warningsOf(
    status({ asks: true, setup: failed("setup") }),
    machine({ error: "no", update: { version: "2", error: "no" }, sameKey: true }),
    [
      project("shop", { setup: failed("clone") }),
      project("blog", { setup: failed("update") }),
      project("old", { leaving: { id: "l", step: "asking", loss: null } }),
      project("stuck", { setup: failed("teardown"), leaving: { id: "l", step: "failed", loss: null } }),
      project("elsewhere", { setup: failed(), machine: "m2" }),
    ],
  );
  expect(all).toEqual([
    "Waits for your answer",
    "The last step has failed",
    "Setup has failed",
    "Setup of “shop” has failed",
    "Update of “blog” has failed",
    "“old” waits for your answer",
    "“stuck” could not leave",
    "Runner could not update",
    "Second computer refused",
  ]);
  expect(warningsOf(status(), machine({ state: "gone", error: "no" }), [])).toEqual(["Does not exist any more"]);
});

test("a machine without a change stays the same object, and so does a list without one", () => {
  const before = [machine(), machine({ id: "m2" })];
  expect(keepSame(before, structuredClone(before))).toBe(before);
  const now = keepSame(before, [machine(), machine({ id: "m2", connected: false })]);
  expect(now[0]).toBe(before[0]);
  expect(now[1]?.connected).toBe(false);
  expect(keepSame(before, [machine()])).toHaveLength(1);
  expect(keepSame(null, before)).toEqual(before);
});
