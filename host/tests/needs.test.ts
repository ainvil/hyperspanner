// What speaks against an end of the host, as the op `needs` and the registry say it (protocol.md "What the host still does").

import assert from "node:assert/strict";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { idle, running, sleep, startHost } from "./harness.ts";

const call = (...ids: string[]) => ({
  assistant: { tools: ids.map((id) => ({ id, name: "bash", args: { command: id } })) },
});
const ask = { method: "confirm", title: "Push?" };
const status = (subagents: number, processes: number) => ({
  ui: { method: "setStatus", statusKey: "pi-chat-running", statusText: JSON.stringify({ subagents, processes }) },
});
const QUIET = { works: false, subagents: 0, processes: 0 };
const WORKS = { ...QUIET, works: true };
const asks = (c: ChatClient) => c.state.dialog !== null;

/** A host with this scenario, and what it says: the op at once, and the registry soon after. */
async function start(name: string, scenario: object) {
  const h = await startHost({ name: `needs-${name}`, scenario });
  await h.client.waitFor(idle, 10_000);
  return {
    h,
    c: h.client,
    async says(want: object, when?: string) {
      assert.deepEqual(await h.client.req("needs"), want, when);
      const registry = () => {
        const { works, subagents, processes } = h.registry!;
        return { works, subagents, processes };
      };
      for (let i = 0; i < 50 && JSON.stringify(registry()) !== JSON.stringify(want); i++) await sleep(20);
      assert.deepEqual(registry(), want);
    },
  };
}

test("needs: a run, until it has ended, and not a chat that is only open", async () => {
  const { h, c, says } = await start("run", { default: [call("t1"), { hang: 60_000 }] });
  try {
    await says(QUIET);
    await c.req("send", { text: "go" });
    await says(WORKS);
    await c.req("abort");
    await c.waitFor(idle, 10_000);
    await says(QUIET);
  } finally {
    await h.stop();
  }
});

test("needs: not a run that only waits for an answer, unless a message waits behind the question", async () => {
  const { h, c, says } = await start("question", {
    default: [call("t1"), { dialog: ask }, { hang: 60_000 }],
  });
  try {
    await c.req("send", { text: "go" });
    await c.waitFor(asks, 10_000);
    await says(QUIET);
    await c.req("send", { text: "then this", mode: "followUp" });
    await says(WORKS);
    await c.req("queue_remove", { message: c.state.queue.followUpIds[0] });
    await says(QUIET);
    await c.req("dialog_answer", { dialog: c.state.dialog.id, confirmed: true });
    await says(WORKS);
  } finally {
    await h.stop();
  }
});

test("needs: a question that times out, one beside a tool that runs, and a command's question, which no later host asks again", async () => {
  const again = { once: false };
  const { h, c, says } = await start("other", {
    prompts: [
      { match: "^timeout", steps: [call("t1"), { dialog: { ...ask, timeout: 600_000 } }], ...again },
      { match: "^beside", steps: [call("t2", "t3"), { dialog: ask }], ...again },
    ],
    extensionCommands: { ask: [{ dialog: ask }] },
  });
  try {
    for (const text of ["timeout", "beside", "/ask"]) {
      await c.req("send", { text });
      await c.waitFor(asks, 10_000);
      await says(WORKS, text);
      await c.req("dialog_answer", { dialog: c.state.dialog.id, cancelled: true });
      await c.waitFor((x) => idle(x) && !asks(x), 10_000);
      await says(QUIET);
    }
  } finally {
    await h.stop();
  }
});

test("needs: the subagents and processes that Pi's extensions run, which no client sees as a status, until Pi ends", async () => {
  const { h, c, says } = await start("counts", { extensionCommands: { run: [status(2, 1)], crash: [{ crash: 1 }] } });
  try {
    await c.req("send", { text: "/run" });
    await says({ works: false, subagents: 2, processes: 1 });
    assert.deepEqual(c.state.statuses, []);
    assert.ok(!running(c));
    await c.req("send", { text: "/crash" });
    await c.waitFor((x) => x.state.phase === "exited", 10_000);
    await says(QUIET);
  } finally {
    await h.stop();
  }
});
