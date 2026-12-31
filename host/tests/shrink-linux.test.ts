// Image shrinking with ImageMagick, through the real host on any OS: HYPERSPANNER_PLATFORM=linux, and a stand-in for
// ImageMagick on a PATH that holds only it and node.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { crc32, deflateSync } from "node:zlib";
import { idle, startHost, tempDir } from "./harness.ts";

/** A w×h grayscale PNG, no dependencies. */
function makePng(w: number, h: number): Buffer {
  const chunk = (type: string, data: Buffer) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(td) >>> 0);
    return Buffer.concat([len, td, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  const rows = Buffer.alloc((w + 1) * h);
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) rows[y * (w + 1) + 1 + x] = (x * 7 + y * 3) & 0xff;
  return Buffer.concat([
    Buffer.from("89504e470d0a1a0a", "hex"),
    chunk("IHDR", ihdr),
    chunk("IDAT", deflateSync(rows)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}
const pngSize = (b: Buffer) => ({ w: b.readUInt32BE(16), h: b.readUInt32BE(20) });

/** A folder for PATH with `node` in it (fake-pi starts with `#!/usr/bin/env node`) and nothing else yet. */
function binDir(): string {
  const dir = tempDir("pich-bin-");
  symlinkSync(process.execPath, join(dir, "node"));
  return dir;
}

const linuxHost = (name: string, env: Record<string, string>) =>
  startHost({ name, env: { HYPERSPANNER_PLATFORM: "linux", ...env } });

const sentImage = async (h: Awaited<ReturnType<typeof startHost>>, file: string): Promise<Buffer> => {
  const c = h.client;
  const n = h.piCommands().filter((x) => x.type === "prompt").length;
  await c.req("send", { text: "look", images: [file] });
  await h.waitPi("prompt", n + 1);
  await c.waitFor(idle, 10_000);
  return Buffer.from(
    h
      .piCommands()
      .filter((x) => x.type === "prompt")
      .at(-1).images[0].data,
    "base64",
  );
};

test("Linux shrink: ImageMagick's magick, else convert; when both fail or write a bad file, the original is sent", async () => {
  const bin = binDir();
  const h = await linuxHost("shrink-linux", { PATH: bin });
  try {
    await h.client.waitFor(idle, 10_000);
    const wide = join(h.dir, "wide.png");
    writeFileSync(wide, makePng(3000, 40));
    // A stand-in that writes `out` over its last argument (the file to shrink), or exits 1.
    const tool = (name: string, out: Buffer | string | null) => {
      if (out !== null) writeFileSync(join(bin, `${name}.out`), out);
      writeFileSync(
        join(bin, name),
        out === null
          ? "#!/bin/sh\nexit 1\n"
          : `#!/bin/sh\nfor f; do :; done\n/bin/cat '${join(bin, `${name}.out`)}' > "$f"\n`,
        { mode: 0o755 },
      );
    };

    assert.deepEqual(pngSize(await sentImage(h, wide)), { w: 3000, h: 40 }, "no ImageMagick: the original");
    tool("magick", null);
    tool("convert", makePng(2000, 27));
    assert.deepEqual(pngSize(await sentImage(h, wide)), { w: 2000, h: 27 }, "magick fails: convert's");
    tool("convert", null);
    assert.deepEqual(pngSize(await sentImage(h, wide)), { w: 3000, h: 40 }, "both fail: the original");
    tool("magick", "garbage");
    assert.deepEqual(
      pngSize(await sentImage(h, wide)),
      { w: 3000, h: 40 },
      "magick writes something that isn't a PNG: the original",
    );
    tool("magick", "");
    assert.deepEqual(
      pngSize(await sentImage(h, wide)),
      { w: 3000, h: 40 },
      "magick writes an empty file: the original",
    );
    h.artifact("shrink-linux");
  } finally {
    await h.stop();
  }
});

const magick = spawnSync("sh", ["-c", "command -v magick"], { encoding: "utf8" }).stdout.trim();

test("Linux shrink with the real ImageMagick: 2000 px on the long edge, aspect kept", {
  skip: magick ? false : "magick isn't installed here",
}, async () => {
  const bin = binDir();
  symlinkSync(magick, join(bin, "magick"));
  const h = await linuxHost("shrink-imagemagick", { PATH: bin });
  try {
    await h.client.waitFor(idle, 10_000);
    const wide = join(h.dir, "wide.png");
    writeFileSync(wide, makePng(3000, 40));
    const { w, h: ht } = pngSize(await sentImage(h, wide));
    assert.ok(w === 2000 && (ht === 26 || ht === 27), `${w}×${ht}`);
  } finally {
    await h.stop();
  }
});
