import assert from "node:assert/strict";
import { existsSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import type { Span } from "../src/ansi.ts";
import type { ChatClient } from "../src/client.ts";
import { lockPath } from "../src/registry.ts";
import { FAKE_PI, idle, startHost, tempDir } from "./harness.ts";

test("Pi crashes mid-run: the run closes, the error shows, the next send restarts Pi on the same session", async () => {
  const h = await startHost({ name: "crash", scenario: "crash.json", speed: 2 });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    const file = c.state.sessionFile;
    assert.ok(file && existsSync(lockPath(file)), "lock held while Pi runs");
    await c.req("send", { text: "Run the tests" });
    await c.waitFor((x) => x.state.phase === "exited", 8000, "exited");
    assert.match(c.state.error, /Pi exited \(code 1\):\nfake-pi: crashing with code 1/);
    const tool = c.items.find((i) => i.kind === "tool");
    assert.equal(tool.status, "error");
    assert.match(tool.output, /running 12 tests[\s\S]*Pi exited before this tool finished/);
    assert.ok(
      c.items.every((i) => !i.streaming),
      "nothing left streaming",
    );
    const notice = c.items.at(-1);
    assert.equal(notice.kind, "notice");
    assert.equal(notice.level, "error");
    assert.equal(notice.text, "Pi exited (code 1)\nSend a message or use /reload to restart Pi on this session.");
    assert.ok(!existsSync(lockPath(file)), "lock released when Pi is gone");

    // Sending again restarts Pi with --session and resumes from its history.
    const r = await c.req("send", { text: "idle-crash please" });
    assert.ok(["started", "pending"].includes(r.disposition));
    await c.waitFor(
      (x) => idle(x) && x.items.some((i) => i.kind === "assistant" && i.text.startsWith("ok:")),
      10_000,
      "answered after restart",
    );
    assert.equal(c.state.sessionFile, file, "same session");
    assert.equal(c.state.error, null);
    const users = c.items.filter((i) => i.kind === "user").map((i) => i.text);
    assert.deepEqual(users, ["Run the tests", "idle-crash please"], "history kept across the restart");
    h.artifact("crash-mid-run");
  } finally {
    await h.stop();
  }
});

test("Pi exits between turns: surfaced at once, not only on the next send", async () => {
  const h = await startHost({ name: "crash-idle", scenario: "crash.json", speed: 1 });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "/die" });
    await c.waitFor((x) => x.state.phase === "exited", 5000, "exited while idle");
    assert.match(c.state.error, /code 3/);
    assert.ok(c.items.some((i) => i.kind === "notice" && i.level === "error" && /\/reload/.test(i.text)));
    // /reload restarts it.
    await c.req("send", { text: "/reload" });
    await c.waitFor(idle, 10_000, "idle after reload");
    assert.equal(c.state.error, null);
    h.artifact("crash-between-turns");
  } finally {
    await h.stop();
  }
});

test("/reload while Pi runs: a new Pi on the same session, with the conversation", async () => {
  const h = await startHost({ name: "reload", speed: 4 });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "hello" });
    await c.waitFor((x) => idle(x) && x.items.at(-1)?.text === "ok: hello", 5000, "answered");
    const file = c.state.sessionFile;
    await c.req("send", { text: "/reload" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 10_000, "idle after reload");
    const starts = h.piCommands().filter((x) => x.type === "_start");
    assert.equal(starts.length, 2);
    assert.throws(() => process.kill(starts[0].pid, 0), /ESRCH/, "the first Pi is gone");
    assert.equal(starts[1].argv[starts[1].argv.indexOf("--session") + 1], file);
    assert.equal(c.state.sessionFile, file);
    assert.deepEqual(
      c.items.map((i) => i.text),
      ["hello", "ok: hello"],
    );
    h.artifact("reload");
  } finally {
    await h.stop();
  }
});

