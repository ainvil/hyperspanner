// A question that is open when the host or Pi ends (protocol.md "Questions after a restart").

import assert from "node:assert/strict";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { readRegistry, writeRegistry } from "../src/registry.ts";
import { became, ended, type Host, idle, prompts, sleep, startHost } from "./harness.ts";

const SELECT = {
  method: "select",
  title: "Choose an option\nWhich branch?",
  options: ["main", "\u001b[1mnext\u001b[22m"],
};
const SCENARIO = {
  prompts: [
    {
      match: "^(<hc.*\\n)?pick",
      steps: [{ dialog: { ...SELECT, timeout: 60_000 } }, { assistant: { text: "Picked." } }],
    },
    { match: "^(<hc.*\\n)?other", steps: [{ dialog: { ...SELECT, options: ["main", "Other…"] } }] },
  ].map((p) => ({ ...p, once: false })),
};
const OTHER = { from: "Fix the parser", fromSession: { machine: "", session: "s-1" } };

const ASKED = `? ${SELECT.title}`;
const open = (x: ChatClient) => idle(x) && x.state.dialog !== null;
const choices = (c: ChatClient) => c.state.dialog!.options.map((o: any) => o.text);

/** Another session's message has Pi ask a question, and the host then ends. Gives the chat's next host. */
async function askAndEnd(name: string, text: string, end: "SIGKILL" | "SIGTERM" | "shutdown") {
  const h = await startHost({ name: `question-${name}`, scenario: SCENARIO });
  await h.client.waitFor(idle, 10_000);
  await h.client.req("send", { text, message: "theirs", ...OTHER });
  await h.client.waitFor((x) => x.state.dialog !== null, 10_000);
  const { dialog } = h.client.state;
  assert.ok(h.registry!.questions!.length, "the question is in the registry as soon as a client has it");
  await endHost(h, end);
  return { dialog, next: await nextHost(h) };
}
async function endHost(h: Host, end: "SIGKILL" | "SIGTERM" | "shutdown") {
  if (end === "shutdown") await h.client.req("shutdown");
  else h.proc.kill(end);
  await h.exited;
}
async function nextHost(h: Host): Promise<Host> {
  const next = await startHost({ ...h.opts, dir: h.dir });
  await next.client.waitFor(open, 10_000);
  return next;
}

for (const end of ["SIGKILL", "SIGTERM", "shutdown"] as const)
  test(`the host ends by ${end}: the next one asks again, and the answer starts a run that ends the message`, async () => {
    const { dialog, next: h } = await askAndEnd(end, "pick", end);
    try {
      const c = h.client;
      const { timeoutAt, ...asked } = dialog;
      assert.ok(timeoutAt);
      assert.deepEqual(c.state.dialog, asked, "the same question, which doesn't time out any more");
      assert.deepEqual(choices(c), ["main", "next"]);
      assert.equal(h.registry!.asks, true);
      assert.deepEqual(h.items("notice"), [], "no notice asks for a message");
      assert.deepEqual(became(h, "theirs"), ["taken", ASKED]);
      const before = prompts(h).length;
      await c.req("dialog_answer", { dialog: dialog.id, option: "1" });
      await c.waitFor(ended(h, "theirs"), 10_000);
      assert.equal(prompts(h).length, before + 1, "one message");
      assert.match(prompts(h).at(-1), /Which branch\?\nAnswer: next\n/);
      assert.deepEqual(became(h, "theirs"), ["taken", ASKED, "done"]);
      assert.equal(c.state.dialog, null);
      assert.deepEqual(h.registry!.questions, []);
      await assert.rejects(c.req("dialog_answer", { dialog: dialog.id, option: "1" }), /no longer open/);
    } finally {
      await h.stop();
    }
  });

