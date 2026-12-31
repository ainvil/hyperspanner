// The composer's images (protocol.md "Attachments"): a pasted or dropped image
// becomes a file of the chat's own under the state dir, so the chat can show it
// before it's sent. Its life: ✕ removes it unless a held or queued message
// lists it, sending keeps it, and every end of a host keeps it, also a kill.

import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { existsSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { test } from "node:test";
import type { ChatClient } from "../src/client.ts";
import { PIECE_BYTES } from "../src/imagelimits.ts";
import { dice, Host, idle, startHost } from "./harness.ts";

const PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
  "base64",
);

const SCENARIO = {
  prompts: [
    {
      match: "^long",
      once: false,
      steps: [
        { assistant: { text: "Running the long build.", tools: [{ name: "bash", args: { command: "make build" } }] } },
        { tool: { name: "bash", until: "abort", every: 100, tick: "compiling unit {n}\n" } },
        { assistant: { text: "unreachable" } },
      ],
    },
  ],
};

const running = (x: any) => x.items.some((i: any) => i.kind === "tool" && i.status === "running");
const answered = (text: string) => (x: any) =>
  idle(x) && x.items.some((i: any) => i.kind === "assistant" && i.text === text && !i.streaming);

test("composer images: copied under the state dir, kept while a message or the chat's composer needs them", async () => {
  const h = await startHost({ name: "attachments", scenario: SCENARIO, speed: 1 });
  const dir = join(h.stateDir, "attachments", h.chat);
  const own = join(h.dir, "shot.png");
  writeFileSync(own, PNG);
  let sent: string;
  let composed: string;
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);

    const { path: dropped, size } = await c.req("attach_image", { path: own });
    assert.equal(dirname(dropped), dir, "a dropped file is copied into the chat's attachments");
    assert.deepEqual(size, { w: 1, h: 1 }, "with its pixel size, for the viewer");
    assert.match(basename(dropped), /shot\.png$/);
    assert.deepEqual(readFileSync(dropped), PNG);
    writeFileSync(join(h.dir, "notes.txt"), "x");
    await assert.rejects(c.req("attach_image", { path: join(h.dir, "notes.txt") }), /Unsupported image type/);
    writeFileSync(join(h.dir, "fake.png"), "not a png");
    await assert.rejects(c.req("attach_image", { path: join(h.dir, "fake.png") }), /Not a valid PNG file/);
    await assert.rejects(c.req("attach_image", { path: join(h.dir, "missing.png") }), /Could not read image/);
    const long = join(h.dir, `${"a".repeat(250)}.png`);
    writeFileSync(long, PNG);
    const { path: longCopy } = await c.req("attach_image", { path: long });
    assert.ok(
      basename(longCopy).length <= 255 && longCopy.endsWith("a.png"),
      `a name too long for the copy is shortened, its extension kept: ${basename(longCopy)}`,
    );

    await c.req("detach_image", { path: dropped });
    assert.ok(!existsSync(dropped), "✕ on its chip removes the copy");
    await c.req("detach_image", { path: own });
    assert.ok(existsSync(own), "a file that isn't an attachment is never removed");

    const { path: held } = await c.req("attach_image", { path: own });
    const { path: steer } = await c.req("attach_image", { path: own });
    await c.req("send", { text: "long build" });
    await c.waitFor(running, 5000, "tool running");
    assert.equal(
      (await c.req("send", { text: "look at this", images: [held], mode: "followUp" })).disposition,
      "queued",
    );
    await c.req("send", { text: "and this", images: [steer], mode: "steer" });
    await c.waitFor(
      (x) => x.state.queue.steering.length === 1 && x.state.queue.followUp.length === 1,
      3000,
      "both lanes",
    );
    await c.req("detach_image", { path: held });
    await c.req("detach_image", { path: steer });
    assert.ok(existsSync(held), "a held follow-up keeps its image");
    assert.ok(existsSync(steer), "a queued steer keeps its image");

    await c.req("queue_edit", { message: c.state.queue.followUpIds[0] });
    assert.deepEqual(c.state.editorImages, [held], "edit puts the attachment back in the composer");
    assert.ok(existsSync(held));
    await c.req("detach_image", { path: held });
    assert.ok(!existsSync(held), "out of the queue, ✕ removes it");
    await c.req("abort");
    await c.waitFor(idle, 5000, "aborted");

    ({ path: sent } = await c.req("attach_image", { path: own }));
    await c.req("send", { text: "what is this", images: [sent] });
    await c.waitFor(answered("ok: what is this"), 10_000, "answered");
    assert.ok(existsSync(sent), "a sent image stays: a queued edit and a model without image input read it later");
    ({ path: composed } = await c.req("attach_image", { path: own }));
    h.artifact("attachments");
  } finally {
    await h.stop();
  }

  const again = await new Host({ name: "attachments-again", scenario: SCENARIO, speed: 1, dir: h.dir }).start();
  try {
    await again.client.waitFor(idle, 10_000);
    assert.ok(existsSync(composed!) && existsSync(sent!), "the chat's next host has them");
    again.artifact("attachments-again");
  } finally {
    await again.stop();
  }
  assert.equal(again.exitCode, 0, "SIGTERM ends the host as a restart's kill does");
  assert.ok(
    existsSync(composed!),
    "a killed host keeps the attachments: a restart that falls back to a kill starts a new host for the composer",
  );
});

