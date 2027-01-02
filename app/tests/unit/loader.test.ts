import { createRequire } from "node:module";
import type { Hyperspanner } from "hyperspanner";
import { expect, test } from "vitest";
import { PluginLoader } from "../../src/renderer/plugins/loader.ts";
import * as react from "../../src/renderer/plugins/modules/react.ts";
import { pluginFrames, pluginOf } from "../../src/renderer/plugins/problems.ts";
import { toolCard } from "../../src/renderer/plugins/registry.ts";
import type { Plugin } from "../../src/shared/api.ts";
import { parsePluginUrl, pluginUrl } from "../../src/shared/modules.ts";
import { random } from "./random.ts";

const created = "2027-01-01T12:00:00Z";
const plugin = (id: string, hash: string | null): Plugin => ({
  ...{ id, name: id, api: 2, hash, changed: null, error: null, created },
  ...{ machine: "m1", folder: `/${id}`, stays: false, off: false, server: null, machinePart: null, agentPart: null },
});

test("whatever order the builds arrive in, the newest of each plugin runs, once and after the cleanup of the last", async () => {
  for (let run = 0; run < 100; run++) {
    const r = random(run);
    const arriving: (() => void)[] = [];
    const running = new Map<string, string>();
    const loader = new PluginLoader((url) => {
      const { id, hash } = parsePluginUrl(url) ?? { id: "", hash: "" };
      const entry = (app: Hyperspanner) => {
        expect(running.has(id)).toBe(false);
        running.set(id, hash);
        app.addToolCard({ tool: id, Card: () => null });
        return () => running.delete(id);
      };
      return new Promise((resolve) => arriving.push(() => resolve({ default: entry as never })));
    });
    const list = new Map<string, string | null>();
    const arrive = async () => {
      arriving.splice(r(arriving.length), 1)[0]?.();
      await new Promise(setImmediate);
    };
    for (let step = 0; step < 20; step++) {
      const id = ["a", "b"][r(2)] ?? "";
      if (r(4) === 0) list.delete(id);
      // A build can come back. Without one, the plugin has no app part any more, or its linked folder failed and `main` lost it.
      else list.set(id, ["0", "1", "2", null][r(4)] ?? null);
      loader.update([...list].map(([id, hash]) => plugin(id, hash)));
      if (r(2)) await arrive();
    }
    while (arriving.length) await arrive();
    expect([...running].sort()).toEqual([...list].filter(([, hash]) => hash !== null).sort());
    for (const id of ["a", "b"]) expect(toolCard(id)?.plugin).toBe(list.get(id) ? id : undefined);
    loader.update([]);
    expect(running.size).toBe(0);
  }
});

test("a plugin whose next build fails keeps the version that the app has", async () => {
  const loader = new PluginLoader(async () => ({
    default: (app: Hyperspanner) => app.addToolCard({ tool: "x", Card: () => null }),
  }));
  loader.update([plugin("a", "1")]);
  await new Promise(setImmediate);
  loader.update([{ ...plugin("a", "1"), error: "broken" }]);
  expect(toolCard("x")?.plugin).toBe("a");
  loader.update([]);
  expect(toolCard("x")).toBeUndefined();
});

test("a plugin that is off does not run, and comes back", async () => {
  const loader = new PluginLoader(async () => ({
    default: (app: Hyperspanner) => app.addToolCard({ tool: "y", Card: () => null }),
  }));
  loader.update([plugin("b", "1")]);
  await expect.poll(() => toolCard("y")?.plugin).toBe("b");
  loader.update([{ ...plugin("b", null), error: "broken", off: true }]);
  expect(toolCard("y")).toBeUndefined();
  loader.update([plugin("b", "1")]);
  await expect.poll(() => toolCard("y")?.plugin).toBe("b");
  loader.update([]);
});

test("a plugin's address holds any ID", () => {
  for (const id of ["clock", "my plugin (2)", "a/b?c#d%20", "é:日本"])
    expect(parsePluginUrl(pluginUrl(id, "12ab", 3))).toEqual({ id, hash: "12ab" });
  expect(parsePluginUrl("app://hyperspanner/index.html")).toBeNull();
});

test("an error names the build and the functions of the plugin that led to it, and an error of the app names none", () => {
  const error = new Error("no");
  const url = pluginUrl("my plugin (2)", "12ab", 1);
  error.stack = `Error: no\n    at get (app://hyperspanner/assets/index.js:1:2)\n    at press (${url}:3:4)\n    at ${url}:5:6`;
  expect(pluginOf(error)).toEqual({ id: "my plugin (2)", hash: "12ab" });
  expect(pluginFrames(error)).toBe("in press\nin a function without a name");
  expect(pluginOf("a text", url)).toEqual({ id: "my plugin (2)", hash: "12ab" });
  expect(pluginOf(new Error("no"), "app://hyperspanner/assets/index.js")).toBeNull();
});

test("a plugin gets all of React that is not internal, unstable or for tests", () => {
  const all = Object.keys(createRequire(import.meta.url)("react"));
  const names = all.filter((name) => !/^(__|unstable_|act$|captureOwnerStack$)/.test(name));
  expect(Object.keys(react).sort()).toEqual([...names, "default"].sort());
});
