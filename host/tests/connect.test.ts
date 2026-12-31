// Who gets into a chat's socket, and what a client gets there (protocol.md "Transport", "Versions").

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, statSync } from "node:fs";
import { connect, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { readRegistry } from "../src/registry.ts";
import { Host, idle, ROOT, sleep, startHost } from "./harness.ts";

/** A bare connection to the host's socket. */
async function rawClient(
  path: string,
  opts = {},
): Promise<{ socket: Socket; received: () => string; ended: Promise<unknown> }> {
  const socket = connect({ path, ...opts });
  let received = "";
  socket.on("data", (d) => (received += d));
  socket.on("error", () => {});
  const ended = new Promise((r) => socket.once("close", r).once("end", r));
  await new Promise((r) => socket.once("connect", r));
  return { socket, received: () => received, ended };
}
const within = (ms: number, what: string, p: Promise<unknown>) =>
  Promise.race([p, sleep(ms).then(() => Promise.reject(new Error(`timed out: ${what}`)))]);

const last = (c: ChatClient) => c.items.filter((i) => i.kind === "assistant").at(-1);

test("a second client that connects during a run gets the complete timeline, and then the same stream", async () => {
  const h = await startHost({ name: "second-client", scenario: "long-markdown.json", speed: 1 });
  try {
    const a = h.client;
    await a.waitFor(idle, 10_000);
    await a.req("send", { text: "Write the long report" });
    await a.waitFor((x) => last(x)?.streaming && last(x).text.length > 500, 10_000, "the answer streams");
    const [b, c] = [await h.connect(), await h.connect({ deltas: true })];
    for (const late of [b, c]) {
      assert.equal(late.state.phase, "working");
      assert.deepEqual(
        late.items.map((i) => i.id),
        a.items.map((i) => i.id),
        "every item so far",
      );
      assert.ok(last(late).text.length > 500, "with the answer so far");
    }
    for (const x of [a, b, c]) await x.waitFor(idle, 30_000, "the end of the run");
    assert.match(last(a).text, /That's all\.$/);
    for (const late of [b, c]) assert.deepEqual(late.items, a.items);
    h.artifact("second-client");
  } finally {
    await h.stop();
  }
});

test("only this user reaches a chat: the socket's folder has mode 0700, the registry's entry 0600", async () => {
  const h = await startHost({ name: "modes" });
  try {
    const { socket } = h.registry!;
    assert.equal(socket, join(h.stateDir, "sockets", `c-test.${h.proc.pid}.sock`));
    assert.equal(statSync(dirname(socket!)).mode & 0o777, 0o700);
    assert.equal(statSync(join(h.stateDir, "chats", "c-test.json")).mode & 0o777, 0o600);
    await h.stop();
    assert.equal(existsSync(socket!), false, "the socket goes with its host");
  } finally {
    await h.stop();
  }
});

test("a connection that doesn't start with a hello is closed and gets nothing; one of another protocol version is told so", async () => {
  const h = await startHost({ name: "hello" });
  try {
    await h.client.waitFor(idle, 10_000);
    const path = h.registry!.socket!;
    for (const first of ["GET / HTTP/1.1\r\n\r\n", '{"t":"req","id":"1","op":"send","text":"hi"}\n']) {
      const { socket, received, ended } = await rawClient(path);
      socket.write(first);
      await within(3000, `closed after ${first}`, ended);
      assert.equal(received(), "");
    }
    const silent = await rawClient(path);
    await within(8000, "a silent client is closed", silent.ended);
    assert.equal(silent.received(), "");

    for (const v of [0, 2, undefined]) {
      const other = await rawClient(path);
      // The request behind the hello isn't run either.
      other.socket.write(`${JSON.stringify({ t: "hello", v })}\n{"t":"req","id":"1","op":"send","text":"hi"}\n`);
      await within(3000, `version ${v} is closed`, other.ended);
      assert.deepEqual(JSON.parse(other.received()), {
        t: "refused",
        v: 1,
        reason: `This client speaks version ${v} of the chat's protocol, and the chat's host speaks version 1.`,
      });
    }
    assert.equal(h.client.items.length, 0);
    assert.deepEqual(
      h.piCommands().filter((x) => x.type === "prompt"),
      [],
    );
  } finally {
    await h.stop();
  }
});

test("shutdown ends the host even when a client never closes its side", async () => {
  const h = await startHost({ name: "shutdown-half-open", speed: 4 });
  try {
    await h.client.waitFor(idle, 10_000);
    const stuck = await rawClient(h.registry!.socket!, { allowHalfOpen: true });
    stuck.socket.write('{"t":"hello","v":1}\n');
    while (!stuck.received().includes('"snapshot"')) await sleep(20);
    await h.client.req("shutdown");
    assert.equal(await Promise.race([h.exited, sleep(5000).then(() => "timeout")]), 0);
    assert.deepEqual([h.registry!.pid, h.registry!.socket], [null, null]);
    stuck.socket.destroy();
  } finally {
    await h.stop();
  }
});

test("the registry has the chat's title and phase, for a list of chats that doesn't connect to each", async () => {
  const h = await startHost({
    name: "registry-title",
    scenario: {
      extensionCommands: { title: [{ ui: { method: "setTitle", title: "\u001b[1mpi - ext title\u001b[0m" } }] },
      prompts: [{ match: "auth", steps: [{ wait: 1500 }, { assistant: { text: "Done." } }] }],
    },
    speed: 1,
  });
  const shows = async (phase: string, title: string) => {
    const t0 = Date.now();
    while (h.registry!.phase !== phase || h.registry!.title !== title) {
      if (Date.now() - t0 > 5000) assert.fail(`not ${phase}, ${title}: ${JSON.stringify(h.registry)}`);
      await sleep(20);
    }
  };
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    await shows("idle", "Pi");
    await c.req("send", {
      text: `Refactor the auth module\nso that tokens refresh before they expire, and add tests for it`,
    });
    const first = "Refactor the auth module so that tokens refresh before they…";
    await shows("working", first);
    await shows("idle", first);
    await c.req("send", { text: "/title" });
    await shows("idle", "pi - ext title");
    await c.req("set_name", { name: "Auth\u0007work" });
    await shows("idle", "Auth work");
  } finally {
    await h.stop();
  }
});

test("a chat whose session can't be opened keeps its title in the registry", async () => {
  const h = await startHost({ name: "registry-title-kept" });
  await h.client.waitFor(idle, 10_000);
  await h.client.req("send", { text: "hello" });
  await h.client.waitFor((x) => idle(x) && x.items.length === 2, 5000, "answered");
  await h.client.req("set_name", { name: "Auth work" });
  const { stateDir } = h;
  for (const t0 = Date.now(); h.registry!.title !== "Auth work"; await sleep(20))
    if (Date.now() - t0 > 5000) assert.fail("the title never came into the registry");
  await h.stop();
  const again = await new Host({ name: "registry-title-kept", dir: h.dir, pi: "/no/such/pi" }).start();
  try {
    await again.client.waitFor((x) => x.state.phase === "error" || x.state.phase === "exited", 10_000);
    await sleep(200);
    assert.equal(readRegistry(stateDir, "c-test")?.title, "Auth work");
  } finally {
    await again.stop();
  }
});

test("a state folder whose path is too long for a socket is refused with the reason", () => {
  const dir = join(tmpdir(), "x".repeat(100));
  const r = spawnSync(process.execPath, [join(ROOT, "src", "main.ts"), "serve", "--chat", "c", "--state-dir", dir], {
    encoding: "utf8",
  });
  assert.equal(r.status, 2);
  assert.match(r.stderr, /the socket's path has \d+ bytes, and at most 103 work/);
  assert.equal(existsSync(dir), false, "nothing written");
});