test("/reload again, and a message, while Pi is still exiting or starting: one Pi at a time, each request answered", async () => {
  // As with an extension whose session_shutdown and session_start handlers are slow.
  const h = await startHost({
    name: "reload-twice",
    speed: 1,
    scenario: { exitDelayMs: 100, startup: [{ wait: 300 }], startupBlocksStdin: true },
  });
  try {
    const c = h.client;
    const send = (text: string) => c.req("send", { text });
    await c.waitFor(idle, 10_000);
    await send("hello");
    await c.waitFor((x) => idle(x) && x.items.at(-1)?.text === "ok: hello", 5000, "answered");
    const requests = h.atOnce(() => [send("/reload"), send("/reload"), send("still there?")]); // while the first Pi is exiting
    await h.waitPi("_start", 2);
    requests.push(send("/reload")); // while the second Pi is starting
    assert.deepEqual(
      (await Promise.all(requests)).map((r) => r.disposition),
      ["handled", "handled", "started", "handled"],
    );
    await c.waitFor(
      (x) => idle(x) && x.items.at(-1)?.text === "ok: still there?",
      5000,
      "the message reached the last Pi",
    );
    assert.deepEqual(
      c.items.map((i) => i.text),
      ["hello", "ok: hello", "still there?", "ok: still there?"],
    );
    assert.deepEqual(
      h.piLives,
      ["_start", "_exit", "_start", "_exit", "_start"],
      "each Pi had exited before the next started",
    );
    h.artifact("reload-twice");
  } finally {
    await h.stop();
  }
});

test("the host ends while the old Pi hangs after a /reload: that Pi ends too, and the host doesn't start another", async () => {
  const h = await startHost({ name: "reload-exit", scenario: { exitDelayMs: 60_000 } });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    const { pid } = h.piCommands().find((x) => x.type === "_start");
    c.req("send", { text: "/reload" }).catch(() => {}); // the host ends before it can answer
    await c.req("ack_editor_text"); // once this is answered, the host is already stopping Pi
    h.proc.kill("SIGTERM");
    assert.equal(await h.exited, 0);
    assert.throws(() => process.kill(pid, 0), /ESRCH/, "Pi is gone");
    assert.deepEqual(h.piLives, ["_start"]);
  } finally {
    await h.stop();
  }
});

test("Pi doesn't start, or is killed: the chat says why, and /reload starts it", async () => {
  const dir = realpathSync(tempDir("pich-start-fails-"));
  const pi = join(dir, "pi");
  writeFileSync(pi, "#!/bin/sh\necho 'Error: Unknown option: --modle' >&2\nexit 2\n", { mode: 0o755 });
  const session = join(dir, "sessions", "chat.jsonl");
  const h = await startHost({ name: "start-fails", dir, pi, session });
  try {
    const c = h.client;
    await c.waitFor((x) => x.state.phase === "error", 10_000, "the error");
    assert.equal(c.state.error, "Pi failed to start (code 2):\nError: Unknown option: --modle");
    assert.match(c.items.at(-1).text, /Send a message or use \/reload to restart Pi/);
    assert.ok(!existsSync(lockPath(session)), "the session is free for another chat");
    await assert.rejects(
      c.req("send", { text: "hello" }),
      /^Error: Pi failed to start \(code 2\):\nError: Unknown option: --modle$/,
    );
    // A Pi that runs on, but answers get_state with an error.
    writeFileSync(
      pi,
      `#!/bin/sh\nread -r line\necho '{"id":"h1","type":"response","command":"get_state","success":false,"error":"no model"}'\nexec cat >&2\n`,
    );
    const refused = (text: string) =>
      assert.rejects(c.req("send", { text }, 5000), /^Error: Pi failed to start: no model$/);
    await Promise.all(h.atOnce(() => [refused("/reload"), refused("hello")]));
    assert.equal(c.state.phase, "error");
    writeFileSync(pi, `#!/bin/sh\nexec "${FAKE_PI}" "$@"\n`);
    await c.req("send", { text: "/reload" });
    await c.waitFor(idle, 10_000, "started");
    assert.equal(c.state.error, null);
    process.kill(h.piCommands().find((x) => x.type === "_start").pid, "SIGKILL"); // as a server that runs out of memory does
    await c.waitFor((x) => x.state.phase === "exited", 5000, "killed");
    assert.equal(c.state.error, "Pi exited (signal SIGKILL)");
    h.artifact("start-fails");
  } finally {
    await h.stop();
  }
});

