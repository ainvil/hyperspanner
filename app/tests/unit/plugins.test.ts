import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Entry, Hyperspanner, ToolCard } from "hyperspanner";
import { expect, test } from "vitest";
import { parseKey, pressedKey } from "../../src/renderer/mods/keys.ts";
import { activeCommands, loadMod, toolCard } from "../../src/renderer/mods/registry.ts";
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
  const command = { name: "a", description: "A" };
  expect(untyped((app) => app.addCommand({ name: "a" }))).toThrow("the `description` of a command is not a text");
  expect(untyped((app) => app.addCommand({ ...command, name: "/a" }))).toThrow('the name "/a" has a slash or a space');
  expect(untyped((app) => app.addCommand({ ...command, key: "K" }))).toThrow('the key "K" needs Mod, Ctrl or Alt');
  expect(untyped((app) => [app.addCommand(command), app.addCommand(command)])).toThrow("two commands with the name");
  expect(activeCommands()).toEqual([]);
  expect(untyped((app) => app.addTheme({ name: "a", colors: { paper: "red" } }))).toThrow('a colour "paper", which');
  const item = { id: "a", after: () => true, View: Card };
  expect(untyped((app) => [app.addTimelineItem(item), app.addTimelineItem(item)])).toThrow("two timeline items");
  expect(untyped((app) => app.addComposerButton({ id: "a" }))).toThrow("the `label` of a button is not a text");
  const button = { id: "a", label: "A" };
  expect(untyped((app) => [app.addComposerButton(button), app.addComposerButton(button)])).toThrow("two buttons with");
  expect(modOf("bash")).toBeUndefined();
});

test("a mod's command wins its name and its key, and both go back once the mod is gone", () => {
  const add =
    (name: string, key?: string): Entry =>
    (app) =>
      app.addCommand({ name, key, description: name, run: () => {} });
  const now = () => activeCommands().map(({ added, key }) => [added.mod, added.value.name, key]);
  const removes = [loadMod({ name: "app", api: 1 }, add("panel", "Mod+J"))];
  const ctrlJ = parseKey("Mod+J");
  removes.push(loadMod({ name: "b", api: 1 }, add("mine", "mod+j"), { id: "b", installed: 1 }));
  expect(now()).toEqual([
    ["app", "panel", null],
    ["b", "mine", ctrlJ],
  ]);
  removes.push(loadMod({ name: "a", api: 1 }, add("panel"), { id: "a", installed: 2 }));
  expect(now()).toEqual([
    ["b", "mine", ctrlJ],
    ["a", "panel", null],
  ]);
  removes.pop()?.();
  removes.pop()?.();
  expect(now()).toEqual([["app", "panel", ctrlJ]]);
  removes.pop()?.();
});

test("a key is found whatever character it types", () => {
  const press = (key: string, code: string, ...held: ("ctrlKey" | "altKey" | "shiftKey" | "metaKey")[]) =>
    pressedKey({
      key,
      code,
      ...{ ctrlKey: false, altKey: false, shiftKey: false, metaKey: false },
      ...Object.fromEntries(held.map((name) => [name, true])),
    });
  expect(press("K", "KeyK", "shiftKey", "ctrlKey")).toBe(parseKey("shift+Ctrl+k"));
  expect(press("˚", "KeyK", "altKey")).toBe(parseKey("Alt+K")); // Option on a Mac
  expect(press("!", "Digit1", "shiftKey", "altKey")).toBe(parseKey("Alt+Shift+1"));
  expect(press("л", "KeyK", "ctrlKey")).toBe(parseKey("Ctrl+K")); // a Russian keyboard
  expect(press("t", "KeyK", "ctrlKey")).toBe(parseKey("Ctrl+T")); // Dvorak
  expect(press(";", "KeyZ", "ctrlKey")).not.toBe(parseKey("Ctrl+Z"));
  expect(press("Dead", "KeyE", "altKey")).toBe(parseKey("Alt+E"));
  expect(press(" ", "Space", "ctrlKey")).toBe(parseKey("Ctrl+Space"));
  expect(press("F5", "F5")).toBe(parseKey("f5"));
  expect(press("k", "KeyK")).not.toBe(parseKey("Ctrl+K"));
  for (const wrong of ["", "Mod+", "Hyper+K", "Mod+ä", "Mod+K+L", "Escape"])
    expect(() => parseKey(wrong)).toThrow("is not a key such as");
  expect(() => parseKey("Mod+C")).toThrow("is for selecting and copying text");
  expect(() => parseKey("Shift+K")).toThrow("needs Mod, Ctrl or Alt");
});

test("the guide shows the samples as they are", () => {
  const docs = join(import.meta.dirname, "../../docs");
  const guide = readFileSync(join(docs, "mods.md"), "utf8");
  const samples = readdirSync(join(docs, "samples"));
  expect(samples).toHaveLength(4);
  for (const sample of samples)
    expect(guide).toContain(`\`\`\`tsx\n${readFileSync(join(docs, "samples", sample, "index.tsx"), "utf8")}\`\`\``);
});

test("the mod that was installed last wins, also after another one has loaded again", () => {
  const installed = { a: 1, b: 2 };
  const load = (id: "a" | "b") => loadMod({ name: id, api: 1 }, cards("bash"), { id, installed: installed[id] });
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