test("a question stays over several restarts, and while only Pi has ended", async () => {
  const { dialog, next } = await askAndEnd("again", "pick", "SIGKILL");
  await endHost(next, "SIGTERM");
  const h = await nextHost(next);
  assert.equal(h.client.state.dialog.id, dialog.id);
  // Pi asks again in a run of the person, and ends.
  await h.client.req("dialog_answer", { dialog: dialog.id, cancelled: true });
  await h.client.waitFor(ended(h, "theirs"), 10_000);
  assert.match(prompts(h).at(-1), /I skipped this question/);
  await h.client.req("send", { text: "pick", message: "mine" });
  await h.client.waitFor((x) => x.state.dialog !== null, 10_000);
  process.kill(h.piCommands().findLast((x) => x.type === "_start")!.pid, "SIGKILL");
  await h.client.waitFor((x) => x.state.phase === "exited", 10_000);
  assert.deepEqual(became(h, "mine"), ["taken", ASKED]);
  // Another session's message waits also now, and the answer starts Pi.
  await h.client.req("send", { text: "hello", message: "second", ...OTHER });
  const { records } = h.client;
  const from = records.length;
  await h.client.req("dialog_answer", { dialog: h.client.state.dialog.id, option: "0" });
  await h.client.waitFor(ended(h, "second"), 10_000);
  assert.ok(!records.slice(from).some((r) => r.state?.dialog), "the question doesn't come back while Pi starts");
  assert.deepEqual(became(h, "mine"), ["taken", ASKED, "done"]);
  assert.match(prompts(h).at(-2), /Answer: main/);
  await h.stop();
});

test("the person writes something else: the question is gone, and the messages end with that run", async () => {
  const { next: h } = await askAndEnd("else", "pick", "SIGKILL");
  try {
    const c = h.client;
    await c.req("send", { text: "/name a command is not an answer" });
    assert.ok(open(c));
    await c.req("send", { text: "never mind", message: "mine" });
    await c.waitFor(ended(h, "mine"), 10_000);
    assert.equal(c.state.dialog, null);
    assert.deepEqual(became(h, "theirs"), ["taken", ASKED, "done"]);
    await h.stop();
    assert.deepEqual(h.registry!.questions, []);
  } finally {
    await h.stop();
  }
});

test("a stop removes the question, before and after a restart", async () => {
  const { next: h } = await askAndEnd("stop", "pick", "SIGTERM");
  try {
    const c = h.client;
    await c.req("abort");
    await c.waitFor((x) => x.state.dialog === null, 5000);
    assert.deepEqual(became(h, "theirs"), ["taken", ASKED, "stopped"]);
    await c.req("send", { text: "pick", message: "live" });
    await c.waitFor((x) => x.state.dialog !== null, 5000);
    await c.req("abort");
    await c.waitFor(idle, 5000);
    assert.deepEqual(became(h, "live"), ["taken", ASKED, "stopped"]);
    assert.deepEqual(h.registry!.questions, []);
  } finally {
    await h.stop();
  }
});

test("a message of another session waits for the answer", async () => {
  const { dialog, next } = await askAndEnd("waits", "pick", "SIGKILL");
  await next.stop();
  const failed = { assistant: { text: "", stopReason: "error", errorMessage: "overloaded" } };
  const timers = [{ after: 1000, steps: [{ run: [failed] }] }];
  const h = await startHost({ ...next.opts, dir: next.dir, scenario: { ...SCENARIO, timers } });
  await h.client.waitFor(open, 10_000);
  try {
    const c = h.client;
    const before = prompts(h).length;
    const answer = await c.req("send", { text: "hello", message: "second", ...OTHER });
    assert.equal(answer.disposition, "queued");
    assert.deepEqual(c.state.queue.followUp, ["hello"]);
    await c.req("resume");
    await c.waitFor((x) => open(x) && x.items.some((i) => i.text === "overloaded" || i.error === "overloaded"), 10_000);
    await sleep(100);
    assert.equal(prompts(h).length, before);
    assert.deepEqual(c.state.queue.followUp, ["hello"], "neither a restart of Pi nor a failed run drops it");
    await c.req("dialog_answer", { dialog: dialog.id, option: "0" });
    await c.waitFor(ended(h, "second"), 10_000);
    assert.match(prompts(h).at(-2), /Answer: main/);
    assert.match(prompts(h).at(-1), /hello/);
  } finally {
    await h.stop();
  }
});

test("Other… lets the person type the answer, also after one more restart", async () => {
  const { dialog, next } = await askAndEnd("typed", "other", "SIGKILL");
  await next.client.req("dialog_answer", { dialog: dialog.id, option: "1" });
  await next.client.waitFor((x) => x.state.dialog?.method === "input", 5000);
  await endHost(next, "SIGKILL");
  const h = await nextHost(next);
  try {
    const c = h.client;
    assert.equal(c.state.dialog.title, dialog.title);
    await c.req("dialog_answer", { dialog: c.state.dialog.id, value: "release" });
    await c.waitFor(ended(h, "theirs"), 10_000);
    assert.match(prompts(h).at(-1), /Which branch\?\nAnswer: release\n/);
  } finally {
    await h.stop();
  }
});

