import { createRequire } from "node:module";
import type { Hyperspanner } from "hyperspanner";
import { expect, test } from "vitest";
import { ModLoader } from "../../src/renderer/mods/loader.ts";
import * as react from "../../src/renderer/mods/modules/react.ts";
import { modFrames, modOf } from "../../src/renderer/mods/problems.ts";
import { toolCard } from "../../src/renderer/mods/registry.ts";
import type { Mod } from "../../src/shared/api.ts";
import { modUrl, parseModUrl } from "../../src/shared/modules.ts";
import { random } from "./random.ts";

const created = "2027-01-01T12:00:00Z";
const mod = (id: string, hash: string | null): Mod => ({
  ...{ id, name: id, api: 1, hash, changed: null, error: null, created },
  ...{ machine: "m1", folder: `/${id}`, linked: true },
});

test("whatever order the builds arrive in, the newest of each mod runs, once and after the cleanup of the last", async () => {
  for (let run = 0; run < 100; run++) {
    const r = random(run);
    const arriving: (() => void)[] = [];
    const running = new Map<string, string>();
    const loader = new ModLoader((url) => {
      const { id, hash } = parseModUrl(url) ?? { id: "", hash: "" };
      const entry = (app: Hyperspanner) => {
        expect(running.has(id)).toBe(false);
        running.set(id, hash);
        app.addToolCard({ tool: id, Card: () => null });
        return () => running.delete(id);
      };
      return new Promise((resolve) => arriving.push(() => resolve({ default: entry as never })));
    });
    const list = new Map<string, string>();
    const arrive = async () => {
      arriving.splice(r(arriving.length), 1)[0]?.();
      await new Promise(setImmediate);
    };
    for (let step = 0; step < 20; step++) {
      const id = ["a", "b"][r(2)] ?? "";
      if (r(4) === 0) list.delete(id);
      else list.set(id, String(r(3))); // a build can come back
      loader.update([...list].map(([id, hash]) => mod(id, hash)));
      if (r(2)) await arrive();
    }
    while (arriving.length) await arrive();
    expect([...running].sort()).toEqual([...list].sort());
    for (const id of ["a", "b"]) expect(toolCard(id)?.mod).toBe(list.has(id) ? id : undefined);
    loader.update([]);
    expect(running.size).toBe(0);
  }
});

test("a mod whose next build fails keeps the version that the app has", async () => {
  const loader = new ModLoader(async () => ({
    default: (app: Hyperspanner) => app.addToolCard({ tool: "x", Card: () => null }),
  }));
  loader.update([mod("a", "1")]);
  await new Promise(setImmediate);
  loader.update([{ ...mod("a", "1"), error: "broken" }]);
  expect(toolCard("x")?.mod).toBe("a");
  loader.update([]);
  expect(toolCard("x")).toBeUndefined();
});

test("a mod's address holds any ID", () => {
  for (const id of ["clock", "my mod (2)", "a/b?c#d%20", "é:日本"])
    expect(parseModUrl(modUrl(id, "12ab", 3))).toEqual({ id, hash: "12ab" });
  expect(parseModUrl("app://hyperspanner/index.html")).toBeNull();
});

test("an error names the build and the functions of the mod that led to it, and an error of the app names none", () => {
  const error = new Error("no");
  const url = modUrl("my mod (2)", "12ab", 1);
  error.stack = `Error: no\n    at get (app://hyperspanner/assets/index.js:1:2)\n    at press (${url}:3:4)\n    at ${url}:5:6`;
  expect(modOf(error)).toEqual({ id: "my mod (2)", hash: "12ab" });
  expect(modFrames(error)).toBe("in press\nin a function without a name");
  expect(modOf("a text", url)).toEqual({ id: "my mod (2)", hash: "12ab" });
  expect(modOf(new Error("no"), "app://hyperspanner/assets/index.js")).toBeNull();
});

test("a mod gets all of React that is not internal, unstable or for tests", () => {
  const all = Object.keys(createRequire(import.meta.url)("react"));
  const names = all.filter((name) => !/^(__|unstable_|act$|captureOwnerStack$)/.test(name));
  expect(Object.keys(react).sort()).toEqual([...names, "default"].sort());
});
