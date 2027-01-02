// What the chat's next host still has of the last one's queue and returned texts (protocol.md "The queue after a restart").

import assert from "node:assert/strict";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { Kept, type KeptMessage } from "../src/kept.ts";
import { sessionSource } from "../src/providers/pi/sessions.ts";
import { parseHcEnvelope } from "../src/sender.ts";
import {
  became,
  dice,
  ended,
  type Host,
  idle,
  jsonLines,
  piSession,
  running,
  sleep,
  startHost,
  tempDir,
  text,
} from "./harness.ts";

const bash = (args: object) => [
  { assistant: { text: "Working.", tools: [{ name: "bash", args: { command: "x" } }] } },
  { tool: { name: "bash", output: "ok\n", ...args } },
];
const error = { assistant: { text: "", stopReason: "error", errorMessage: "overloaded" } };
/** What a message makes the fake Pi do, by a word in it. */
const SCENARIO = {
  prompts: [
    { match: "work", steps: [...bash({ duration: 1500 }), { assistant: { text: "Worked." } }] },
    { match: "long", steps: bash({ until: "abort", every: 50 }) },
    { match: "late-fail", steps: [...bash({ duration: 1500 }), error] },
    { match: "crash", steps: [{ assistant: { text: "Oh." } }, { wait: 50 }, { crash: 1 }] },
    {
      match: "ask",
      steps: [{ dialog: { method: "confirm", title: "Delete it?" } }, { assistant: { text: "Asked." } }],
    },
  ].map((p) => ({ ...p, once: false })),
};
const SESSION = { from: "Other", fromSession: { machine: "m", session: "s" } };
const PLUGIN = { from: "triage", fromPlugin: "triage" };

/** Starts a chat, and passes what starts its next host after the last one has ended. */
async function chat(name: string, run: (h: Host, next: () => Promise<Host>) => Promise<void>, more: object = {}) {
  const opts = { name, scenario: { ...SCENARIO, ...more }, speed: 2 };
  const hosts = [await startHost(opts)];
  const ready = (h: Host) => h.client.waitFor((x) => idle(x) || running(x) || !!x.state.dialog, 10_000);
  try {
    await ready(hosts[0]!);
    await run(hosts[0]!, async () => {
      const h = await startHost({ ...opts, dir: hosts[0]!.dir });
      hosts.push(h);
      await ready(h);
      return h;
    });
  } finally {
    for (const h of hosts) await h.stop();
  }
}

/** The user messages in the sessions of a chat. */
function takenByPi(h: Host): string[] {
  const dir = join(h.dir, "sessions");
  if (!existsSync(dir)) return [];
  return readdirSync(dir, { recursive: true, encoding: "utf8" })
    .filter((f) => f.endsWith(".jsonl"))
    .flatMap((f) => jsonLines(join(dir, f)))
    .filter((e) => e.message?.role === "user")
    .map((e) => parseHcEnvelope(e.message.content[0].text).text);
}

const box = (c: ChatClient) => [c.state.editorText, c.state.editorImages];

/** Attaches a picture, and returns its path. */
async function picture(h: Host): Promise<string> {
  const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";
  const file = join(h.dir, "shot.png");
  writeFileSync(file, Buffer.from(png, "base64"));
  return (await h.client.req("attach_image", { path: file })).path;
}

