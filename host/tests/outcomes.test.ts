// Messages of other sessions, and what became of each message (protocol.md "Messages of other sessions and plugins" and
// "What became of a message").

import assert from "node:assert/strict";
import { mkdirSync, readFileSync, renameSync, rmdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { Messages } from "../src/messages.ts";
import { describeSession } from "../src/providers/pi/sessions.ts";
import { readRegistry, writeRegistry } from "../src/registry.ts";
import { hcEnvelope, parseHcEnvelope } from "../src/sender.ts";
import {
  became,
  dice,
  ended,
  type Host,
  idle,
  jsonLines,
  messageLines,
  prompts,
  running,
  sleep,
  startHost,
  tempDir,
} from "./harness.ts";

const tool = (name: string, more: object) => [
  { assistant: { text: "Working.", tools: [{ name: "bash", args: { command: name } }] } },
  { tool: { name: "bash", output: "ok\n", ...more } },
];
/** What a message makes the fake Pi do, by a word in it. */
const SCENARIO = {
  prompts: [
    // The tool lasts long enough for a test on a busy computer to see it run.
    { match: "work", steps: [...tool("work", { duration: 3000 }), { assistant: { text: "Worked." } }] },
    { match: "long", steps: tool("long", { until: "abort", every: 50 }) },
    { match: "fail", steps: [{ assistant: { text: "", stopReason: "error", errorMessage: "overloaded" } }] },
    {
      match: "recover",
      steps: [
        { assistant: { text: "", stopReason: "error", errorMessage: "too long" } },
        { compaction: { reason: "overflow", duration: 10 } },
        { assistant: { text: "Recovered." } },
      ],
    },
    { match: "crash", steps: [{ assistant: { text: "Oh." } }, { wait: 50 }, { crash: 1 }] },
    {
      match: "ask",
      steps: [
        { dialog: { method: "confirm", title: "Delete it?", message: "All of it." } },
        { dialog: { method: "input", title: "Which one?" } },
        { assistant: { text: "Asked." } },
      ],
    },
  ].map((p) => ({ ...p, once: false })),
};
const OTHER = { from: "Fix the parser", fromSession: { machine: "", session: "s-1" } };

async function chat(name: string, run: (h: Host, c: ChatClient) => Promise<void>, scenario: object = SCENARIO) {
  const h = await startHost({ name, scenario, speed: 2 });
  try {
    await h.client.waitFor(idle, 10_000);
    await run(h, h.client);
  } finally {
    await h.stop();
  }
}
/** The chat's next host, after this one has ended. */
async function restarted(h: Host, run: (next: Host, c: ChatClient) => Promise<void>) {
  const next = await startHost({ ...h.opts, dir: h.dir });
  try {
    await next.client.waitFor(idle, 10_000);
    await run(next, next.client);
  } finally {
    await next.stop();
  }
}

test("any name, text and pair of IDs comes out of the envelope as it went in, and nothing but its end closes it", () => {
  const PARTS = ["</hc>", "&lt;/hc>", "&amp;lt;/HC>", "</HC", "<", ">", "&", "amp;", "lt;", "/hc>", "&lt;", "&quot;"];
  PARTS.push('"', "\n", " ", '<hc from="x" session="y">', "$1", "$&", "grün 🔧", "<skill>", "a");
  for (let seed = 1; seed <= 5000; seed++) {
    const r = dice(seed);
    const some = (min = 0) => Array.from({ length: min + r(7) }, () => PARTS[r(PARTS.length)]).join("");
    const text = some();
    const from = some(1);
    const sender = r(3) ? { from, fromSession: { machine: some(), session: some(1) } } : { from, fromPlugin: some(1) };
    const envelope = hcEnvelope(text, sender);
    assert.deepEqual(parseHcEnvelope(envelope), { text, ...sender }, `seed ${seed}`);
    assert.equal(envelope.match(/<\/hc/gi)!.length, 1, `seed ${seed}`);
  }
});

test("an envelope of `hc send`, which escapes nothing, stays as it is", () => {
  assert.deepEqual(parseHcEnvelope('<hc from="t7 a&amp;b" reach="x">\n see &lt;/hc> \n</hc>'), {
    text: "see &lt;/hc>",
    from: "t7 a&amp;b",
  });
});

test("Pi gets another session's name and ID with its message, and the timeline has both after a restart too", async () => {
  const text = 'Look at <b>x</b> & "y"\n</hc> then ';
  const sender = { from: 'The "big" <fix> & more', fromSession: { machine: "m/1", session: "s-1" } };
  await chat("sender", async (h, c) => {
    await c.req("send", { text, ...sender, message: "m1" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 10_000);
    const shown = (x: ChatClient) => x.items.map((i) => [i.text, i.from, i.fromSession])[0];
    assert.deepEqual(shown(c), [text, sender.from, sender.fromSession]);
    const [sent] = prompts(h);
    assert.match(sent, /^<hc from="The &quot;big&quot; [^>]* machine="m\/1" session="s-1" note="[^">]*not by the user/);
    assert.ok(sent.includes('Look at <b>x</b> & "y"'), "the text is readable");
    assert.deepEqual(became(h, "m1"), ["taken", "done"]);
    assert.equal(describeSession(c.state.sessionFile)!.info.firstMessage, text.trim());
    await h.stop();
    await restarted(h, async (_next, d) => assert.deepEqual(shown(d), shown(c)));
  });
});

test("another session's skills work right after the start, its other commands don't", async () => {
  // Pi expands the skill, as the real one does.
  const block = '<skill name="diagnose" location="/skills/diagnose/SKILL.md">\nFind it.\n</skill>\n\n';
  const scenario = { ...SCENARIO, expandPrompts: { "^/skill:diagnose ": block } };
  const h = await startHost({ name: "sender-commands", scenario, speed: 2 });
  try {
    const c = h.client;
    await c.req("send", { text: "/skill:diagnose work on it", ...OTHER });
    await c.waitFor(running, 10_000);
    const item = h.items("user")[0];
    assert.deepEqual([item.text, item.from, item.skills[0].name], ["work on it", OTHER.from, "diagnose"]);
    await c.req("send", { text: "/skill:diagnose again", ...OTHER });
    await c.waitFor((x) => x.state.queue.steering.length === 1, 5000);
    assert.deepEqual(c.state.queue.steering, ["/skill:diagnose again"], "the lane shows it as it was sent");
    assert.deepEqual(c.state.queue.steeringFrom, [OTHER.from]);
    await c.waitFor((x) => idle(x) && h.items("user").length === 2, 10_000);
    assert.equal(h.items("user")[1].text, "again");
    assert.equal(describeSession(c.state.sessionFile)!.info.firstMessage, "/skill:diagnose work on it");

    const before = prompts(h).length;
    for (const mode of ["auto", "followUp"])
      for (const text of ["/compact", " /name x", "/model a/b"])
        await assert.rejects(c.req("send", { text, mode, ...OTHER, message: text + mode }), /Only the person can run/);
    assert.deepEqual(became(h, "/compactauto"), ["lost"]);
    assert.equal(prompts(h).length, before);
    await c.req("send", { text: "/rpc-input now", ...OTHER });
    assert.match(prompts(h).at(-1), /^<hc /, "Pi sees no command of an extension");
  } finally {
    await h.stop();
  }
});

test("a message with an unusable sender is refused, and never passes for the person's", async () => {
  await chat("sender-bad", async (h, c) => {
    for (const bad of [
      { fromSession: { machine: "", session: "s" } },
      { from: "", fromSession: { machine: "", session: "s" } },
      { from: "x", fromSession: { machine: "", session: "" } },
      { from: "x", fromSession: { session: "s" } },
      { from: "x", fromSession: "s" },
    ])
      await assert.rejects(c.req("send", { text: "hello", ...bad }), /fromSession/);
    assert.deepEqual(prompts(h), []);
  });
});

test("the file says how each run ended, and what it asked", async () => {
  await chat("ends", async (h, c) => {
    const send = (text: string, more = {}) => c.req("send", { text, message: text, ...OTHER, ...more });
    await send("fail");
    await c.waitFor(ended(h, "fail"), 5000);
    await send("recover");
    await c.waitFor(ended(h, "recover"), 5000);
    await send("ask");
    await c.waitFor((x) => x.state.dialog?.method === "confirm", 5000);
    await send("steered", { mode: "steer" });
    await c.req("dialog_answer", { dialog: c.state.dialog.id, confirmed: true });
    await c.waitFor((x) => x.state.dialog?.method === "input", 5000);
    await c.req("dialog_answer", { dialog: c.state.dialog.id, value: "x" });
    await c.waitFor(ended(h, "steered"), 5000);
    await send("long");
    await c.waitFor(running, 5000);
    await send("steer", { mode: "steer" });
    await send("held", { mode: "followUp" });
    await c.req("send", { text: "mine", message: "mine" });
    await c.waitFor((x) => x.state.queue.steering.length === 2, 5000);
    await c.req("abort");
    await c.waitFor(idle, 5000);
    assert.equal(c.state.editorText, "mine", "only the person's text goes to the text box");
    assert.deepEqual(
      Object.fromEntries(
        ["fail", "recover", "ask", "steered", "long", "steer", "held", "mine"].map((id) => [id, became(h, id)]),
      ),
      {
        fail: ["taken", "failed"],
        recover: ["taken", "done"],
        ask: ["taken", "? Delete it?", "? Which one?", "done"],
        steered: ["taken", "done"],
        long: ["taken", "stopped"],
        steer: ["lost"],
        held: ["lost"],
        mine: ["lost"],
      },
    );
    await c.req("send", { text: "/name mine", message: "name" });
    assert.deepEqual(became(h, "name"), ["done"], "a command has no run");
    await send("crash");
    await c.waitFor((x) => x.state.phase === "exited", 5000);
    assert.deepEqual(became(h, "crash"), ["taken", "failed"]);
  });
});

test("a stop keeps another session's text out of the text box if an extension's message is in Pi's queue too", async () => {
  const long = SCENARIO.prompts.find((p) => p.match === "long")!;
  await chat(
    "stop-mixed",
    async (h, c) => {
      await c.req("send", { text: "long" });
      await c.waitFor(running, 5000);
      await c.req("send", { text: "theirs", message: "theirs", ...OTHER });
      await c.waitFor((x) => x.state.queue.steering.length === 2, 5000);
      assert.deepEqual([...c.state.queue.steering].sort(), ["an extension's", "theirs"]);
      await c.req("abort");
      await c.waitFor(idle, 5000);
      assert.equal(c.state.editorText, "an extension's");
      assert.deepEqual(became(h, "theirs"), ["lost"]);
    },
    { prompts: [{ ...long, steps: [{ queue: "an extension's" }, ...long.steps] }] },
  );
});

test("an extension's message in Pi's queue isn't taken for the one of another session behind it", async () => {
  const scenario = {
    prompts: [{ match: "start", steps: [{ queue: "an extension's" }, ...tool("work", { duration: 400 })] }],
  };
  await chat(
    "extension-first",
    async (h, c) => {
      await c.req("send", { text: "start" });
      await c.waitFor(running, 5000);
      await c.req("send", { text: "theirs", message: "theirs", ...OTHER });
      const user = (x: ChatClient, text: string) => x.items.find((i) => i.kind === "user" && i.text === text);
      await c.waitFor((x) => !!user(x, "an extension's"), 5000);
      assert.equal(user(c, "an extension's")!.from, "an extension");
      await c.waitFor(ended(h, "theirs"), 5000);
      assert.deepEqual(became(h, "theirs"), ["taken", "done"]);
      assert.equal(user(c, "theirs")!.from, OTHER.from);
    },
    scenario,
  );
});

test("a message that Pi queues right behind a stop stays in the lane, and the next run takes it", async () => {
  const stopThenSend = async (h: Host, c: ChatClient) => {
    await c.req("send", { text: "long" });
    await c.waitFor(running, 5000);
    await h.atOnce(() =>
      Promise.all([c.req("abort"), c.req("send", { text: "quick one", mode: "steer", message: "late", ...OTHER })]),
    );
    await c.waitFor(idle, 5000);
    assert.deepEqual(c.state.queue.steering, ["quick one"]);
    assert.deepEqual(became(h, "late"), []);
    await c.req("send", { text: "quick two" });
    await c.waitFor(ended(h, "late"), 5000);
    assert.deepEqual(became(h, "late"), ["taken", "done"]);
    assert.deepEqual(c.state.queue.steering, []);
  };
  await chat("stop-then-send", stopThenSend, { ...SCENARIO, clearWithPrompt: true });
});

/** Answers both dialogs of an "ask" run, which waits for that: the messages sent before stay in Pi's queue until then. */
async function answerAsk(c: ChatClient) {
  await c.waitFor((x) => x.state.dialog?.method === "confirm", 5000);
  await c.req("dialog_answer", { dialog: c.state.dialog!.id, confirmed: true });
  await c.waitFor((x) => x.state.dialog?.method === "input", 5000);
  await c.req("dialog_answer", { dialog: c.state.dialog!.id, value: "x" });
}

test("a message that comes while another one is removed from Pi's queue reaches Pi once, and the removed one is lost", async () => {
  const removeAndSend = (first: string, second: string) => async (h: Host, c: ChatClient) => {
    await c.req("send", { text: "ask" });
    await c.waitFor((x) => !!x.state.dialog, 5000);
    await c.req("send", { text: first, mode: "steer", message: "m1", ...OTHER });
    await c.waitFor((x) => x.state.queue.steering.length === 1, 5000);
    const [removed] = await h.atOnce(() =>
      Promise.allSettled([
        c.req("queue_remove", { message: c.state.queue.steeringIds[0] }),
        c.req("send", { text: second, mode: "steer", message: "m2", ...OTHER }),
      ]),
    );
    await answerAsk(c);
    await c.waitFor((x) => idle(x) && ended(h, "m2")(), 5000);
    assert.deepEqual([became(h, "m1"), became(h, "m2")], [["lost"], ["taken", "done"]]);
    assert.equal(removed.status, "fulfilled");
    assert.deepEqual(
      h.items("user").map((i) => i.text),
      ["ask", second],
    );
  };
  // Pi's answers to the two requests come one by one, or in one packet.
  const packet = { ...SCENARIO, clearWithPrompt: true };
  await Promise.all([
    chat("remove-and-send", removeAndSend("quick one", "quick two")),
    chat("remove-and-send-packet", removeAndSend("quick one", "quick two"), packet),
    chat("remove-and-send-same", removeAndSend("quick", "quick")),
    chat("remove-and-send-same-packet", removeAndSend("quick", "quick"), packet),
    chat("remove-and-send-changed", removeAndSend("quick one", "quick two"), {
      ...packet,
      expandPrompts: { one: "1" },
    }),
  ]);
});

test("a stop gives back a message whose text Pi changed, and not the one that Pi queued right behind the stop", async () => {
  const run = async (h: Host, c: ChatClient) => {
    await c.req("send", { text: "long" });
    await c.waitFor(running, 5000);
    await c.req("send", { text: "quick one", mode: "steer", message: "m1", ...OTHER });
    await c.waitFor((x) => x.state.queue.steering.length === 1, 5000);
    await h.atOnce(() =>
      Promise.all([c.req("abort"), c.req("send", { text: "quick two", mode: "steer", message: "m2", ...OTHER })]),
    );
    await c.waitFor(idle, 5000);
    assert.deepEqual([became(h, "m1"), became(h, "m2")], [["lost"], []]);
    assert.deepEqual(c.state.queue.steering, ["quick two"]);
  };
  await chat("stop-changed", run, { ...SCENARIO, clearWithPrompt: true, expandPrompts: { one: "1" } });
});

test("a follow-up in Pi's queue keeps its ID if a message before it is removed", async () => {
  await chat("remove-before-follow-up", async (h, c) => {
    await c.req("send", { text: "crash" });
    await c.waitFor((x) => x.state.phase === "exited", 5000);
    // Both wait for Pi to start, so the host doesn't hold the second one: it goes into Pi's own queue.
    await h.atOnce(() =>
      Promise.all([
        c.req("send", { text: "long" }),
        c.req("send", { text: "theirs", mode: "followUp", message: "m1", ...OTHER }),
      ]),
    );
    await c.req("send", { text: "gone", mode: "steer", message: "m2", ...OTHER });
    await c.waitFor((x) => x.state.queue.steering.length === 1 && x.state.queue.followUp.length === 1, 5000);
    const { steeringIds, followUpIds } = c.state.queue;
    await c.req("queue_remove", { message: steeringIds[0] });
    await c.waitFor((x) => !x.state.queue.steering.length && x.state.queue.followUp.length === 1, 5000);
    const shown = c.state.queue.followUpIds;
    await c.req("abort");
    await c.waitFor(idle, 5000);
    assert.deepEqual([became(h, "m1"), became(h, "m2")], [["lost"], ["lost"]]);
    assert.deepEqual(shown, followUpIds);
  });
});

test("Pi takes a follow-up from its own queue after a message before it was removed: a stop doesn't end it as lost", async () => {
  await chat("remove-then-take", async (h, c) => {
    await c.req("send", { text: "crash" });
    await c.waitFor((x) => x.state.phase === "exited", 5000);
    await h.atOnce(() =>
      Promise.all([
        c.req("send", { text: "ask" }),
        c.req("send", { text: "long", mode: "followUp", message: "m1", ...OTHER }),
        c.req("send", { text: "gone", mode: "steer", message: "m2", ...OTHER }),
      ]),
    );
    await c.waitFor((x) => x.state.queue.steering.length === 1 && x.state.queue.followUp.length === 1, 5000);
    await c.req("queue_remove", { message: c.state.queue.steeringIds[0] });
    await answerAsk(c);
    await c.waitFor((x) => running(x) && x.items.some((i) => i.kind === "user" && i.text === "long"), 5000);
    await c.req("resume");
    assert.deepEqual([became(h, "m1"), became(h, "m2")], [["taken", "stopped"], ["lost"]]);
  });
});

test("a message is removed from Pi's queue also if Pi refuses to take back the one behind it", async () => {
  const [ask] = SCENARIO.prompts.filter((p) => p.match === "ask");
  const scenario = {
    prompts: [{ match: "start", steps: [ask!.steps[0], { failNext: "prompt" }, ...tool("long", { until: "abort" })] }],
  };
  const run = async (h: Host, c: ChatClient) => {
    await c.req("send", { text: "start" });
    await c.waitFor((x) => !!x.state.dialog, 5000);
    for (const text of ["m1", "m2", "m3"]) await c.req("send", { text, mode: "steer", message: text, ...OTHER });
    await c.waitFor((x) => x.state.queue.steering.length === 3, 5000);
    await c.req("dialog_answer", { dialog: c.state.dialog!.id, confirmed: true });
    await c.waitFor(running, 5000);
    await c.req("queue_remove", { message: c.state.queue.steeringIds[0] });
    await c.waitFor((x) => x.state.queue.steering.length === 1, 5000);
    assert.deepEqual(c.state.queue.steering, ["m3"]);
    assert.deepEqual(
      ["m1", "m2", "m3"].map((id) => became(h, id)),
      [["lost"], ["lost"], []],
    );
    const notices = h.items("notice").map((i) => i.text);
    assert.ok(notices.includes("Pi didn't take a queued message back: Failed: prompt\nm2"), notices.join("; "));
  };
  await chat("refused-behind", run, scenario);
});

test("a queued message of another session keeps its sender and its ID if it is moved, and can't be edited", async () => {
  // The run waits for the answer, so that it lasts until the message has moved.
  const question = { dialog: { method: "confirm", title: "Go on?" } };
  const scenario = { prompts: [{ match: "start", steps: [question, ...tool("work", { duration: 50 })] }] };
  const run = async (h: Host, c: ChatClient) => {
    await c.req("send", { text: "start" });
    await c.waitFor((x) => x.state.dialog !== null, 5000);
    await c.req("send", { text: "theirs", mode: "followUp", message: "m1", ...OTHER });
    await c.req("send", { text: "gone", mode: "followUp", message: "m2", ...OTHER });
    await c.waitFor((x) => x.state.queue.followUp.length === 2, 5000);
    const [id, gone] = c.state.queue.followUpIds;
    await assert.rejects(c.req("queue_edit", { message: id }), /Another session sent this message/);
    await c.req("queue_remove", { message: gone });
    await c.req("queue_move", { message: id, to: "steer" });
    await c.req("dialog_answer", { dialog: c.state.dialog!.id, confirmed: true });
    await c.waitFor((x) => idle(x) && h.items("user").length === 2, 10_000);
    const { text, from, fromSession, message } = h.items("user")[1];
    assert.deepEqual({ text, from, fromSession, message }, { text: "theirs", ...OTHER, message: "m1" });
    assert.deepEqual([became(h, "m1"), became(h, "m2")], [["taken", "done"], ["lost"]]);
    assert.equal(c.state.editorText, null);
  };
  await chat("move-sender", run, scenario);
});

test("a message that leaves Pi's queue while Pi restarts ends as lost, and the next Pi doesn't get it", async () => {
  // The lag makes Pi answer `clear_queue` only once the restart has begun.
  const scenario = { ...SCENARIO, lagMs: 200 };
  const run = async (h: Host, c: ChatClient) => {
    const queued = async (text: string, sender: object) => {
      await c.req("send", { text: "long" });
      await c.waitFor(running, 5000);
      await c.req("send", { text, mode: "steer", message: text, ...sender });
      await c.waitFor((x) => x.state.queue.steering.length === 1, 5000);
      return c.state.queue.steeringIds[0];
    };
    const leaves = async (op: string, args: object) => {
      const left = c.req(op, args).catch(() => {}); // refused, unless Pi was faster
      await sleep(10); // the host asks Pi before the restart
      await c.req("resume");
      await left;
    };
    await leaves("queue_move", { message: await queued("theirs", OTHER), to: "followUp" });
    await c.waitFor(idle, 5000);
    await leaves("queue_edit", { message: await queued("mine", {}) });
    await c.waitFor((x) => idle(x) && x.state.editorText !== null, 5000);
    const back = c.state.editorText;
    await c.req("send", { text: "quick" });
    await c.waitFor((x) => idle(x) && h.items("user").at(-1)?.text === "quick", 5000);
    assert.deepEqual(takenByPi(new Set([c.state.sessionFile!])), ["long", "long", "quick"]);
    assert.deepEqual([became(h, "theirs"), became(h, "mine")], [["lost"], ["lost"]]);
    assert.equal(back, "mine", "once, and not the other session's");
  };
  await chat("leave-restart", run, scenario);
});

test("the next host ends what a killed one left open, and leaves the messages of an older host alone", async () => {
  await chat("killed", async (h, c) => {
    await c.req("send", { text: "done", message: "done", ...OTHER });
    await c.waitFor(ended(h, "done"), 5000);
    await c.req("send", { text: "long", message: "long", ...OTHER });
    await c.waitFor(running, 5000);
    await c.req("send", { text: "steer", message: "steer", ...OTHER });
    await c.req("send", { text: "held", message: "held", mode: "followUp", ...OTHER });
    h.proc.kill("SIGKILL");
    await h.exited;
    // As a host from before this file had outcomes wrote it.
    const file = join(h.stateDir, "messages", `${h.chat}.jsonl`);
    writeFileSync(file, `\n{"id":"old"}\n{"id":"old","data":{"disposition":"started"}}${readFileSync(file, "utf8")}`);
    await restarted(h, async (next, d) => {
      assert.deepEqual(
        ["done", "long", "steer", "held", "old"].map((id) => became(next, id)),
        [["taken", "done"], ["taken", "failed"], ["lost"], ["lost"], []],
      );
      const again = (message: string) => d.req("send", { text: "again", message, ...OTHER });
      assert.deepEqual(await again("done"), { disposition: "started" }, "a repeat still gets the first answer");
      assert.deepEqual(await again("old"), { disposition: "started" });
    });
  });
});

test("a message has one end, however often and in whichever order its events come", () => {
  const dir = tempDir("pich-messages-");
  for (let seed = 1; seed <= 40; seed++) {
    const r = dice(seed);
    const path = join(dir, `${seed}.jsonl`);
    const ids = ["a", "b", "c"];
    let m = new Messages(path, () => {});
    const sent = new Set<string>();
    for (let i = 0; i < 30; i++) {
      const id = ids[r(3)]!;
      const what = r(6);
      if (what === 0) void m.once(id, async () => void sent.add(id));
      else if (what === 1) m.take(id);
      else if (what === 2) m.ask(id, "q");
      else if (what === 3) m.end(id, "done");
      else if (what === 4) m = new Messages(path, () => {});
    }
    new Messages(path, () => {});
    const lines = jsonLines(path);
    for (const id of sent) {
      const kinds = lines.filter((l) => l.id === id && !("data" in l)).map((l) => Object.keys(l)[1]);
      const at = kinds.indexOf("end");
      assert.equal(kinds.filter((k) => k === "end").length, 1, `seed ${seed}`);
      assert.ok(kinds.filter((k) => k === "taken").length <= 1 && at === kinds.length - 1, `seed ${seed}: ${kinds}`);
    }
  }
});

test("a line that the disk didn't take is logged, and written before the next one", async () => {
  const dir = tempDir("pich-messages-");
  const path = join(dir, "m.jsonl");
  const log: string[] = [];
  const m = new Messages(path, (x) => log.push(x));
  await m.once("a", async () => ({}));
  // No file can be written where a folder is.
  renameSync(path, join(dir, "aside"));
  mkdirSync(path);
  m.take("a");
  m.endRun("done");
  assert.equal(log.length, 2);
  rmdirSync(path);
  renameSync(join(dir, "aside"), path);
  await m.once("b", async () => ({}));
  assert.deepEqual(
    jsonLines(path).map((l) => `${l.id} ${Object.keys(l)[1]}`),
    ["a open", "a data", "a taken", "a end", "b open", "b data"],
  );
});

test("a message of a plugin names it to Pi and on the timeline, and the person's commands are not for it", async () => {
  const sender = { from: "triage", fromPlugin: "triage" };
  await chat("plugin", async (h, c) => {
    await c.req("send", { text: "Look at this", ...sender, message: "p1" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 10_000);
    const [item] = c.items;
    assert.deepEqual(
      [item.text, item.from, item.fromPlugin, item.fromSession],
      ["Look at this", "triage", "triage", undefined],
    );
    assert.match(
      prompts(h)[0],
      /^<hc from="triage" plugin="triage" note="Sent by a plugin of the user, not by the user\.">/,
    );
    await assert.rejects(
      c.req("send", { text: "/compact", ...sender }),
      /Only the person can run \/compact, not a plugin/,
    );
    await assert.rejects(c.req("send", { text: "x", fromPlugin: "triage" }), /needs `from`/);
    assert.equal(readRegistry(h.stateDir, h.chat)!.runsWithoutPerson, 1);
    assert.equal(readRegistry(h.stateDir, h.chat)!.takesPlugins, true);
    await h.stop();
    writeRegistry(h.stateDir, { ...readRegistry(h.stateDir, h.chat)!, runsWithoutPerson: 100 });
    await restarted(h, async (_next, d) => {
      assert.equal(d.items[0].fromPlugin, "triage", "it is the plugin's after a restart too");
      await assert.rejects(d.req("send", { text: "more", ...sender }), /100 runs in a row/);
    });
  });
});

test("runs without the person count up across restarts and kills, and a message of the person starts again", async () => {
  await chat("count", async (first) => {
    let h = first;
    let count = 0;
    const r = dice(5);
    try {
      for (let i = 0; i < 25; i++) {
        const c = h.client;
        const items = c.items.length;
        const what = r(5);
        if (what < 3) {
          await c.req("send", { text: `other ${i}`, ...OTHER });
          count++;
        } else if (what === 3) {
          await c.req("send", { text: `mine ${i}` });
          count = 0;
        } else {
          if (r(2)) h.proc.kill("SIGKILL");
          else await h.stop();
          await h.exited;
          h = await startHost({ ...h.opts, dir: h.dir });
        }
        const more = what < 4 ? items + 2 : 0;
        await h.client.waitFor((x) => idle(x) && x.items.length >= more, 10_000);
        assert.equal(readRegistry(h.stateDir, h.chat)!.runsWithoutPerson, count, `step ${i}`);
      }
    } finally {
      await h.stop();
    }
  });
});

test("the registry counts each run and each question once, whatever ends the run, the host or Pi", async () => {
  for (const seed of [1, 2]) {
    await chat(`runs-${seed}`, async (first) => {
      let h = first;
      const want = { finished: 0, failed: 0, questions: 0 };
      const r = dice(seed);
      const counted = () => readRegistry(h.stateDir, h.chat)!.runs!;
      const next = async (kill: boolean) => {
        if (kill) h.proc.kill("SIGKILL");
        else await h.stop();
        await h.exited;
        h = await startHost({ ...h.opts, dir: h.dir });
        await h.client.waitFor((x) => idle(x) || !!x.state.dialog, 10_000);
      };
      /** Who sends a message does not matter, and neither does an ID. */
      const send = (text: string) => h.client.req("send", { text, ...(r(2) ? OTHER : {}) });
      const answer = async (title: string) => {
        await h.client.waitFor((x) => x.state.dialog?.title === title, 10_000);
        const { id, method } = h.client.state.dialog!;
        await h.client.req("dialog_answer", {
          dialog: id,
          ...(method === "confirm" ? { confirmed: true } : { value: "x" }),
        });
      };
      const acts: Record<string, () => Promise<unknown>> = {
        hello: async () => (await send("hello"), want.finished++),
        recover: async () => (await send("recover"), want.finished++),
        fail: async () => (await send("fail"), want.failed++),
        crash: async () => (await send("crash"), want.failed++),
        stop: async () => {
          await send("long");
          await h.client.waitFor(running, 10_000);
          await h.client.req("abort", {});
        },
        "end of the host": async () => {
          await send("long");
          await h.client.waitFor(running, 10_000);
          await next(false);
        },
        kill: async () => {
          await send("long");
          await h.client.waitFor(running, 10_000);
          assert.equal(counted().active, true);
          await next(true);
          want.failed++;
        },
        ask: async () => {
          await send("ask");
          await answer("Delete it?");
          await answer("Which one?");
          want.questions += 2;
          want.finished++;
        },
        "question after a kill": async () => {
          await send("ask");
          await h.client.waitFor((x) => !!x.state.dialog, 10_000);
          await next(r(2) === 0);
          assert.deepEqual(counted(), { ...want, questions: want.questions + 1, active: true });
          await answer("Delete it?");
          // The message with this answer has the word "ask" too, so the next run asks both questions.
          await answer("Delete it?");
          await answer("Which one?");
          want.questions += 3;
          want.finished++;
        },
        "quiet end": () => next(r(2) === 0),
      };
      const names = Object.keys(acts);
      try {
        // Each once, in an order of its own for each seed.
        while (names.length) {
          const [name] = names.splice(r(names.length), 1) as [string];
          await acts[name]!();
          const done = () => {
            const { active, ...rest } = counted();
            return !active && JSON.stringify(rest) === JSON.stringify(want);
          };
          for (let i = 0; i < 100 && !done(); i++) await sleep(50);
          assert.deepEqual(counted(), { ...want, active: false }, `seed ${seed}: ${name}`);
        }
      } finally {
        await h.stop();
      }
    });
  }
});

test("after 100 runs without the person, only the person's message goes through, until they have written", async () => {
  await chat("limit", async (h, c) => {
    await c.req("send", { text: "one", message: "one", ...OTHER });
    await c.waitFor(ended(h, "one"), 5000);
    await h.stop();
    writeRegistry(h.stateDir, { ...readRegistry(h.stateDir, h.chat)!, runsWithoutPerson: 99 });
    await restarted(h, async (next, d) => {
      assert.equal(d.state.refusesSessions, false);
      await d.req("send", { text: "last", message: "last", ...OTHER });
      await d.waitFor(ended(next, "last"), 5000);
      await d.waitFor((x) => x.state.refusesSessions, 5000);
      const over = () => d.req("send", { text: "over", message: "over", ...OTHER });
      await assert.rejects(over(), /100 runs in a row/);
      await assert.rejects(d.req("send", { text: "x", mode: "followUp", ...OTHER }), /100 runs in a row/);
      const again = await d.req("send", { text: "last", message: "last", ...OTHER });
      assert.equal(again.disposition, "started", "a repeat gets its answer");
      await next.stop();
      await restarted(next, async (third, e) => {
        const again = () => e.req("send", { text: "over", message: "over", ...OTHER });
        await assert.rejects(again(), /100 runs in a row/);
        assert.equal(e.state.refusesSessions, true);
        await e.req("send", { text: "mine", message: "mine" });
        await e.waitFor(ended(third, "mine"), 5000);
        await e.waitFor((x) => !x.state.refusesSessions, 5000);
        assert.equal((await again()).disposition, "started", "the same ID works now");
        await e.waitFor(ended(third, "over"), 5000);
      });
    });
  });
});

/** The user messages that Pi has taken: those in its session's files. */
function takenByPi(files: Set<string>): string[] {
  return [...files].flatMap((f) =>
    jsonLines(f)
      .filter((e) => e.message?.role === "user")
      .map((e) => parseHcEnvelope(e.message.content[0].text).text),
  );
}

async function randomOrder(seed: number): Promise<void> {
  const r = dice(seed);
  const dir = tempDir(`pich-random-${seed}-`);
  mkdirSync(join(dir, "cwd"));
  // Half of them with a slow Pi, so that more steps come before it has answered the last one.
  const scenario = { ...SCENARIO, lagMs: seed % 2 ? 0 : 40 };
  const open = () => startHost({ name: "random", scenario, speed: 8, dir });
  let h = await open();
  await h.client.waitFor(idle, 10_000);
  const own = new Set<string>();
  const ids: string[] = [];
  /** Pi can have taken one of these without the host's knowledge. */
  const atKill = new Set<string>();
  const files = new Set<string>();
  const boxes: string[] = [];
  // A killed host doesn't answer, and the wait for its answer would outlive the test.
  const ask = (op: string, args: object = {}) => void h.client.req(op, args, 3000).catch(() => {});
  try {
    for (let step = 0; step < 60; step++) {
      const c = h.client;
      const what = r(20);
      const queued = [...(c.state.queue.steeringIds ?? []), ...(c.state.queue.followUpIds ?? [])].filter(Boolean);
      const some = queued[r(queued.length || 1)];
      if (what < 11) {
        const word = ["quick", "quick", "work", "work", "long", "fail", "ask", "recover", "crash"][r(9)];
        const text = `${word} ${step}`;
        const mode = ["auto", "steer", "followUp"][r(3)];
        const mine = r(3) === 0;
        ids.push(text);
        if (mine) own.add(text);
        ask("send", { text, mode, message: text, ...(mine ? {} : OTHER) });
      } else if (what < 13) ask("abort");
      else if (what === 13 && some) ask("queue_remove", { message: some });
      else if (what === 14 && some) ask("queue_move", { message: some, to: r(2) ? "steer" : "followUp" });
      else if (what < 17 && c.state.dialog) {
        const { id } = c.state.dialog;
        ask("dialog_answer", { dialog: id, ...(r(2) ? { cancelled: true } : { confirmed: true, value: "x" }) });
      } else if (what === 17) ask("resume");
      else if (what === 18 && r(3) === 0) {
        const ends = new Set(messageLines(h).flatMap((l) => (l.end ? [l.id] : [])));
        for (const id of ids) if (!ends.has(id)) atKill.add(id);
        h.proc.kill("SIGKILL");
        await h.exited;
        h = await open();
      }
      if (r(3)) await sleep(r(60));
      if (h.client.state?.sessionFile) files.add(h.client.state.sessionFile);
      if (h.client.state?.editorText) boxes.push(h.client.state.editorText);
    }
    // Stop what still runs, until nothing starts any more.
    const c = h.client;
    const until = Date.now() + 20_000;
    for (let quietFor = 0; quietFor < 5; ) {
      if (Date.now() > until) assert.fail(`seed ${seed}: still ${c.state.phase} after 20 s`);
      if (!["idle", "exited"].includes(c.state.phase)) {
        quietFor = 0;
        await c.req("abort").catch(() => {});
      } else if (c.state.dialog) {
        quietFor = 0;
        await c.req("abort").catch(() => {});
      } else if (c.state.phase === "idle" && c.state.queue.steering.length + c.state.queue.followUp.length) {
        // Pi keeps what came into its queue between the two halves of a stop, until its next run.
        quietFor = 0;
        await c.req("send", { text: "quick end" }).catch(() => {});
      } else quietFor++;
      await sleep(60);
    }
    if (c.state.sessionFile) files.add(c.state.sessionFile);
    if (c.state.editorText) boxes.push(c.state.editorText);

    const lines = messageLines(h);
    const byPi = takenByPi(files);
    for (const id of ids) {
      const mine = lines.filter((l) => l.id === id);
      const say = `seed ${seed}, ${id}: ${JSON.stringify(mine)}`;
      // The host may have been killed before it read the message at all.
      if (atKill.has(id) && !mine.length) continue;
      const ends = mine.filter((l) => l.end).map((l) => l.end);
      const taken = mine.some((l) => l.taken);
      assert.equal(ends.length, 1, say);
      assert.equal(ends[0] === "lost", !taken, say);
      const times = byPi.filter((t) => t === id).length;
      assert.ok(times <= 1, `${say}: Pi has it ${times} times`);
      if (!atKill.has(id)) assert.equal(taken, times === 1, `${say}: Pi has it ${times} times`);
      if (!own.has(id)) assert.ok(!boxes.some((b) => b.split("\n\n").includes(id)), `${say}: in the text box`);
    }
  } finally {
    await h.stop();
  }
}

test("random sends, stops, moves, answers, restarts and kills: each message has one end, and it was taken if Pi has it", async () => {
  const first = Number(process.env.SEED) || 1;
  const runs = await Promise.allSettled([0, 1, 2, 3].map((i) => randomOrder(first + i)));
  for (const run of runs) if (run.status === "rejected") throw run.reason;
});
