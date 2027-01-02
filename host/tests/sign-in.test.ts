// A pi without a login, with one that has expired, and one that does not answer a stop.

import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { idle, sleep, startHost } from "./harness.ts";

const NO_LOGIN =
  "No API key found for the selected model.\n\nUse /login to log into a provider via OAuth or API key. See:\n  /x/providers.md";
const EXPIRED =
  "Authentication failed for \"anthropic\". Credentials may have expired or network is unavailable. Run '/login anthropic' to re-authenticate.";
const BAD_KEY = '401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}';
const LIMIT = '429 {"type":"error","error":{"type":"rate_limit_error","message":"Slow down"}}';

const errored = (errorMessage: string) => ({ assistant: { text: "", stopReason: "error", errorMessage } });
const notices = (c: any) => c.items.filter((i: any) => i.kind === "notice").map((i: any) => i.text);

test("without a login, the state says how to sign in, and the message can go again after /reload", async () => {
  const h = await startHost({ name: "no-login", scenario: { rejectPrompts: ".", rejectError: NO_LOGIN } });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    assert.equal(c.state.signIn, null);
    const no = /^Error: Pi has no login on this machine\.$/;
    await assert.rejects(c.req("send", { text: "hello", message: "m1" }), no);
    await assert.rejects(c.req("send", { text: "hello again" }), no);
    await c.waitFor((x) => x.state.signIn === "missing", 2000);
    assert.deepEqual([c.items, c.toasts], [[], []], "the chat shows it in one place only");

    writeFileSync(join(h.dir, "scenario.json"), "{}"); // the person signs in
    await c.req("send", { text: "/reload" });
    await c.waitFor((x) => idle(x) && x.state.signIn === null, 10_000);
    await c.req("send", { text: "hello", message: "m2" });
    await c.waitFor((x) => idle(x) && x.items.at(-1)?.text === "ok: hello", 5000);
  } finally {
    await h.stop();
  }
});

test("an expired login shows a sentence and how to sign in, until an answer comes", async () => {
  const h = await startHost({
    name: "expired",
    scenario: {
      rejectPrompts: "^refused",
      rejectError: EXPIRED,
      prompts: [
        { match: "key", steps: [errored(BAD_KEY)] },
        { match: "limit", steps: [errored(LIMIT)] },
      ],
    },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "key" });
    await c.waitFor((x) => idle(x) && x.state.signIn === "expired", 5000);
    const said = ({ error, errorRaw }: any) => ({ error, errorRaw });
    const bad = { error: "The provider did not accept pi's login, which may have expired.", errorRaw: BAD_KEY };
    assert.deepEqual(said(c.items.at(-1)), bad);

    await c.req("send", { text: "hello" });
    await c.waitFor((x) => idle(x) && x.state.signIn === null, 5000, "the answer shows that the login works");

    await c.req("send", { text: "limit" });
    await c.waitFor((x) => idle(x) && x.items.at(-1)?.errorRaw, 5000);
    assert.deepEqual(said(c.items.at(-1)), {
      error: "The limit of the provider is reached: Slow down.",
      errorRaw: LIMIT,
    });
    assert.equal(c.state.signIn, null);

    await assert.rejects(c.req("send", { text: "refused" }), /^Error: Pi could not use its login for anthropic\./);
    await c.waitFor((x) => x.state.signIn === "expired", 2000);
    const text =
      "Pi rejected the message: Pi could not use its login for anthropic. It may have expired, or the machine has no network.";
    assert.partialDeepStrictEqual(c.items.at(-1), { kind: "notice", text, raw: EXPIRED });
    assert.deepEqual(c.toasts, []);

    // The history has the same words, and the new pi may have a new login.
    await c.req("resume");
    await c.waitFor((x) => idle(x) && !x.state.historyPending, 10_000);
    assert.deepEqual(c.items.filter((i: any) => i.error).map(said)[0], bad);
    assert.equal(c.state.signIn, null);
  } finally {
    await h.stop();
  }
});

test("/login shows how to sign in, and pi does not get it", async () => {
  const h = await startHost({ name: "login" });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    assert.deepEqual(await c.req("send", { text: "/login", message: "m1" }), { disposition: "handled" });
    await c.waitFor((x) => x.state.signIn === "asked", 2000);
    assert.deepEqual(c.items, []);
    assert.ok(!h.piCommands().some((x) => x.type === "prompt"));
  } finally {
    await h.stop();
  }
});

test("retries and compactions that fail show sentences, and name a login that is missing", async () => {
  const retry = { errorMessage: LIMIT, attempt: 1, maxAttempts: 3, delayMs: 2000, success: false, wait: 10 };
  const h = await startHost({
    name: "retry",
    scenario: { compactError: NO_LOGIN, prompts: [{ match: "go", steps: [{ retry }, errored(LIMIT)] }] },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "go" });
    await c.waitFor((x) => idle(x) && x.items.some((i: any) => i.source === "retry"), 5000);
    const notice = c.items.find((i: any) => i.source === "retry");
    assert.match(notice.text, /^Retry failed: /);
    assert.doesNotMatch(notice.text, /[{}]/);
    await c.req("send", { text: "/compact" });
    await c.waitFor((x) => x.state.signIn === "missing", 5000);
    assert.equal(notices(c).at(-1), "Compaction failed: Pi has no login on this machine.");
  } finally {
    await h.stop();
  }
});

const working = { default: [{ assistant: { text: "Working.", tools: [{ name: "bash", args: {} }] } }, { hang: true }] };

/** A chat whose pi has stopped in the middle of a run, with a message in its queue and one that the host holds. */
async function hung(name: string) {
  const h = await startHost({ name, scenario: working });
  const c = h.client;
  await c.waitFor(idle, 10_000);
  await c.req("send", { text: "work" });
  await c.waitFor((x) => x.state.phase === "working" && x.items.some((i: any) => i.kind === "tool"), 5000);
  await c.req("send", { text: "steer" });
  await c.req("send", { text: "later", mode: "followUp" });
  await c.waitFor((x) => x.state.queue.steering.length === 1 && x.state.queue.followUp.length === 1, 2000);
  const { pid } = h.piCommands().find((x) => x.type === "_start")!;
  process.kill(pid, "SIGSTOP");
  return { h, c, pid: pid as number };
}

test("if pi does not answer a stop, the state says so, and a restart gives the queued messages back", async () => {
  const { h, c } = await hung("hung");
  try {
    const start = Date.now();
    await c.req("abort");
    assert.equal(c.state.stopUnanswered, false);
    await c.waitFor((x) => x.state.stopUnanswered, 12_000);
    assert.ok(Date.now() - start >= 9500, "not before ten seconds");
    await c.req("resume");
    await c.waitFor((x) => idle(x) && !x.state.stopUnanswered, 10_000);
    for (const text of ["steer", "later"]) assert.ok(c.state.editorText?.includes(text), `${text} is back`);
  } finally {
    await h.stop();
  }
});

test("if pi answers a stop late, the run ends and the queued messages come back once", async () => {
  const { h, c, pid } = await hung("late");
  try {
    await c.req("abort");
    process.kill(pid, "SIGCONT");
    await c.waitFor(idle, 5000);
    await sleep(6000); // past the ten seconds
    assert.equal(c.state.stopUnanswered, false);
    assert.deepEqual(c.state.editorText?.split("\n\n").sort(), ["later", "steer"]);
    assert.deepEqual(c.state.queue, { steering: [], followUp: [] });
  } finally {
    await h.stop();
  }
});
