import { getSharedHighlighter } from "@pierre/diffs";
import { expect, test, vi } from "vitest";
import { diffFromEdits } from "../../../host/src/tools.ts";
import { duration } from "../../src/renderer/components/Card.tsx";
import { Highlighted, type Line, THEME } from "../../src/renderer/components/highlight.ts";
import { parsePatch } from "../../src/renderer/components/patch.ts";
import { random } from "./random.ts";

const CODE = `/* a comment
over lines */
export const text = \`a \${1 + 2}
b\`;

function f(x: number) { return "é𝒳" + x; }
`;

test("code that grows in any steps gets the colours that it gets at once", { timeout: 30_000 }, async () => {
  const highlighter = await getSharedHighlighter({ themes: [THEME], langs: ["ts"] });
  const plain = (lines: Line[]) => lines.map((line) => line.map(({ content, color }) => [content, color]));
  const whole = plain(new Highlighted(highlighter, "ts").read(CODE));
  expect(whole.map((line) => line.map(([content]) => content).join("")).join("\n")).toBe(CODE);
  expect(new Set(whole.flat().map(([, color]) => color)).size).toBeGreaterThan(3);
  for (let run = 0; run < 50; run++) {
    const r = random(run);
    const growing = new Highlighted(highlighter, "ts");
    if (r(3) === 0) growing.read("something else\nentirely");
    for (let end = 0; end < CODE.length; end += r(20)) growing.read(CODE.slice(0, end));
    growing.read(CODE);
    expect(plain(growing.read(CODE))).toEqual(whole);
  }
});

test("a line gets all of its colours, however slow the machine is", async () => {
  const highlighter = await getSharedHighlighter({ themes: [THEME], langs: ["ts"] });
  const whole = new Highlighted(highlighter, "ts").read(CODE);
  let now = Date.now();
  // On this clock, a second passes between any two looks at it.
  const clock = vi.spyOn(Date, "now").mockImplementation(() => {
    now += 1000;
    return now;
  });
  try {
    expect(new Highlighted(highlighter, "ts").read(CODE)).toEqual(whole);
  } finally {
    clock.mockRestore();
  }
});

test("the diff of an edit that pi has not made yet has its lines, but no numbers", () => {
  for (let run = 0; run < 100; run++) {
    const r = random(run);
    const lines = () => Array.from({ length: 1 + r(4) }, () => ["-- old", "@@ x", "+", "a", ""][r(5)]);
    const edits = Array.from({ length: 1 + r(3) }, () => ({ old: lines(), new: lines() }));
    const diff = diffFromEdits("q.sql", {
      edits: edits.map((e) => ({ oldText: `${e.old.join("\n")}\n`, newText: `${e.new.join("\n")}\n` })),
    });
    const patch = parsePatch(diff ?? "");
    const count = (side: "old" | "new") => edits.reduce((n, e) => n + e[side].length, 0);
    expect(patch).toMatchObject({ numbered: false, added: count("new"), removed: count("old") });
  }
});

test("a patch keeps its numbers, and text that is no diff gives none", () => {
  const patch = parsePatch("--- q.sql\n+++ q.sql\n@@ -10,2 +10,2 @@\n a\n--- old\n+-- new\n");
  expect(patch).toMatchObject({ numbered: true, lines: 3, added: 1, removed: 1 });
  expect(patch?.file.hunks[0]?.additionStart).toBe(10);
  expect(parsePatch("Not a diff")).toBeNull();
  expect(parsePatch("")).toBeNull();
});

test("the time that a tool took", () => {
  expect([undefined, 999, 1000, 59_949, 59_950, 119_700, 3_600_000].map(duration)).toEqual([
    null,
    null,
    "1.0s",
    "59.9s",
    "1m 0s",
    "2m 0s",
    "60m 0s",
  ]);
});
