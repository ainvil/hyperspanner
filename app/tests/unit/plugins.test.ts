import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Entry, Hyperspanner, ToolCard } from "hyperspanner";
import { expect, test } from "vitest";
import { parseKey, pressedKey } from "../../src/renderer/plugins/keys.ts";
import { activeCommands, loadPlugin, toolCard } from "../../src/renderer/plugins/registry.ts";
import { random } from "./random.ts";

const Card = () => null;
const cards =
  (...tools: string[]) =>
  (app: Hyperspanner) => {
    for (const tool of tools) app.addToolCard({ tool, Card });
  };
const pluginOf = (tool: string) => toolCard(tool)?.plugin;

test("a plugin's card wins over the app's own, and a card for one tool over a general one", () => {
  const removeApp = loadPlugin({ name: "app", api: 2 }, cards("bash", "*"));
  const removePlugin = loadPlugin({ name: "plugin", api: 2 }, cards("Bash", "figma"));
  expect([pluginOf("bash"), pluginOf("figma"), pluginOf("other")]).toEqual(["plugin", "plugin", "app"]);
  const removeGeneral = loadPlugin({ name: "general", api: 2 }, cards("*"));
  expect([pluginOf("BASH"), pluginOf("other")]).toEqual(["plugin", "general"]);
  removePlugin();
  removeGeneral();
  expect([pluginOf("bash"), pluginOf("figma"), pluginOf("other")]).toEqual(["app", "app", "app"]);
  removeApp();
  expect(pluginOf("bash")).toBeUndefined();
});

test("the build of an old mod loads too", () => {
  const remove = loadPlugin({ name: "mod", api: 1 }, cards("bash"));
  expect(pluginOf("bash")).toBe("mod");
  remove();
});

test("plugins that load and go in any order leave the cards of those that are loaded", () => {
  for (let run = 0; run < 100; run++) {
    const r = random(run);
    const loaded: { name: string; tools: string[]; remove: () => void }[] = [];
    for (let step = 0; step < 30; step++) {
      if (loaded.length && r(9) < 4) loaded.splice(r(loaded.length), 1)[0]?.remove();
      else {
        const name = `plugin ${step}`;
        const tools = ["a", "b", "*"].filter(() => r(2) === 0);
        loaded.push({ name, tools, remove: loadPlugin({ name, api: 2 }, cards(...tools)) });
      }
      const last = (tool: string) => loaded.findLast((plugin) => plugin.tools.includes(tool))?.name;
      for (const tool of ["a", "b", "c"]) expect(pluginOf(tool)).toBe(last(tool) ?? last("*"));
    }
    for (const plugin of loaded) plugin.remove();
  }
});

test("a plugin for another version of the API, and one that throws as it starts, add nothing and are named", () => {
  expect(() => loadPlugin({ name: "newer", api: 3 }, cards("bash"))).toThrow(
    "The plugin “newer” is for version 3 of the plugin API, and this app has version 2.",
  );
  const broken = (app: Hyperspanner) => {
    cards("bash")(app);
    throw new Error("no luck");
  };
  expect(() => loadPlugin({ name: "broken", api: 2 }, broken)).toThrow("The plugin “broken” could not start: no luck");
  const asynchronous = (async () => {}) as unknown as Entry;
  expect(() => loadPlugin({ name: "async", api: 2 }, asynchronous)).toThrow(
    "The plugin “async” could not start: its entry",
  );
  type Untyped = Record<keyof Hyperspanner, (value: object) => void>;
  const untyped = (add: (app: Untyped) => void) => () =>
    loadPlugin({ name: "untyped", api: 2 }, add as unknown as Entry);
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
  expect(pluginOf("bash")).toBeUndefined();
});

test("a plugin's command wins its name and its key, and both go back once the plugin is gone", () => {
  const add =
    (name: string, key?: string): Entry =>
    (app) =>
      app.addCommand({ name, key, description: name, run: () => {} });
  const now = () => activeCommands().map(({ added, key }) => [added.plugin, added.value.name, key]);
  const removes = [loadPlugin({ name: "app", api: 2 }, add("panel", "Mod+J"))];
  const ctrlJ = parseKey("Mod+J");
  removes.push(loadPlugin({ name: "b", api: 2 }, add("mine", "mod+j"), { id: "b", installed: 1 }));
  expect(now()).toEqual([
    ["app", "panel", null],
    ["b", "mine", ctrlJ],
  ]);
  removes.push(loadPlugin({ name: "a", api: 2 }, add("panel"), { id: "a", installed: 2 }));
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

test("the guide shows the small samples as they are, and links the larger ones", () => {
  const docs = join(import.meta.dirname, "../../docs");
  const guide = readFileSync(join(docs, "plugins.md"), "utf8");
  const small = ["answer-length", "commit", "dusk", "plan-first"];
  const samples = readdirSync(join(docs, "samples"));
  expect(samples).toHaveLength(8);
  for (const sample of samples)
    if (small.includes(sample))
      expect(guide).toContain(`\`\`\`tsx\n${readFileSync(join(docs, "samples", sample, "index.tsx"), "utf8")}\`\`\``);
    else expect(guide).toContain(`](samples/${sample}/)`);
});

test("the plugin that was installed last wins, also after another one has loaded again", () => {
  const installed = { a: 1, b: 2 };
  const load = (id: "a" | "b") => loadPlugin({ name: id, api: 2 }, cards("bash"), { id, installed: installed[id] });
  const removes = [load("b"), load("a")];
  expect(pluginOf("bash")).toBe("b");
  removes[1]?.();
  removes[1] = load("a");
  expect(pluginOf("bash")).toBe("b");
  for (const remove of removes) remove();
});

test("the cleanup function runs once the plugin is removed, and the plugin can add nothing after that", () => {
  let add = (_card: ToolCard) => {};
  let cleaned = 0;
  const remove = loadPlugin({ name: "plugin", api: 2 }, (app) => {
    add = app.addToolCard;
    return () => {
      cleaned++;
    };
  });
  expect(cleaned).toBe(0);
  remove();
  expect(cleaned).toBe(1);
  add({ tool: "bash", Card });
  expect(pluginOf("bash")).toBeUndefined();
});