for (const end of ["stop", "kill"] as const) {
  test(`the host ends (${end}) after a failed run: the next one still has the texts for the text box, with their pictures`, async () => {
    await chat(`kept-failed-${end}`, async (h, next) => {
      const c = h.client;
      const image = await picture(h);
      await c.req("send", { text: "late-fail", message: "m0" });
      await c.waitFor(running, 5000);
      await c.req("send", { text: "first", mode: "followUp", message: "m1", images: [image] });
      await c.req("send", { text: "second", mode: "followUp", message: "m2" });
      await c.waitFor((x) => x.state.editorText !== null, 10_000);
      await h[end]();
      const second = await next();
      assert.deepEqual(box(second.client), ["first\n\nsecond", [image]]);
      assert.ok(existsSync(image));
      assert.deepEqual([became(second, "m1"), became(second, "m2")], [["lost"], ["lost"]]);
      await second.client.req("ack_editor_text");
      await second[end]();
      const third = await next();
      assert.deepEqual(box(third.client), [null, []], "the text box has them now");
      assert.deepEqual(takenByPi(third), ["late-fail"]);
    });
  });

  test(`the host ends (${end}) in the middle of a run: the person's messages go to the text box, the others to Pi`, async () => {
    await chat(`kept-run-${end}`, async (h, next) => {
      const c = h.client;
      const image = await picture(h);
      await c.req("send", { text: "long", message: "m0" });
      await c.waitFor(running, 5000);
      await c.req("send", { text: "steer", message: "m1", images: [image] });
      await c.req("send", { text: "from a session", message: "s1", ...SESSION });
      await c.req("send", { text: "held", mode: "followUp", message: "m2" });
      await c.req("send", { text: "from a plugin", mode: "followUp", message: "p1", ...PLUGIN });
      await c.waitFor((x) => x.state.queue.steering.length === 2 && x.state.queue.followUp.length === 2, 5000);
      await h[end]();
      const second = await next();
      const d = second.client;
      assert.deepEqual(box(d), ["steer\n\nheld", [image]]);
      await d.waitFor((x) => ended(second, "p1")() && idle(x), 10_000);
      assert.deepEqual(takenByPi(second), ["long", "from a session", "from a plugin"]);
      const senders = second.items("user").map((i) => [i.from, i.fromSession, i.fromPlugin]);
      assert.deepEqual(senders.slice(1), [
        [SESSION.from, SESSION.fromSession, undefined],
        [PLUGIN.from, undefined, PLUGIN.fromPlugin],
      ]);
      const all = ["m0", "m1", "m2", "s1", "p1"].map((id) => became(second, id));
      const cut = end === "stop" ? "stopped" : "failed";
      assert.deepEqual(all, [["taken", cut], ["lost"], ["lost"], ["taken", "done"], ["taken", "done"]]);
    });
  });
}

test("a host that is killed while it hands over a message: the client or the text box has it, or Pi, and never two of them", async () => {
  // Pi reads each request late, so the kill comes before, while and after it takes the messages.
  await Promise.all(
    [0, 15, 30, 60, 100, 150].map((ms) =>
      chat(
        `kept-handing-${ms}`,
        async (h, next) => {
          const c = h.client;
          const answered = new Map<string, boolean>();
          const send = (id: string, more = {}) =>
            void c.req("send", { text: id, message: id, ...more }, 3000).then(
              ({ disposition }) => answered.set(id, disposition !== "unknown"),
              () => {},
            );
          send("one");
          send("two");
          send("theirs", SESSION);
          await sleep(ms);
          await h.kill();
          const second = await next();
          await second.client.waitFor(idle, 5000);
          await sleep(300); // for a message that waits in the lane
          const taken = takenByPi(second);
          const back = (second.client.state.editorText ?? "").split("\n\n");
          for (const id of ["one", "two"]) {
            const places = [...taken, ...back].filter((x) => x === id).length;
            assert.ok(places === 1 || (places === 0 && !answered.get(id)), `${id}: ${taken} / ${back}`);
          }
          assert.ok(taken.filter((x) => x === "theirs").length <= 1, `${taken}`);
          if (answered.get("theirs")) assert.ok(taken.includes("theirs"));
          assert.ok(!back.includes("theirs"));
        },
        { lagMs: 80 },
      ),
    ),
  );
});