test("Pi ends with a Node error while it starts: the chat and its log show Node's message", async () => {
  const dir = realpathSync(tempDir("pich-node-error-"));
  const pi = join(dir, "pi.mjs");
  writeFileSync(pi, `#!/usr/bin/env node\nimport "no-such-package-47";\n`, { mode: 0o755 });
  const h = await startHost({ name: "node-error", dir, pi, session: join(dir, "sessions", "chat.jsonl") });
  try {
    await h.client.waitFor((x) => x.state.phase === "error", 10_000, "the error");
    const error = h.client.state.error;
    assert.match(error, /Cannot find package 'no-such-package-47' imported from /);
    assert.match(error, /^Pi failed to start \(code 1\):\n/);
    assert.match(error, /\nNode\.js v\d+/, "the error reaches the end of what Pi printed");
    assert.ok(
      readFileSync(join(h.stateDir, "logs", `${h.chat}.log`), "utf8").includes(error),
      "the log has the same lines",
    );
    assert.equal(
      h.client.items.at(-1).text,
      "Pi failed to start (code 1)\nSend a message or use /reload to restart Pi on this session.",
      "the notice gives only the reason",
    );
  } finally {
    await h.stop();
  }
});

for (const [how, command, phase] of [
  ["Pi exits by itself", "/die", "exited"],
  ["/reload restarts Pi", "/reload", "idle"],
] as const)
  test(`an extension's status, widget and title go when ${how}`, async () => {
    const h = await startHost({
      name: `ext-ui-${command.slice(1)}`,
      scenario: {
        extensionCommands: {
          show: [
            { ui: { method: "setStatus", statusKey: "build", statusText: "building" } },
            { ui: { method: "setWidget", widgetKey: "todo", widgetLines: ["1. compile"] } },
            { ui: { method: "setTitle", title: "Build" } },
          ],
          die: [{ crash: 3 }],
        },
      },
    });
    try {
      const c = h.client;
      await c.waitFor(idle, 10_000);
      await c.req("send", { text: "/show" });
      await c.waitFor(
        (x) => idle(x) && x.state.statuses.length === 1 && x.state.widgets.length === 1 && x.state.title === "Build",
        5000,
        "the status, the widget and the title",
      );
      await c.req("send", { text: command });
      await c.waitFor((x) => x.state.phase === phase, 10_000, phase);
      const { statuses, widgets, title } = c.state;
      assert.deepEqual({ statuses, widgets, title }, { statuses: [], widgets: [], title: null });
      h.artifact(`extension-ui-${command.slice(1)}`);
    } finally {
      await h.stop();
    }
  });

// What an extension shows, as a step of the fake Pi.
const status = (statusKey: string, statusText: string) => ({ ui: { method: "setStatus", statusKey, statusText } });
const widget = (widgetKey: string, ...widgetLines: string[]) => ({
  ui: { method: "setWidget", widgetKey, widgetLines },
});
const title = (text: string) => ({ ui: { method: "setTitle", title: text } });

/** What the chat shows of its extensions. */
function extensionUi(c: ChatClient): { statuses: string[]; widgets: string[]; title: string | null } {
  const text = (spans: Span[]) => spans.map((s) => s.text).join("");
  return {
    statuses: c.state.statuses.map((s: any) => `${s.key}: ${text(s.spans)}`),
    widgets: c.state.widgets.map((w: any) => `${w.key}: ${w.lines.map(text).join(" / ")}`),
    title: c.state.title,
  };
}

