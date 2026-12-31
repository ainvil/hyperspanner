// The composer's images (protocol.md "Attachments"): an attached image is a file of the chat's own, so that it stays
// as it was when the person attached it. They live with the chat, not one host.

import { randomBytes } from "node:crypto";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, extname, join, resolve } from "node:path";
import { readImage } from "./clipboard.ts";
import { type ImageFile, imageSize } from "./imagesize.ts";

// A copy's name is `<ms>-<hex>-<name>`: room for the prefix under the usual 255-byte limit.
const MAX_NAME_BYTES = 200;

function shortened(name: string): string {
  const ext = extname(name);
  const stem = [...name.slice(0, name.length - ext.length)];
  while (stem.length && Buffer.byteLength(stem.join("") + ext) > MAX_NAME_BYTES) stem.pop();
  return stem.join("") + ext;
}

export class Attachments {
  readonly dir: string;

  constructor(dir: string) {
    this.dir = resolve(dir);
  }

  private newPath(name: string): string {
    mkdirSync(this.dir, { recursive: true, mode: 0o700 });
    return join(this.dir, `${Date.now()}-${randomBytes(3).toString("hex")}-${shortened(name)}`);
  }

  /** A copy of an image file. Throws with a user-facing message. */
  fromFile(path: string): ImageFile {
    const { bytes } = readImage(path);
    const out = this.newPath(basename(path));
    writeFileSync(out, bytes, { mode: 0o600 });
    return { path: out, size: imageSize(bytes) };
  }

  /** Removes one. Any other path (the person's own file) is left alone. */
  remove(path: string): void {
    if (dirname(resolve(path)) === this.dir) rmSync(path, { force: true });
  }
}