test("a message that the client still has, since no host answered for it, doesn't go to the text box too", async () => {
  await chat("kept-unanswered", async (h, next) => {
    const { pid } = h.piCommands().findLast((x) => x.type === "_start");
    process.kill(pid, "SIGSTOP"); // it never answers
    void h.client.req("send", { text: "mine", message: "m1" }, 2000).catch(() => {});
    await h.waitKept(1);
    process.kill(pid, "SIGKILL");
    await h.kill();
    const { client } = await next();
    assert.deepEqual(box(client), [null, []]);
    assert.deepEqual(await client.req("send", { text: "mine", message: "m1" }), { disposition: "unknown" });
  });
});

test("the messages of other sessions end as lost if the session was closed meanwhile, and the person's stay", async () => {
  await chat("kept-reopened", async (h, next) => {
    const c = h.client;
    await c.req("send", { text: "long" });
    await c.waitFor(running, 5000);
    await c.req("send", { text: "theirs", mode: "followUp", message: "s1", ...SESSION });
    await c.req("send", { text: "mine", mode: "followUp", message: "m1" });
    await h.stop();
    const reopened = await startHost({ ...h.opts, dir: h.dir, reopened: true });
    try {
      await reopened.client.waitFor(idle, 10_000);
      assert.deepEqual(box(reopened.client), ["mine", []]);
      assert.deepEqual(became(reopened, "s1"), ["lost"]);
    } finally {
      await reopened.stop();
    }
    assert.deepEqual(takenByPi(await next()), ["long"]);
  });
});

test("a removed, an edited and a moved message are where the person put them, also after a kill", async () => {
  await chat("kept-moved", async (h, next) => {
    const c = h.client;
    await c.req("send", { text: "long" });
    await c.waitFor(running, 5000);
    for (const id of ["removed", "edited", "moved"]) await c.req("send", { text: id, mode: "followUp", message: id });
    await c.waitFor((x) => x.state.queue.followUp.length === 3, 5000);
    const [removed, edited, moved] = c.state.queue.followUpIds;
    await c.req("queue_remove", { message: removed });
    await c.req("queue_edit", { message: edited });
    await c.req("queue_move", { message: moved, to: "steer" });
    await h.kill();
    const { client } = await next();
    assert.deepEqual(box(client), ["edited\n\nmoved", []]);
  });
});

test("Pi's session says which messages Pi has taken", () => {
  const dir = tempDir("pich-took-");
  const file = join(dir, "s.jsonl");
  const source = sessionSource(dir, []);
  piSession(file, dir, "2025-01-01T00:00:00.000Z", [text("user", "before"), text("assistant", "ok")]);
  const at = source.size(file);
  const took = (...texts: string[]) =>
    source.took(texts.map((t) => ({ text: t, rest: t.startsWith("/skill") ? "rest" : undefined, session: file, at })));
  const add = (role: string, t: string) => {
    const line = JSON.stringify({ type: "message", message: { role, content: [{ type: "text", text: t }] } });
    writeFileSync(file, `${readFileSync(file, "utf8")}${line}\n`);
  };
  assert.deepEqual(took("before"), ["no"], "an older message with the same text");
  add("user", "same");
  add("assistant", "two");
  assert.deepEqual(took("same", "same", "two"), ["yes", "no", "no"]);
  add("user", '<skill name="x">…</skill>\n\nrest');
  assert.deepEqual(took("same", "/skill:x rest"), ["yes", "yes"]);
  assert.deepEqual(took("same", "other"), ["yes", "unknown"], "Pi or an extension can have changed the text");
  const gone = { text: "x", session: join(dir, "none.jsonl"), at: 0 };
  assert.deepEqual(source.took([gone, { ...gone, session: null }]), ["no", "unknown"]);
});