test("after an extension's command changes the session, the chat shows only what the new session's extensions set and still ask", async () => {
  // The old session's /ask waits for its answer. Each new session's extension asks two questions as it starts, without
  // waiting for the answers, and then takes a while. The test answers one of them meanwhile.
  const h = await startHost({
    name: "ext-ui-session",
    scenario: {
      startup: [status("branch", "main")],
      extensionCommands: {
        show: [status("build", "building"), widget("todo", "1. compile", "2. test"), title("Build")],
        ask: [{ dialog: { method: "confirm", title: "Delete the branch?" } }],
        fresh: [{ newSession: true }],
      },
      // The wait keeps Pi on the old session until the host has asked which one this came from.
      sessionShutdown: [status("build", "stopping"), title("Bye"), { wait: 300 }],
      sessionStart: [
        status("branch", "main"),
        { ui: { method: "confirm", title: "Trust this folder?", id: "trust" } },
        { ui: { method: "confirm", title: "Load the plugins?" } },
        { wait: 500 },
      ],
    },
  });
  try {
    const c = h.client;
    await c.waitFor((x) => idle(x) && x.state.statuses.length === 1, 10_000, "started");
    const first = c.state.sessionFile;
    await c.req("send", { text: "/show" });
    await c.waitFor((x) => x.state.title === "Build", 5000, "shown");
    await c.req("send", { text: "/ask" });
    await c.waitFor((x) => x.state.dialog?.title === "Delete the branch?", 5000, "the old session's question");
    const changed = c.req("send", { text: "/fresh" });
    await c.waitFor((x) => x.state.dialogsPending === 3, 5000, "the new session's questions");
    await c.req("dialog_answer", { dialog: "trust", confirmed: true });
    await changed;
    await c.waitFor((x) => x.state.sessionFile !== first && x.state.dialogsPending === 1, 5000, "the new session");
    assert.equal(c.state.dialog?.title, "Load the plugins?");
    assert.deepEqual(extensionUi(c), { statuses: ["branch: main"], widgets: [], title: null });
  } finally {
    await h.stop();
  }
});