test("Pi refuses the answer: the person gets the question again", async () => {
  const scenario = {
    ...SCENARIO,
    timers: [{ after: 0, steps: [{ failNext: "prompt" }, { ui: { method: "notify", message: "ready" } }] }],
  };
  const { dialog, next: h } = await askAndEnd("refused", "pick", "SIGKILL");
  await h.stop();
  const refusing = await startHost({ ...h.opts, dir: h.dir, scenario });
  try {
    const c = refusing.client;
    await c.waitFor((x) => open(x) && x.items.some((i) => i.text === "ready"), 10_000);
    await assert.rejects(c.req("dialog_answer", { dialog: dialog.id, option: "0" }), /Failed: prompt/);
    await c.waitFor(open, 5000);
    assert.equal(c.state.dialog.id, dialog.id);
    assert.equal(c.state.editorText, null, "the answer isn't the person's draft");
    await c.req("dialog_answer", { dialog: dialog.id, option: "0" });
    await c.waitFor(ended(refusing, "theirs"), 10_000);
    assert.deepEqual(became(refusing, "theirs"), ["taken", ASKED, "done"]);
  } finally {
    await refusing.stop();
  }
});

test("a command's question outside a run isn't kept", async () => {
  const h = await startHost({ name: "question-command", scenario: "dialogs.json" });
  await h.client.waitFor(idle, 10_000);
  await h.client.req("send", { text: "/rpc-input" });
  await h.client.waitFor((x) => x.state.dialog !== null, 5000);
  await endHost(h, "SIGKILL");
  const next = await startHost({ ...h.opts, dir: h.dir });
  await next.client.waitFor(idle, 10_000);
  assert.equal(next.client.state.dialog, null);
  await next.stop();
});

test("a run that an extension starts ends neither the question nor the message that waits for it", async () => {
  const { dialog, next } = await askAndEnd("autonomous", "pick", "SIGTERM");
  await next.stop();
  const timers = [{ after: 200, steps: [{ run: [{ assistant: { text: "On my own." } }] }] }];
  const h = await startHost({ ...next.opts, dir: next.dir, scenario: { ...SCENARIO, timers } });
  try {
    const c = h.client;
    await c.waitFor((x) => open(x) && x.items.some((i) => i.text === "On my own."), 10_000);
    assert.deepEqual(became(h, "theirs"), ["taken", ASKED]);
    const runs = () => readRegistry(h.stateDir, h.chat)!.runs;
    assert.deepEqual(runs(), { finished: 1, failed: 0, questions: 1, active: true });
    await c.req("dialog_answer", { dialog: dialog.id, option: "0" });
    await c.waitFor(ended(h, "theirs"), 10_000);
    assert.deepEqual(became(h, "theirs"), ["taken", ASKED, "done"]);
    assert.equal(runs()!.finished, 2);
  } finally {
    await h.stop();
  }
});

test("several questions: Pi gets all answers in one message, once the last one is answered", async () => {
  const { dialog, next } = await askAndEnd("several", "pick", "SIGKILL");
  await next.stop();
  const second = { id: "dlg-b", method: "confirm" as const, title: "Delete it?", message: "All of it." };
  writeRegistry(next.stateDir, { ...next.registry!, questions: [...next.registry!.questions!, second] });
  let h = await nextHost(next);
  assert.equal(h.client.state.dialogsPending, 2);
  const before = prompts(h).length;
  await h.client.req("dialog_answer", { dialog: dialog.id, option: "0" });
  await h.client.waitFor((x) => x.state.dialog?.id === "dlg-b", 5000);
  await endHost(h, "SIGKILL");
  h = await nextHost(h);
  try {
    assert.deepEqual([h.client.state.dialog.id, h.client.state.dialogsPending], ["dlg-b", 1], "the first answer stays");
    assert.equal(prompts(h).length, before);
    await h.client.req("dialog_answer", { dialog: "dlg-b", confirmed: false });
    await h.client.waitFor(ended(h, "theirs"), 10_000);
    assert.equal(prompts(h).length, before + 1);
    assert.match(prompts(h).at(-1), /Which branch\?\nAnswer: main\n[\s\S]*Delete it\?\nAll of it\.\nAnswer: No\n/);
  } finally {
    await h.stop();
  }
});
