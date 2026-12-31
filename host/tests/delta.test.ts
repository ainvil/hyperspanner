// Streaming deltas (src/delta.ts): what a client rebuilds from them equals the item the host holds.

import assert from "node:assert/strict";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { applyDelta, makeDelta } from "../src/delta.ts";
import { idle, startHost } from "./harness.ts";

test("delta: applyDelta rebuilds the next item from the previous one", () => {
  const prev = { id: "a1", kind: "assistant", ts: 1, text: "one", streaming: true, error: "x" };
  const { error: _, ...withoutError } = prev;
  for (const [next, fields] of [
    [{ ...prev, text: "one two" }, ["textAppend"]],
    [{ ...prev, text: "ZZZ" }, ["text"]], // not a prefix
    [{ ...prev, streaming: false, usage: { input: 1 } }, ["streaming", "usage"]], // finishing
    [withoutError, ["unset"]],
    [{ ...prev }, []],
  ] as [Record<string, unknown>, string[]][]) {
    const { id, kind, d, ...changes } = makeDelta(prev, next);
    assert.deepEqual(Object.keys(changes).sort(), fields);
    assert.deepEqual(applyDelta(prev, { id, kind, d, ...changes }), next);
  }
});

// The answer streams as thinking, then prose with fences; one client takes deltas from the start, one
// joins mid-stream (a snapshot, then deltas), one never does. All end with the same items.
test("delta: clients with deltas, from the start and joining mid-stream, end with the same items as one without", async () => {
  const text = Array.from(
    { length: 40 },
    (_, i) => `Paragraph ${i} with **bold** words.\n\n${i % 5 === 2 ? "```ts\nconst x = " + i + ";\n```\n\n" : ""}`,
  ).join("");
  const thinking = Array.from({ length: 20 }, (_, i) => `Step ${i} of the plan.`).join(" ");
  const h = await startHost({
    name: "delta",
    speed: 1,
    scenario: { default: [{ assistant: { thinking, text, chunk: 20 } }] },
  });
  try {
    const full = h.client;
    await full.waitFor(idle, 15_000, "started");
    const lean = await h.connect({ deltas: true });
    await full.req("send", { text: "go" });
    await full.waitFor(
      (c: any) => c.items.some((i: any) => i.kind === "assistant" && i.streaming && i.text.length > text.length / 3),
      60_000,
      "mid-stream",
    );
    const late = await h.connect({ deltas: true });
    const done = (c: any) =>
      c.state.phase === "idle" && c.items.some((i: any) => i.kind === "assistant" && !i.streaming);
    for (const c of [full, lean, late]) await c.waitFor(done, 60_000, "done");
    assert.ok(
      full.items.some((i: any) => i.kind === "thinking"),
      "the answer had a thinking item",
    );
    assert.deepEqual(lean.items, full.items);
    assert.deepEqual(late.items, full.items);
    assert.deepEqual([...lean.seqErrors, ...late.seqErrors], []);
    const bytes = (c: ChatClient) =>
      c.records.filter((r: any) => r.t === "patch").reduce((a: number, r: any) => a + JSON.stringify(r).length, 0);
    assert.ok(bytes(lean) < bytes(full) / 2, `${bytes(lean)} vs ${bytes(full)}`);
  } finally {
    await h.stop();
  }
});