test("an extension's command that starts a new session moves the chat there, and /reload keeps it there", async () => {
  // As in Pi's docs: /fresh only calls ctx.newSession(); /continue also sends a message in the new session.
  const h = await startHost({
    name: "ext-new-session",
    speed: 4,
    scenario: {
      startup: [status("branch", "main")],
      extensionCommands: {
        show: [status("build", "building")],
        fresh: [{ newSession: true }],
        continue: [{ newSession: true }, { prompt: "Continue from the replacement session" }],
      },
      sessionStart: [status("branch", "main")],
    },
  });
  try {
    const c = h.client;
    const texts = (x: ChatClient) => x.items.map((i: any) => i.text);
    await c.waitFor((x) => idle(x) && x.state.statuses.length === 1, 10_000, "started");
    await c.req("send", { text: "first message" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 5000, "answered");
    await c.req("send", { text: "/show" });
    await c.waitFor((x) => x.state.statuses.length === 2, 5000, "the old session's status");
    const first = c.state.sessionFile;

    assert.equal((await c.req("send", { text: "/fresh" })).disposition, "handled");
    await c.waitFor(
      (x) => idle(x) && x.state.sessionFile !== first && x.items.length === 0,
      5000,
      "/fresh: the new session",
    );
    assert.deepEqual(extensionUi(c).statuses, ["branch: main"], "the old session's status is gone");
    assert.ok(!existsSync(lockPath(first)), "the old session's lock released");
    const second = c.state.sessionFile;
    assert.ok(existsSync(lockPath(second)), "the new session's lock taken");

    await c.req("send", { text: "second message" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 5000, "answered in the new session");
    await c.req("send", { text: "/reload" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 5000, "reloaded");
    assert.equal(c.state.sessionFile, second);
    assert.deepEqual(texts(c), ["second message", "ok: second message"]);

    await c.req("send", { text: "/continue" });
    await c.waitFor((x) => idle(x) && x.state.sessionFile !== second, 5000, "/continue: the new session");
    assert.deepEqual(texts(c), ["Continue from the replacement session", "ok: Continue from the replacement session"]);
    const third = c.state.sessionFile;
    await c.req("send", { text: "/reload" });
    await c.waitFor((x) => idle(x) && x.items.length === 2, 5000, "reloaded");
    assert.equal(c.state.sessionFile, third);
    assert.deepEqual(texts(c), ["Continue from the replacement session", "ok: Continue from the replacement session"]);
  } finally {
    await h.stop();
  }
});

test("after an extension's command that starts a new session, the chat shows what that session's extensions set last", async () => {
  const h = await startHost({
    name: "ext-new-session-ui",
    speed: 4,
    scenario: {
      extensionCommands: {
        fresh: [
          status("build", "old"),
          { newSession: true },
          status("build", "one"),
          status("build", "two"),
          title("New"),
        ],
      },
    },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    const first = c.state.sessionFile;
    await c.req("send", { text: "/fresh" });
    await c.waitFor((x) => idle(x) && x.state.sessionFile !== first, 5000, "the new session");
    assert.deepEqual(extensionUi(c), { statuses: ["build: two"], widgets: [], title: "New" });
  } finally {
    await h.stop();
  }
});

test("if Pi can't say which session it is on after an extension's command, the chat says so", async () => {
  const h = await startHost({
    name: "ext-new-session-state-fails",
    speed: 4,
    scenario: {
      extensionCommands: { fresh: [{ newSession: true }, { failNext: "get_state" }] },
    },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    assert.equal((await c.req("send", { text: "/fresh" })).disposition, "handled");
    await c.waitFor((x) => x.items.some((i: any) => i.kind === "notice"), 5000, "the notice");
    const notice = c.items.find((i: any) => i.kind === "notice");
    assert.equal(notice.level, "warning");
    assert.equal(
      notice.text,
      "The chat couldn't ask Pi which session it is on after /fresh: Failed: get_state. If /fresh opened another session, the chat still shows the old one.",
    );
  } finally {
    await h.stop();
  }
});

test("an extension's command that starts a run in its new session without waiting for it: the chat shows the run until it ends", async () => {
  const h = await startHost({
    name: "ext-new-session-unawaited",
    speed: 4,
    scenario: {
      extensionCommands: { continue: [{ newSession: true }, { prompt: "Continue", noWait: true }] },
      prompts: [{ match: "Continue", steps: [{ wait: 2000 }, { assistant: { text: "done" } }] }],
    },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    const first = c.state.sessionFile;
    assert.equal((await c.req("send", { text: "/continue" })).disposition, "handled");
    await c.waitFor((x) => x.state.sessionFile !== first, 5000, "the new session");
    // Pi still works on the run: the chat says so, and doesn't go idle before Pi's answer.
    assert.equal(c.state.phase, "working");
    await c.waitFor((x) => x.items.some((i: any) => i.kind === "assistant"), 5000, "the answer");
    await c.waitFor(idle, 5000, "the run's end");
    assert.deepEqual(
      c.items.map((i: any) => [i.kind, i.text]),
      [
        ["user", "Continue"],
        ["assistant", "done"],
      ],
    );
  } finally {
    await h.stop();
  }
});

// What an extension shows in the timeline, as a step of the fake Pi.
const notify = (message: string, notifyType = "info") => ({ ui: { method: "notify", message, notifyType } });
const extensionNotices = (c: ChatClient) =>
  c.items.filter((i) => i.kind === "notice" && i.source !== "host").map((i) => i.text);

test("an extension's notice during its command shows at once, not when the command ends", async () => {
  // The chat keeps what extensions set while a command runs, since the command may change the session.
  const h = await startHost({
    name: "ext-command-notice",
    speed: 4,
    scenario: {
      extensionCommands: { check: [notify("Checking 3 files"), { wait: 8000 }] },
    },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    const sent = c.req("send", { text: "/check" });
    await c.waitFor((x) => extensionNotices(x).length === 1, 1000, "the notice while the command runs");
    assert.deepEqual(extensionNotices(c), ["Checking 3 files"]);
    await sent;
  } finally {
    await h.stop();
  }
});

test("an autonomous run: adopted, labelled by its cause, retry and compaction inside it", async () => {
  const h = await startHost({ name: "autonomous", scenario: "autonomous.json", speed: 1 });
  try {
    const c = h.client;
    // The run starts 300 ms after Pi and is short: on a loaded machine it can be over before the client connects. So the
    // run is checked by what it leaves.
    await c.waitFor(
      (x) => idle(x) && x.items.some((i) => i.kind === "notice" && i.source === "compaction"),
      10_000,
      "the run settled, compaction inside it",
    );
    const kinds = c.items.map((i) => `${i.kind}:${i.source ?? i.customType ?? ""}`);
    assert.deepEqual(kinds, [
      "notice:host",
      "custom:subagent-notify",
      "notice:retry",
      "assistant:",
      "notice:compaction",
    ]);
    const [cause, custom, retry, answer, compaction] = c.items;
    assert.equal(cause.text, "Started by subagent-notify.");
    assert.match(custom.text, /Subagent t7 review finished/);
    assert.match(retry.text, /^Retry succeeded/);
    assert.equal(answer.autonomous, true);
    assert.match(compaction.text, /^Compacted the conversation: 150k → 32k tokens\.$/);
    h.artifact("autonomous-run");
  } finally {
    await h.stop();
  }
});

test("an autonomous run an extension's user message started: labelled as such", async () => {
  const scenario = {
    timers: [
      { after: 300, steps: [{ run: [{ user: "Check the deploy" }, { assistant: { text: "The deploy is green." } }] }] },
    ],
  };
  const h = await startHost({ name: "autonomous-user", scenario, speed: 1 });
  try {
    const c = h.client;
    await c.waitFor((x) => idle(x) && x.items.some((i) => i.kind === "assistant"), 5000, "the run nobody prompted");
    assert.deepEqual(
      c.items.map((i) => [i.kind, i.text]),
      [
        ["notice", "Started by an extension message."],
        ["user", "Check the deploy"],
        ["assistant", "The deploy is green."],
      ],
    );
    assert.equal(c.items[1].source, "extension");
    assert.equal(c.items[1].from, "an extension", "a report card, not the person's message");
    h.artifact("autonomous-user-message");
  } finally {
    await h.stop();
  }
});

test("an oversized record (9 MiB) mid-tool and a garbage line: dropped, the head recovered, the turn finishes", async () => {
  const h = await startHost({
    name: "oversized",
    scenario: "oversized.json",
    speed: 1,
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "cat it" });
    await c.waitFor(
      (x) => idle(x) && x.items.some((i) => i.kind === "assistant" && i.text.includes("`end`")),
      15_000,
      "finished",
    );
    const tool = c.items.find((i) => i.kind === "tool");
    assert.equal(tool.title, "$ cat huge.log");
    assert.equal(tool.status, "done");
    assert.equal(tool.detail.exitCode, 0);
    assert.match(tool.output, /end\n$/);
    const warn = c.items.find((i) => i.kind === "notice" && i.level === "warning");
    assert.match(warn.text, /too large to show \(9\.0 MiB\)/);
    assert.equal(
      c.items.filter((i) => i.kind === "notice" && /too large/.test(i.text)).length,
      1,
      "one warning per run",
    );
    h.artifact("oversized-record");
  } finally {
    await h.stop();
  }
});

test("a lost agent_settled: the get_state probe settles the run", async () => {
  const h = await startHost({
    name: "no-settle",
    // The run's own records, but agent_settled never comes: emit everything by hand and hang (not streaming).
    scenario: {
      extensionCommands: {
        go: [
          { emit: [{ type: "agent_start" }, { type: "turn_start" }] },
          { assistant: { text: "Half a run." } },
          { emit: [{ type: "turn_end" }, { type: "agent_end", messages: [], willRetry: false }] },
        ],
      },
    },
    speed: 1,
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "/go" });
    await c.waitFor((x) => x.items.some((i) => i.kind === "assistant" && !i.streaming), 3000, "answer");
    await c.waitFor(idle, 8000, "settled by probe");
    assert.ok(h.piCommands().filter((x) => x.type === "get_state").length >= 2, "probed get_state");
    h.artifact("probe-settles");
  } finally {
    await h.stop();
  }
});

test("a command that never answers: a hint after 10 s, Esc still stops it; Pi gets HERDR_CHAT_HOST", async () => {
  const h = await startHost({
    name: "hung-cmd",
    speed: 1,
    scenario: { extensionCommands: { panel: [{ hang: true }] } },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    const start = h.piCommands()[0];
    assert.equal(start.type, "_start");
    assert.deepEqual(start.env, { HERDR_CHAT_HOST: "1" });
    assert.deepEqual(start.argv.slice(0, 2), ["--mode", "rpc"]);
    assert.equal((await c.req("send", { text: "/panel" })).disposition, "pending");
    assert.equal(c.state.phase, "working");
    await c.waitFor(
      (x) => x.items.some((i) => i.kind === "notice" && /\/panel hasn't answered/.test(i.text)),
      12_000,
      "hint",
    );
    await c.req("abort");
    await c.waitFor(idle, 3000, "Esc stops waiting");
    h.artifact("hung-command");
  } finally {
    await h.stop();
  }
});

test("Pi auto-retries after an errored request: a recovered retry sends the follow-up; a failed one returns it", async () => {
  // As real Pi does: the failed request ends as an errored assistant message, then auto_retry_start/end.
  const failed = { assistant: { text: "", stopReason: "error", errorMessage: "Headers Timeout Error" } };
  const h = await startHost({
    name: "retry-recovers",
    speed: 1,
    scenario: {
      prompts: [
        { match: "^follow", once: false, steps: [{ assistant: { text: "Follow-up answered." } }] },
        {
          match: "^flaky",
          steps: [
            failed,
            { retry: { errorMessage: "Headers Timeout Error", wait: 400 } },
            { assistant: { text: "Recovered." } },
          ],
        },
        {
          match: "^down",
          steps: [failed, { retry: { errorMessage: "Headers Timeout Error", wait: 400, success: false } }],
        },
      ],
    },
  });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "flaky request" });
    await c.waitFor((x) => x.state.phase === "working", 2000, "working");
    assert.equal((await c.req("send", { text: "follow up", mode: "followUp" })).disposition, "queued");
    await c.waitFor(
      (x) => idle(x) && x.items.some((i) => i.kind === "assistant" && i.text === "Follow-up answered."),
      5000,
      "the follow-up ran",
    );
    assert.equal(c.state.editorText ?? "", "", "nothing bounced back to the composer");

    await c.req("send", { text: "down for good" });
    await c.waitFor((x) => x.state.phase === "working", 2000, "working");
    await c.req("send", { text: "follow up again", mode: "followUp" });
    await c.waitFor(
      (x) => idle(x) && x.items.some((i) => i.kind === "notice" && /^Retry failed/.test(i.text)),
      5000,
      "the retry failed",
    );
    assert.equal(c.state.editorText, "follow up again", "the follow-up waits in the composer");
    h.artifact("retry-recovers");
  } finally {
    await h.stop();
  }
});

test("a command right after /reload waits for the new Pi", async () => {
  // The old Pi needs 500 ms to exit.
  const h = await startHost({ name: "after-reload", scenario: { exitDelayMs: 500 } });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await Promise.all(
      h.atOnce(() => [c.req("send", { text: "/reload" }), c.req("send", { text: "/name Refactor auth" })]),
    );
    await c.waitFor((x) => x.state.sessionName === "Refactor auth", 2000, "/name");
    assert.deepEqual(h.piLives, ["_start", "_exit", "_start"]);
  } finally {
    await h.stop();
  }
});
