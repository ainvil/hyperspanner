import type { Entry, Hyperspanner, ToolCard } from "hyperspanner";
import { expect, test } from "vitest";
import { loadMod, toolCard } from "../../src/renderer/mods/registry.ts";
import { random } from "./random.ts";

const Card = () => null;
const cards =
  (...tools: string[]) =>
  (app: Hyperspanner) => {
    for (const tool of tools) app.addToolCard({ tool, Card });
  };
const modOf = (tool: string) => toolCard(tool)?.mod;

test("a mod's card wins over the app's own, and a card for one tool over a general one", () => {
  const removeApp = loadMod({ name: "app", api: 1 }, cards("bash", "*"));
  const removeMod = loadMod({ name: "mod", api: 1 }, cards("Bash", "figma"));
  expect([modOf("bash"), modOf("figma"), modOf("other")]).toEqual(["mod", "mod", "app"]);
  const removeGeneral = loadMod({ name: "general", api: 1 }, cards("*"));
  expect([modOf("BASH"), modOf("other")]).toEqual(["mod", "general"]);
  removeMod();
  removeGeneral();
  expect([modOf("bash"), modOf("figma"), modOf("other")]).toEqual(["app", "app", "app"]);
  removeApp();
  expect(modOf("bash")).toBeUndefined();
});

test("mods that load and go in any order leave the cards of those that are loaded", () => {
  for (let run = 0; run < 100; run++) {
    const r = random(run);
    const loaded: { name: string; tools: string[]; remove: () => void }[] = [];
    for (let step = 0; step < 30; step++) {
      if (loaded.length && r(9) < 4) loaded.splice(r(loaded.length), 1)[0]?.remove();
      else {
        const name = `mod ${step}`;
        const tools = ["a", "b", "*"].filter(() => r(2) === 0);
        loaded.push({ name, tools, remove: loadMod({ name, api: 1 }, cards(...tools)) });
      }
      const last = (tool: string) => loaded.findLast((mod) => mod.tools.includes(tool))?.name;
      for (const tool of ["a", "b", "c"]) expect(modOf(tool)).toBe(last(tool) ?? last("*"));
    }
    for (const mod of loaded) mod.remove();
  }
});

test("a mod for another version of the API, and one that throws as it starts, add nothing and are named", () => {
  expect(() => loadMod({ name: "newer", api: 2 }, cards("bash"))).toThrow(
    "The mod “newer” is for version 2 of the mod API, and this app has version 1.",
  );
  const broken = (app: Hyperspanner) => {
    cards("bash")(app);
    throw new Error("no luck");
  };
  expect(() => loadMod({ name: "broken", api: 1 }, broken)).toThrow("The mod “broken” could not start: no luck");
  const asynchronous = (async () => {}) as unknown as Entry;
  expect(() => loadMod({ name: "async", api: 1 }, asynchronous)).toThrow("The mod “async” could not start: its entry");
  type Untyped = Record<keyof Hyperspanner, (value: object) => void>;
  const untyped = (add: (app: Untyped) => void) => () => loadMod({ name: "untyped", api: 1 }, add as unknown as Entry);
  expect(untyped((app) => app.addToolCard({ tools: "bash", Card }))).toThrow(
    "start: the `tool` of a card is not a text",
  );
  expect(untyped((app) => app.addPanel({ id: "a", title: {} }))).toThrow("start: the `title` of a panel is not a text");
  const panel = { id: "a", title: "A", Panel: Card };
  expect(untyped((app) => [app.addPanel(panel), app.addPanel(panel)])).toThrow('two panels with the ID "a"');
  expect(modOf("bash")).toBeUndefined();
});

test("a mod that loads again keeps its place", () => {
  const load = (folder: string) => loadMod({ name: folder, api: 1 }, cards("bash"), folder);
  const removes = [load("b"), load("a")];
  expect(modOf("bash")).toBe("b");
  removes[1]?.();
  removes[1] = load("a");
  expect(modOf("bash")).toBe("b");
  for (const remove of removes) remove();
});

test("the cleanup function runs once the mod is removed, and the mod can add nothing after that", () => {
  let add = (_card: ToolCard) => {};
  let cleaned = 0;
  const remove = loadMod({ name: "mod", api: 1 }, (app) => {
    add = app.addToolCard;
    return () => {
      cleaned++;
    };
  });
  expect(cleaned).toBe(0);
  remove();
  expect(cleaned).toBe(1);
  add({ tool: "bash", Card });
  expect(modOf("bash")).toBeUndefined();
});
