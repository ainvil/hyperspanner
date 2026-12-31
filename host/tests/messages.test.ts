// A `send` with an ID of the client's (protocol.md "Repeated messages"): Pi gets the message once, however often it comes.

import assert from "node:assert/strict";
import { appendFileSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { type Host, idle, startHost } from "./harness.ts";

const prompts = (h: Host) =>
  h
    .piCommands()
    .filter((x) => x.type === "prompt")
    .map((x) => x.message);
const sendAgain = (h: Host, message: string) => h.client.req("send", { text: "hello", message });

test("a repeat gets the first answer, on another connection and from the chat's next host too", async () => {
  const h = await startHost({ name: "repeat" });
  let next: Host | undefined;
  try {
    await h.client.waitFor(idle, 10_000);
    const first = await sendAgain(h, "m1");
    assert.equal(first.disposition, "started");
    await h.client.waitFor((c) => idle(c) && c.items.length === 2, 10_000);
    assert.equal(h.client.items[0].message, "m1");
    const other = await h.connect();
    assert.deepEqual(await other.req("send", { text: "hello", message: "m1" }), first);
    await assert.rejects(h.client.req("send", { text: " ", message: "empty" }), /Nothing to send/);
    await h.stop();

    // As after a power cut: the last line is only half there.
    const file = join(h.stateDir, "messages", "c-test.jsonl");
    appendFileSync(file, '\n{"id":"m2');
    next = await startHost({ name: "repeat", dir: h.dir });
    await next.client.waitFor((c) => idle(c) && c.items.length === 2, 10_000);
    assert.deepEqual(await sendAgain(next, "m1"), first);
    await assert.rejects(next.client.req("send", { text: " ", message: "empty" }), /Nothing to send/);
    assert.equal((await sendAgain(next, "m2")).disposition, "started", "its ID was never written down");
    await next.client.waitFor((c) => idle(c) && c.items.length === 4, 10_000);
    assert.deepEqual(prompts(next), ["hello", "hello"]);
    assert.equal(
      readFileSync(file, "utf8")
        .split("\n")
        .filter((l) => l.startsWith('{"id":"m2"')).length,
      2,
    );
  } finally {
    await h.stop();
    await next?.stop();
  }
});

test("a repeat that comes while Pi still starts waits for the first one's answer", async () => {
  const h = await startHost({
    name: "repeat-starting",
    scenario: { startup: [{ wait: 500 }], startupBlocksStdin: true },
  });
  try {
    const other = await h.connect();
    const answers = await Promise.all([sendAgain(h, "m1"), other.req("send", { text: "hello", message: "m1" })]);
    assert.deepEqual(answers[0], answers[1]);
    await h.client.waitFor((c) => idle(c) && c.items.length === 2, 10_000);
    assert.deepEqual(prompts(h), ["hello"]);
  } finally {
    await h.stop();
  }
});

test("a message that an earlier host never answered is not sent to Pi again", async () => {
  const h = await startHost({ name: "repeat-unknown", scenario: { startDelayMs: 3000 }, speed: 1 });
  let next: Host | undefined;
  try {
    await h.client.waitFor(idle, 10_000);
    void h.client.req("send", { text: "hello", message: "m1" }, 2000).catch(() => {}); // it gets no answer
    await h.waitPi("prompt", 1);
    h.proc.kill("SIGKILL");
    await h.exited;
    next = await startHost({ name: "repeat-unknown", dir: h.dir });
    await next.client.waitFor(idle, 10_000);
    assert.deepEqual(await sendAgain(next, "m1"), { disposition: "unknown" });
    assert.deepEqual(prompts(next), ["hello"], "only the first host's");
    assert.equal((await sendAgain(next, "m1-again")).disposition, "started");
  } finally {
    await h.stop();
    await next?.stop();
  }
});

test("the answer to a message with an ID waits for a slow Pi, and says so if Pi exits instead", async () => {
  const scenario = { startDelayMs: 2500 };
  const h = await startHost({ name: "repeat-slow", scenario, speed: 1 });
  try {
    await h.client.waitFor(idle, 10_000);
    assert.equal((await sendAgain(h, "m1")).disposition, "started");
    await h.client.waitFor((c) => idle(c) && c.items.length === 2, 10_000);
    const lost = sendAgain(h, "m2");
    await h.waitPi("prompt", 2);
    process.kill(h.piCommands().findLast((x) => x.type === "_start").pid, "SIGKILL");
    assert.deepEqual(await lost, { disposition: "unknown" });
    assert.equal(h.client.state.editorText, null, "the client still has it");
  } finally {
    await h.stop();
  }
});

test("a message that waited in the queue has its ID on the timeline too", async () => {
  const steps = [
    { assistant: { text: "one", tools: [{ name: "bash", args: { command: "x" } }] } },
    { tool: { name: "bash", duration: 600 } },
    { assistant: { text: "two" } },
  ];
  const h = await startHost({ name: "repeat-queued", scenario: { prompts: [{ match: "^go", steps }] }, speed: 1 });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "go", message: "m1" });
    await c.req("send", { text: "steer", message: "m2" });
    await c.req("send", { text: "after", message: "m3", mode: "followUp" });
    await c.waitFor((x) => idle(x) && x.items.filter((i) => i.kind === "user").length === 3, 10_000);
    const users = h.items("user").map((i) => [i.text, i.message]);
    assert.deepEqual(users, [
      ["go", "m1"],
      ["steer", "m2"],
      ["after", "m3"],
    ]);
  } finally {
    await h.stop();
  }
});
