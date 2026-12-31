// One live host per session: a session whose lock another live process holds, or that
// the host can't lock, is not opened. The chat opens it with `resume`, once the other process has let go of it.

import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { chmodSync, mkdirSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { lockPath, pidAlive, readLock } from "../src/registry.ts";
import { FAKE_PI, Host, idle, sleep, startHost, startTerminalPi, tempDir } from "./harness.ts";

const answered = (text: string) => (x: any) =>
  idle(x) && x.items.some((i: any) => i.kind === "assistant" && i.text === `ok: ${text}`);

/** A session without messages, in a new folder. */
function emptySession(folder: string): string {
  mkdirSync(folder);
  const file = join(folder, "chat.jsonl");
  writeFileSync(
    file,
    JSON.stringify({
      type: "session",
      version: 3,
      id: "s",
      timestamp: new Date().toISOString(),
      cwd: dirname(folder),
    }) + "\n",
  );
  return file;
}

/** Of two chats that went for one session at the same moment: the one that opened it, and the one that was refused. */
function openedAndRefused(hosts: Host[]): [Host, Host] {
  const phases = hosts.map((h) => h.client.state.phase);
  assert.deepEqual([...phases].sort(), ["conflict", "idle"], "one chat opened the session, the other one was refused");
  return phases[0] === "idle" ? [hosts[0]!, hosts[1]!] : [hosts[1]!, hosts[0]!];
}

test("conflict: a second chat on a session is refused, and opens it once the first chat has closed", async () => {
  const a = await startHost({ name: "cf-a", chat: "c-a", speed: 4 });
  let b: Host | null = null;
  try {
    await a.client.waitFor(idle, 10_000);
    await a.client.req("send", { text: "from chat A" });
    await a.client.waitFor(answered("from chat A"), 5000);
    const file = a.client.state.sessionFile;

    b = await new Host({ name: "cf-b", dir: a.dir, chat: "c-b", session: file, speed: 4 }).start();
    const c = b.client;
    await c.waitFor((x) => x.state.phase === "conflict", 10_000, "conflict");
    assert.deepEqual(c.state.conflict, { chat: "c-a", terminal: null, pid: a.proc.pid });
    assert.equal(c.state.sessionFile, file);
    assert.equal(readLock(file)!.chat, "c-a", "chat A keeps the session");
    await assert.rejects(
      c.req("send", { text: "from chat B" }),
      new RegExp(
        `open in another chat \\(c-a, pid ${a.proc.pid}\\)\\. Close it there, then use /reload to check again\\.`,
      ),
    );
    await c.req("resume"); // still held: resume re-checks and stays in conflict
    assert.equal(c.state.phase, "conflict");
    assert.equal(
      c.items.filter((i) => i.kind === "notice" && /open in another chat/.test(i.text)).length,
      1,
      "one notice, not one per retry",
    );

    await a.client.req("shutdown").catch(() => {}); // the host may end before its answer is out
    await a.exited;
    await c.req("send", { text: "/reload" });
    await c.waitFor(
      (x) => idle(x) && x.items.some((i) => i.text === "ok: from chat A"),
      10_000,
      "chat B has the session's history",
    );
    assert.equal(c.state.conflict, null);
    assert.equal(readLock(file)!.chat, "c-b");
    await c.req("send", { text: "from chat B" });
    await c.waitFor(answered("from chat B"), 5000);
    b.artifact("conflict-chat");
  } finally {
    await b?.stop();
    await a.stop();
  }
});

test("conflict: an extension's command that moves Pi to another chat's session stops Pi, and the chat is refused", async () => {
  const a = await startHost({ name: "cf-ext-a", chat: "c-a", speed: 4 });
  let b: Host | null = null;
  try {
    await a.client.waitFor(idle, 10_000);
    await a.client.req("send", { text: "from chat A" });
    await a.client.waitFor(answered("from chat A"), 5000);
    const file = a.client.state.sessionFile;

    b = await new Host({
      name: "cf-ext-b",
      dir: a.dir,
      chat: "c-b",
      speed: 4,
      scenario: { extensionCommands: { goto: [{ switchSession: "{args}" }] } },
    }).start();
    const c = b.client;
    await c.waitFor(idle, 10_000);
    await c.req("send", { text: "from chat B" });
    await c.waitFor(answered("from chat B"), 5000);
    const own = c.state.sessionFile;
    await c.req("send", { text: `/goto ${file}` });
    await c.waitFor((x) => x.state.phase === "conflict", 10_000, "conflict");
    assert.deepEqual(c.state.conflict, { chat: "c-a", terminal: null, pid: a.proc.pid });
    assert.equal(c.state.sessionFile, file);
    assert.deepEqual(
      c.items.map((i) => [i.kind, i.text]),
      [
        [
          "notice",
          `This session is open in another chat (c-a, pid ${a.proc.pid}). Close it there, then use /reload to check again.`,
        ],
      ],
      "neither session's messages",
    );
    assert.equal(readLock(file)!.chat, "c-a", "chat A keeps the session");
    assert.ok(!readLock(own), "chat B let go of its own session");
    await a.client.req("send", { text: "chat A goes on" });
    await a.client.waitFor(answered("chat A goes on"), 5000);
  } finally {
    await b?.stop();
    await a.stop();
  }
});

test("conflict: a lock naming the holder's terminal is refused with it; Pi opens the session once the holder lets go", async () => {
  const dir = realpathSync(tempDir("pich-cf-lock-"));
  const session = join(dir, "sessions", "chat.jsonl");
  mkdirSync(join(dir, "sessions"), { recursive: true });
  // Another live chat (this test process) holds the lock, from terminal t9. The host of herdr-chat writes the same file.
  writeFileSync(
    `${session}.herdr-chat.lock`,
    JSON.stringify({ pid: process.pid, chat: "c-other", terminal: "t9", startedAt: 1 }),
  );
  const h = await startHost({ name: "cf-lock", dir, speed: 4, session });
  try {
    const c = h.client;
    await c.waitFor((x) => x.state.phase === "conflict", 10_000, "conflict");
    assert.deepEqual(c.state.conflict, { chat: "c-other", terminal: "t9", pid: process.pid });
    assert.equal(h.piCommands().length, 0, "Pi never started");
    await assert.rejects(
      c.req("send", { text: "hi" }),
      new RegExp(`open in another chat \\(c-other, terminal t9, pid ${process.pid}\\)`),
    );
    rmSync(lockPath(session)); // the other chat closed
    await c.req("resume");
    await c.waitFor(idle, 10_000);
    assert.equal(c.state.conflict, null);
    assert.equal(readLock(session)!.chat, "c-test", "the host holds it now");
    await c.req("send", { text: "after the holder left" });
    await c.waitFor(answered("after the holder left"), 5000);
    h.artifact("conflict-lock-released");
  } finally {
    await h.stop();
  }
});

test("conflict: Pi in a terminal has the session open: the chat says so and doesn't open it; once Pi has quit, resume opens it with Pi's messages", async () => {
  const dir = realpathSync(tempDir("pich-cf-terminal-"));
  const session = join(dir, "sessions", "chat.jsonl");
  const tui = await startTerminalPi({ dir, cwd: dir }, [FAKE_PI, "--session", session]);
  await tui.prompt("first in the TUI");
  const h = await startHost({ name: "cf-terminal", dir, speed: 4, session });
  try {
    const c = h.client;
    await c.waitFor((x) => x.state.phase === "conflict", 10_000, "conflict");
    assert.deepEqual(c.state.conflict, { chat: null, terminal: null, pid: tui.pi.pid });
    await assert.rejects(
      c.req("send", { text: "hi" }),
      new RegExp(`open in Pi outside a chat \\(pid ${tui.pi.pid}\\)\\. Close it there`),
    );
    await tui.prompt("second in the TUI");
    await tui.quit();
    await c.req("resume");
    await c.waitFor(idle, 10_000);
    assert.deepEqual(
      h.items("user").map((i) => i.text),
      ["first in the TUI", "second in the TUI"],
    );
    assert.equal(readLock(session)!.chat, "c-test");
    h.artifact("conflict-terminal");
  } finally {
    await h.stop();
  }
});

test("conflict: Pi in a terminal opens a session that a chat has, and stays: the chat keeps the lock, and Pi takes it with its next message once the chat has closed", async () => {
  const h = await startHost({ name: "cf-terminal-second", speed: 4 });
  try {
    await h.client.waitFor(idle, 10_000);
    await h.client.req("send", { text: "from the chat" });
    await h.client.waitFor(answered("from the chat"), 5000);
    const file = h.client.state.sessionFile;
    const tui = await startTerminalPi(h, [FAKE_PI, "--session", file]);
    await tui.prompt("beside the chat");
    assert.equal(readLock(file)!.pid, h.proc.pid);
    await h.stop();
    await tui.prompt("without the chat");
    assert.equal(readLock(file)!.pid, tui.pi.pid);
    await tui.quit();
    assert.equal(readLock(file), null);
  } finally {
    await h.stop();
  }
});

test("conflict: a lock that doesn't name a chat is held outside any chat; the session opens once its holder is gone", async () => {
  const dir = realpathSync(tempDir("pich-cf-outside-"));
  const session = join(dir, "sessions", "chat.jsonl");
  mkdirSync(join(dir, "sessions"), { recursive: true });
  const holder = spawn("sleep", ["60"]);
  writeFileSync(lockPath(session), JSON.stringify({ pid: holder.pid, startedAt: 1 }));
  const h = await startHost({ name: "cf-outside", dir, speed: 4, session });
  try {
    const c = h.client;
    await c.waitFor((x) => x.state.phase === "conflict", 10_000, "conflict");
    assert.deepEqual(c.state.conflict, { chat: null, terminal: null, pid: holder.pid });
    const closeThere = new RegExp(
      `open in Pi outside a chat \\(pid ${holder.pid}\\)\\. Close it there, then use /reload to check again\\.`,
    );
    await assert.rejects(c.req("send", { text: "hi" }), closeThere);
    assert.equal(h.piCommands().length, 0, "Pi never started");
    holder.kill("SIGKILL");
    await once(holder, "exit");
    await c.req("resume");
    await c.waitFor(idle, 10_000, "the session opens");
    assert.equal(c.state.conflict, null);
    h.artifact("conflict-outside");
  } finally {
    holder.kill("SIGKILL");
    await h.stop();
  }
});

test("conflict: two chats' hosts start on one session at the same moment, as after a restart of the server: one opens it, the other is refused", async () => {
  const first = await startHost({ name: "cf-race", chat: "c-a", speed: 4 });
  await first.client.waitFor(idle, 10_000);
  await first.client.req("send", { text: "before the restart" });
  await first.client.waitFor(answered("before the restart"), 5000);
  const file = first.client.state.sessionFile;
  let hosts = [first];
  try {
    for (const delay of [0, 100, 300]) {
      for (const h of hosts) h.proc.kill("SIGKILL"); // the server goes down: the session's lock stays
      await Promise.all(hosts.map((h) => h.exited));
      assert.ok(readLock(file), "the lock of a host that is gone");
      const before = first.piCommands().length;
      hosts = ["c-a", "c-b"].map(
        (chat) => new Host({ name: "cf-race", dir: first.dir, chat, session: file, speed: 4 }),
      );
      hosts[0]!.spawn();
      await sleep(delay);
      hosts[1]!.spawn();
      for (const h of hosts) {
        await h.registered();
        h.client = await h.connect();
        await h.client.waitFor((x) => idle(x) || x.state.phase === "conflict", 10_000);
      }
      const [winner, refused] = openedAndRefused(hosts);
      assert.deepEqual(refused.client.state.conflict, { chat: winner.chat, terminal: null, pid: winner.proc.pid });
      assert.equal(readLock(file)!.pid, winner.proc.pid);
      const started = first
        .piCommands()
        .slice(before)
        .filter((x) => x.type === "_start");
      assert.deepEqual(
        started.map((x) => x.ppid),
        [winner.proc.pid],
        `one Pi, the second host ${delay} ms after the first`,
      );
      await winner.client.waitFor(answered("before the restart"), 5000);
      winner.artifact(`conflict-start-race-${delay}`, { refused: refused.client.state });
    }
  } finally {
    for (const h of hosts) await h.stop();
  }
});

test("conflict: a session that the host can't lock isn't opened", {
  skip: process.getuid!() === 0 && "root can write in a read-only folder",
}, async () => {
  const dir = realpathSync(tempDir("pich-cf-nolock-"));
  const folder = join(dir, "read-only");
  const session = emptySession(folder);
  chmodSync(folder, 0o555);
  const h = await startHost({ name: "cf-nolock", dir, session, speed: 4 });
  try {
    await h.client.waitFor((x) => x.state.phase === "error", 10_000, "the error");
    assert.match(h.client.state.error, /the chat can't lock it: EACCES/);
    assert.deepEqual(h.piLives, [], "Pi never started");
    chmodSync(folder, 0o755);
    await h.client.req("resume");
    await h.client.waitFor(idle, 10_000);
    assert.equal(readLock(session)!.pid, h.proc.pid);
    h.artifact("conflict-no-lock");
  } finally {
    chmodSync(folder, 0o755);
    await h.stop();
  }
});

test("conflict: Pi itself opens a session that another chat has (a `--session` in the user's Pi arguments): it is stopped, and the chat is refused", async () => {
  const a = await startHost({ name: "cf-own-a", chat: "c-a", speed: 4 });
  let b: Host | null = null;
  try {
    await a.client.waitFor(idle, 10_000);
    await a.client.req("send", { text: "hi" });
    await a.client.waitFor(answered("hi"), 5000);
    const file = a.client.state.sessionFile;
    b = await startHost({ name: "cf-own-b", dir: a.dir, chat: "c-b", piArgs: ["--session", file], speed: 4 });
    await b.client.waitFor((x) => x.state.phase === "conflict", 10_000, "conflict");
    assert.equal(b.client.state.sessionFile, file);
    assert.deepEqual(b.client.state.conflict, { chat: "c-a", terminal: null, pid: a.proc.pid });
    assert.equal(readLock(file)!.chat, "c-a", "chat A keeps the session");
    const [pi] = a.piCommands().filter((x) => x.type === "_start" && x.ppid === b!.proc.pid);
    assert.equal(pidAlive(pi.pid), false, "B's Pi is gone");
    await a.stop();
    await b.client.req("resume");
    await b.client.waitFor(answered("hi"), 10_000, "chat B has the session's history");
    assert.equal(readLock(file)!.chat, "c-b");
    b.artifact("conflict-pi-opens-it");
  } finally {
    await b?.stop();
    await a.stop();
  }
});

test("conflict: the chat restarts Pi while the host is still ending one that opened another process's session: the new Pi stays, and the chat holds its session's lock", async () => {
  const dir = realpathSync(tempDir("pich-cf-restart-"));
  const session = emptySession(join(dir, "sessions"));
  const holder = spawn("sleep", ["60"]);
  writeFileSync(lockPath(session), JSON.stringify({ pid: holder.pid, startedAt: 1 }));
  // It takes the host two seconds to end this Pi, because something that ignores SIGTERM is left of it.
  const pi = join(dir, "slow-pi");
  writeFileSync(pi, `#!/bin/sh\n"${FAKE_PI}" "$@"\ntrap "" TERM\nsleep 3\n`, { mode: 0o755 });
  const h = await startHost({ name: "cf-restart", dir, pi, piArgs: ["--session", session], speed: 4 });
  try {
    const pis = () => h.piCommands().filter((x) => x.type === "_start");
    while (!h.piCommands().some((x) => x.type === "get_state")) await sleep(20);
    const [first] = pis();
    await sleep(200); // the host has the answer, with the session, and is ending Pi
    holder.kill("SIGKILL");
    await once(holder, "exit");
    await h.client.req("resume");
    while (pidAlive(first.ppid)) await sleep(20);
    await sleep(200); // the host knows that the first one has ended
    assert.equal(h.client.state.phase, "idle");
    assert.equal(h.client.state.sessionFile, session);
    assert.equal(pis().length, 2);
    assert.equal(readLock(session)?.pid, h.proc.pid);
    h.artifact("conflict-restart");
  } finally {
    holder.kill("SIGKILL");
    await h.stop();
  }
});