test("the queue's file: a message that the disk refuses isn't kept, and a file that can't be read is put aside", () => {
  const dir = tempDir("pich-kept-");
  const path = join(dir, "q.json");
  const log: string[] = [];
  const open = () => new Kept(path, (x) => log.push(x));
  const message = (id: string): KeptMessage => ({ id, text: id, images: [] });
  const kept = open();
  kept.put(message("a"));
  mkdirSync(`${path}.tmp`); // no file can be written there
  assert.throws(() => kept.put(message("b")), /could not write the message down/);
  assert.equal(kept.has("b"), false);
  assert.deepEqual(open().all, [message("a")]);
  writeFileSync(path, "{");
  const fresh = open();
  assert.deepEqual([fresh.all, fresh.returned], [[], []]);
  assert.match(log.at(-1)!, /could not read the queue/);
  assert.equal(readdirSync(dir).filter((f) => f.endsWith(".unreadable")).length, 1);
});

async function randomOrder(seed: number): Promise<void> {
  const r = dice(seed);
  // Half of them with a slow Pi, so that more steps come before it has answered the last one.
  const opts = { name: `kept-random-${seed}`, scenario: { ...SCENARIO, lagMs: seed % 2 ? 0 : 40 }, speed: 8 };
  let h = await startHost(opts);
  const { dir } = h;
  await h.client.waitFor(idle, 10_000);
  /** What the client knows of each message. "accepted": the host has it. "maybe": its client keeps it, and Pi can have it. */
  const sent = new Map<string, { own: boolean; state: "accepted" | "maybe" | "refused" | "removed" }>();
  const clients: ChatClient[] = [h.client];
  const steps: string[] = [];
  // A killed host doesn't answer, and the wait for its answer would outlive the test.
  const ask = (op: string, args: object = {}) => h.client.req(op, args, 3000);
  const acknowledge = async () => {
    const c = h.client;
    const before = c.state.editorText;
    await c.req("ack_editor_text");
    await c.waitFor((x) => x.state.editorText === null || x.state.editorText !== before, 3000);
  };
  const open: Promise<unknown>[] = [];
  /** What each client was told to put into its text box. */
  const texts = () =>
    clients
      .flatMap((c, i) =>
        c.records.flatMap((x) =>
          x.state?.editorText === undefined ? [] : [`${i}: ${JSON.stringify(x.state.editorText)}`],
        ),
      )
      .join("\n");
  const quietly = (p: Promise<unknown>) => void open.push(p.catch(() => {}));
  try {
    for (let step = 0; step < 60; step++) {
      const c = h.client;
      const { queue } = c.state;
      const rows = [
        ...queue.steering.map((t: string, i: number) => ({ text: t, id: queue.steeringIds?.[i] })),
        ...queue.followUp.map((t: string, i: number) => ({ text: t, id: queue.followUpIds?.[i] })),
      ].filter((m) => m.id);
      const some = rows[r(rows.length || 1)];
      const what = r(22);
      if (what < 11) {
        const word = ["quick", "quick", "work", "work", "long", "late-fail", "ask", "crash"][r(8)];
        const id = `${word} ${step}`;
        const own = r(3) > 0;
        const named = !own || r(3) > 0; // with an ID of its client
        const m = { own, state: "maybe" as "accepted" | "maybe" | "refused" | "removed" };
        sent.set(id, m);
        const mode = ["auto", "steer", "followUp"][r(3)];
        steps.push(`send ${own ? "own" : "other"} ${mode} ${id}`);
        const more = { ...(named ? { message: id } : {}), ...(own ? {} : r(2) ? SESSION : PLUGIN) };
        quietly(
          ask("send", { text: id, mode, ...more }).then(
            ({ disposition }) => {
              if (disposition !== "unknown" && m.state === "maybe") m.state = "accepted";
            },
            (e) => {
              if (!/no answer/.test(String(e))) m.state = "refused";
            },
          ),
        );
      } else if (what < 13) {
        steps.push("abort");
        quietly(ask("abort"));
      } else if (what === 13 && some) {
        steps.push(`remove ${some.text}`);
        const m = sent.get(some.text);
        // Until the host says so, it can be anywhere.
        const before = m?.state;
        if (m) m.state = "maybe";
        quietly(
          ask("queue_remove", { message: some.id }).then(
            () => void (m && (m.state = "removed")),
            (e) => void (m && /Too late|already|no longer|can't/.test(String(e)) && (m.state = before!)),
          ),
        );
      } else if (what === 14 && some) {
        const to = r(2) ? "steer" : "followUp";
        steps.push(`move ${some.text} to ${to}`);
        quietly(ask("queue_move", { message: some.id, to }));
      } else if (what === 15 && some) {
        steps.push(`edit ${some.text}`);
        quietly(ask("queue_edit", { message: some.id }));
      } else if (what < 18 && c.state.dialog) {
        steps.push("answer");
        quietly(
          ask("dialog_answer", { dialog: c.state.dialog.id, ...(r(2) ? { cancelled: true } : { confirmed: true }) }),
        );
      } else if (what === 18) {
        steps.push("resume");
        quietly(ask("resume"));
      } else if (what === 19 && c.state.editorText) {
        steps.push("acknowledge");
        await acknowledge();
      } else if (what > 19) {
        const end = r(3) ? "kill" : "stop";
        steps.push(end);
        await h[end]();
        h = await startHost({ ...opts, dir });
        clients.push(h.client);
      }
      if (r(3)) await sleep(r(60));
    }
    // Stop what still runs, until nothing starts any more.
    steps.push("end");
    const until = Date.now() + 30_000;
    for (let quietFor = 0; quietFor < 5; ) {
      const c = h.client;
      if (Date.now() > until) assert.fail(`still ${c.state.phase}`);
      if (!["idle", "exited"].includes(c.state.phase) || c.state.dialog) {
        quietFor = 0;
        await ask("abort").catch(() => {});
      } else if (c.state.phase === "idle" && c.state.queue.steering.length + c.state.queue.followUp.length) {
        quietFor = 0; // Pi keeps what came into its queue between the two halves of a stop, until its next run
        await ask("send", { text: "quick end" }).catch(() => {});
      } else quietFor++;
      await sleep(60);
    }
    await Promise.all(open);
    // The next host has the texts that nobody has acknowledged, and nothing else.
    await h.kill();
    h = await startHost({ ...opts, dir });
    clients.push(h.client);
    await h.client.waitFor(idle, 10_000);
    if (h.client.state.editorText) await acknowledge();
    await sleep(100);

    const boxed: string[] = [];
    for (const c of clients) {
      let waits: string | null = null;
      for (const { state } of c.records) {
        if (state?.editorText === undefined) continue;
        if (state.editorText === null && waits) boxed.push(...waits.split("\n\n"));
        waits = state.editorText;
      }
    }
    const taken = takenByPi(h);
    for (const [id, { own, state }] of sent) {
      const [byPi, inBox] = [taken, boxed].map((list) => list.filter((t) => t === id).length) as [number, number];
      const say = `${id} (${own ? "own" : "other"}, ${state}): ${byPi} times in Pi, ${inBox} in the text box`;
      assert.ok(byPi + inBox <= 1, say);
      if (!own) assert.equal(inBox, 0, say);
      if (own && state === "accepted") assert.equal(byPi + inBox, 1, say);
      if (state === "removed" || state === "refused") assert.equal(byPi + inBox, 0, say);
      if (!own && became(h, id).length) assert.equal(became(h, id).at(-1) === "lost", byPi === 0, say);
    }
    const file = JSON.parse(readFileSync(join(h.stateDir, "queue", `${h.chat}.json`), "utf8"));
    assert.deepEqual(file, { messages: [], returned: [] });
  } catch (e) {
    throw new Error(`seed ${seed}: ${(e as Error).message}\n${steps.join("\n")}\n${texts()}`, { cause: e });
  } finally {
    await h.stop();
  }
}

test("random messages, failures, stops, moves, restarts and kills: each text is with Pi or in the text box, once", async () => {
  const first = Number(process.env.SEED) || 1;
  const runs = await Promise.allSettled([0, 1, 2, 3].map((i) => randomOrder(first + i)));
  for (const run of runs) if (run.status === "rejected") throw run.reason;
});