/** The image as a client reads it, piece by piece. */
async function read(c: ChatClient, which: object): Promise<{ type: string; image: Buffer; pieces: number }> {
  const parts: Buffer[] = [];
  for (let offset = 0; ; ) {
    const piece = await c.req("read_image", { ...which, offset });
    parts.push(Buffer.from(piece.data, "base64"));
    offset += parts.at(-1)!.length;
    if (offset >= piece.bytes) return { type: piece.type, image: Buffer.concat(parts), pieces: parts.length };
  }
}

test("an image that comes in pieces: any order of cuts and repeats gives the same file, and it reads back in pieces", async () => {
  const h = await startHost({ name: "upload", scenario: SCENARIO, speed: 1 });
  try {
    const c = h.client;
    await c.waitFor(idle, 10_000);
    // What follows the end of a PNG does not make it invalid.
    const big = Buffer.concat([PNG, randomBytes(PIECE_BYTES * 2)]);
    for (let seed = 1; seed <= 20; seed++) {
      const pick = dice(seed);
      const image = `image-${seed}.png`;
      const step = 1 + pick(PIECE_BYTES);
      let offset = 0;
      let done: { path: string; size: unknown } | null = null;
      while (!done) {
        // A client that connects again begins anew, or sends a piece again.
        if (!pick(5)) offset = pick(2) ? 0 : Math.max(0, offset - step);
        const data = big.subarray(offset, offset + step).toString("base64");
        const answer = await c.req("upload_image", { image, bytes: big.length, offset, data });
        if (answer.path) done = answer;
        offset = answer.received;
      }
      assert.deepEqual(readFileSync(done.path), big, `seed ${seed}`);
      assert.deepEqual(done.size, { w: 1, h: 1 });
      const again = await c.req("upload_image", { image, bytes: big.length, offset: 0, data: "" });
      assert.equal(again.path, done.path, "a finished one is not sent again");
      rmSync(done.path);
    }

    const upload = (args: object) => c.req("upload_image", { bytes: PNG.length, offset: 0, data: "", ...args });
    await assert.rejects(upload({ image: "../x.png" }), /needs `image`/);
    await assert.rejects(upload({ image: "x.svg" }), /needs `image`/);
    await assert.rejects(upload({ image: "x.png", bytes: 65 * 1024 * 1024 }), /larger than 64 MiB/);
    const over = Buffer.alloc(PIECE_BYTES + 1).toString("base64");
    await assert.rejects(upload({ image: "x.png", bytes: big.length, data: over }), /at most 256 KiB/);
    await assert.rejects(upload({ image: "x.jpg", data: PNG.toString("base64") }), /Not a valid JPEG/);
    assert.deepEqual(readdirSync(join(h.stateDir, "attachments", h.chat)), [], "nothing is left of a bad one");

    const own = join(h.dir, "big.png");
    writeFileSync(own, big);
    await c.req("send", { text: "look", images: [own, own] });
    await c.waitFor(answered("ok: look"), 10_000, "answered");
    const item = c.items.find((i) => i.kind === "user")!.id;
    assert.deepEqual(await read(c, { item, index: 1 }), { type: "image/png", image: big, pieces: 3 });
    const { path } = await c.req("attach_image", { path: own });
    assert.deepEqual((await read(c, { attachment: basename(path) })).image, big);
    for (const which of [{ item, index: 2 }, { item: "x", index: 0 }, { item, index: "constructor" }, {}])
      await assert.rejects(c.req("read_image", which), /No such image/);
    for (const attachment of [own, "../../chats", "..", ""])
      await assert.rejects(c.req("read_image", { attachment }), /No such attachment/);
    await assert.rejects(c.req("read_image", { attachment: "missing.png" }), /This image is gone/);
  } finally {
    await h.stop();
  }
});
