// The pages of a long history (protocol.md "history").

import assert from "node:assert/strict";
import { join } from "node:path";
import { test } from "node:test";
import { idle, piSession, startHost, tempDir, text } from "./harness.ts";

const TURNS = 180;

/** Starts a host on a session of several pages: each turn is a prompt, a tool call and an answer. */
async function longChat(name: string) {
  const dir = tempDir(name);
  const file = join(dir, "long.jsonl");
  piSession(
    file,
    dir,
    "2026-01-01T00:00:00.000Z",
    Array.from({ length: TURNS }, (_, i) => [
      text("user", `question ${i}`),
      {
        ...text("assistant", ""),
        content: [{ type: "toolCall", id: `c${i}`, name: "bash", arguments: { command: "ls" } }],
        stopReason: "toolUse",
      },
      {
        role: "toolResult",
        toolCallId: `c${i}`,
        toolName: "bash",
        content: [{ type: "text", text: "out" }],
        isError: false,
        timestamp: 1,
      },
      { ...text("assistant", `answer ${i}`), stopReason: "stop" },
    ]).flat(),
  );
  const h = await startHost({ name, dir, session: file });
  await h.client.waitFor((x) => idle(x) && x.items.length > 0, 10_000, "the history");
  return h;
}

test("history: the snapshot holds the newest items, and the pages before it lead to the first one without a gap", async () => {
  const h = await longChat("history-pages");
  try {
    const c = h.client;
    assert.equal(c.items.length, 200);
    assert.equal(c.hasOlder, true);
    let all = c.items;
    for (let hasOlder = true; hasOlder; ) {
      const page = await c.req("history", { before: all[0].id, limit: 150 });
      assert.ok(page.items.length <= 150);
      all = [...page.items, ...all];
      hasOlder = page.hasOlder;
    }
    assert.equal(new Set(all.map((x) => x.id)).size, all.length);
    assert.deepEqual(
      all.map((x) => (x.kind === "tool" ? x.output : x.text)),
      Array.from({ length: TURNS }, (_, i) => [`question ${i}`, "out", `answer ${i}`]).flat(),
    );
    assert.equal((await c.req("history", { before: c.items[0].id })).items.length, 100, "the default");
    assert.deepEqual(await c.req("history", { before: all[0].id }), { items: [], hasOlder: false });
    await assert.rejects(c.req("history", { before: "u-gone" }), /needs `before`/);
  } finally {
    await h.stop();
  }
});
