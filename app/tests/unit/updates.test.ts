import type { Hyperspanner } from "hyperspanner";
import { expect, test, vi } from "vitest";
import { loadPlugin } from "../../src/renderer/plugins/registry.ts";
import { deliverUpdate, noteReached } from "../../src/renderer/plugins/updates.ts";
import type { Plugin, ServerPart } from "../../src/shared/api.ts";
import { random } from "./random.ts";

const plugin = (id: string, state: ServerPart["state"] | null, machinePart: Plugin["machinePart"]): Plugin => ({
  ...{ id, name: id, api: 2, hash: "1", changed: null, error: null, created: "2027-01-01T12:00:00Z" },
  ...{
    machine: "m1",
    folder: `/${id}`,
    stays: false,
    off: false,
    server: state && { state, error: "" },
    machinePart,
    agentPart: null,
  },
});

function load(id: string): { app: Hyperspanner; remove(): void } {
  let app: Hyperspanner | undefined;
  const remove = loadPlugin(
    { name: id, api: 2 },
    (given) => {
      app = given;
    },
    { id, installed: 0 },
  );
  if (!app) throw new Error("the entry function did not run");
  return { app, remove };
}

test("a call gets the ID of the plugin from the app, and its error comes from the place of the call", async () => {
  const callServerPart = vi.fn(async () => "fine");
  vi.stubGlobal("window", { hyperspanner: { callServerPart } });
  const [a, b] = [load("a"), load("b")];
  expect(await a.app.callServer("status", 1, { deep: [2] })).toBe("fine");
  await b.app.callServer("status");
  expect(callServerPart.mock.calls).toEqual([
    ["a", "status", [1, { deep: [2] }]],
    ["b", "status", []],
  ]);
  callServerPart.mockRejectedValueOnce(new Error("no luck"));
  const error = await a.app.callServer<Error>("status").catch((e) => e as Error);
  expect(error.message).toBe("no luck");
  expect(error.stack).toContain("updates.test.ts");
  await expect(a.app.callServer("")).rejects.toThrow("the name of a function is not a text");
  const callMachinePart = vi.fn(async () => "there");
  vi.stubGlobal("window", { hyperspanner: { callMachinePart } });
  expect(await a.app.callMachine({ machine: "m1" }, "status", 1)).toBe("there");
  await b.app.callMachine({ machine: "m2", wake: true }, "status");
  expect(callMachinePart.mock.calls).toEqual([
    ["a", "m1", false, "status", [1]],
    ["b", "m2", true, "status", []],
  ]);
  await expect(a.app.callMachine({ machine: "" }, "status")).rejects.toThrow("the ID of a machine is not a text");
  for (const { remove } of [a, b]) remove();
  vi.unstubAllGlobals();
});

test("an update reaches what listens for that plugin, until it ends that or the plugin goes", () => {
  const [a, b] = [load("a"), load("b")];
  const heard: string[] = [];
  const end = a.app.onUpdate((value) => heard.push(`first ${value}`));
  a.app.onUpdate(() => {
    throw new Error("a listener that fails does not keep the others from theirs");
  });
  a.app.onUpdate((value) => heard.push(`second ${value}`));
  b.app.onUpdate((value, machine) => heard.push(`other ${value} ${machine}`));
  deliverUpdate("a", 1, null);
  end();
  deliverUpdate("a", 2, null);
  deliverUpdate("b", 3, "m1");
  a.remove();
  deliverUpdate("a", 4, null);
  a.app.onUpdate(() => heard.push("after its end"));
  deliverUpdate("a", 5, null);
  expect(heard).toEqual(["first 1", "second 1", "second 2", "other 3 m1"]);
  b.remove();
});

test("whatever happens in between, a plugin hears that it can have missed updates once one of its parts is reached again", () => {
  const states = ["asks", "not_connected", "starting", "running", "failed", null] as const;
  const yes = ["asks", "allowed", null] as const;
  for (let run = 0; run < 100; run++) {
    const r = random(run);
    const ids = ["a", "b"] as const;
    const missed = { a: 0, b: 0 };
    const expected = { a: 0, b: 0 };
    const reached = new Map<string, { server: boolean; machine: boolean }>();
    noteReached([]);
    const loaded = ids.map(load);
    for (const [i, { app }] of loaded.entries())
      app.onUpdate(
        () => {},
        () => {
          missed[i === 0 ? "a" : "b"]++;
        },
      );
    for (let step = 0; step < 30; step++) {
      const cut = r(6) === 0; // the app's own connection ends
      const list = cut ? [] : ids.map((id) => plugin(id, states[r(states.length)] ?? null, yes[r(yes.length)] ?? null));
      noteReached(list);
      for (const id of ids) {
        const p = list.find((p) => p.id === id);
        const now = { server: p?.server?.state === "running", machine: p?.machinePart === "allowed" };
        const then = reached.get(id);
        if ((now.server && !then?.server) || (now.machine && !then?.machine)) expected[id]++;
        reached.set(id, now);
      }
      expect(missed).toEqual(expected);
    }
    for (const { remove } of loaded) remove();
  }
});
