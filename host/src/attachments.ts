// The composer's images (protocol.md "Attachments"): an attached image is a file of the chat's own, so that it stays
// as it was when the person attached it. They live with the chat, not one host.

import { randomBytes } from "node:crypto";
import { appendFileSync, mkdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { basename, dirname, extname, join, resolve } from "node:path";
import { MAX_SOURCE_BYTES, readImage, typeOf } from "./clipboard.ts";
import { PIECE_BYTES } from "./imagelimits.ts";
import { type ImageFile, imageSize } from "./imagesize.ts";

// A copy's name is `<ms>-<hex>-<name>`: room for the prefix under the usual 255-byte limit.
const MAX_NAME_BYTES = 200;

/** The name that a client gives an image that it uploads. It ends in the image's type. */
const UPLOAD_NAME = /^[\w-]{1,64}\.[a-z]+$/;

export type Piece = { image: string; bytes: number; offset: number; data: string };
/** `received`: how many bytes the host has, which is where the next piece begins. The rest comes with the last piece. */
export type Uploaded = { received: number } & Partial<ImageFile>;

function sizeOf(path: string): number {
  return statSync(path, { throwIfNoEntry: false })?.size ?? 0;
}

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

  /**
   * Takes the next piece of an image. A client that does not know what the host has can send any piece: one that does
   * not begin where the last one ended is not used, and the answer says where to go on.
   */
  upload({ image, bytes, offset, data }: Piece): Uploaded {
    if (!UPLOAD_NAME.test(image) || !typeOf(image))
      throw new Error("upload_image needs `image`: a name that ends in png, jpg, gif or webp");
    if (!Number.isInteger(bytes) || bytes < 1) throw new Error("upload_image needs `bytes`: the size of the image");
    if (bytes > MAX_SOURCE_BYTES) throw new Error("This image is larger than 64 MiB");
    const path = join(this.dir, image);
    if (sizeOf(path)) return { received: bytes, path, size: imageSize(readFileSync(path)) };
    const piece = Buffer.from(data, "base64");
    if (piece.length > PIECE_BYTES) throw new Error("A piece of an image has at most 256 KiB");
    const part = join(this.dir, `part-${image}`); // it keeps the ending, which says what the bytes have to be
    let received = sizeOf(part);
    if (offset === received && received + piece.length <= bytes) {
      mkdirSync(this.dir, { recursive: true, mode: 0o700 });
      appendFileSync(part, piece, { mode: 0o600 });
      received += piece.length;
    }
    if (received < bytes) return { received };
    try {
      const size = imageSize(readImage(part).bytes);
      renameSync(part, path);
      return { received, path, size };
    } catch (e) {
      rmSync(part, { force: true });
      throw e;
    }
  }

  /** The path of an attachment, by its file's name. */
  named(name: string): string {
    if (!name || basename(name) !== name || name.startsWith(".")) throw new Error("No such attachment");
    return join(this.dir, name);
  }

  /** Removes one. Any other path (the person's own file) is left alone. */
  remove(path: string): void {
    if (dirname(resolve(path)) === this.dir) rmSync(path, { force: true });
  }
}
