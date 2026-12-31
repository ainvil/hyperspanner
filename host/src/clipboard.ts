// Image files → ImageContent (base64 + MIME type).
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import {
  closeSync,
  fstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  readSync,
  statSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { extname, join } from "node:path";
import { IMAGE_LIMITS, IMAGE_TYPES, MAX_EDGE, sniff } from "./imagelimits.ts";
import { imageSize } from "./imagesize.ts";
import { IS_MAC } from "./platform.ts";

/** By the ending of a file's name. */
const MIME = new Map(Object.entries(IMAGE_TYPES).map(([type, ending]) => [`.${ending}`, type]));
MIME.set(".jpeg", "image/jpeg");

/** The type of image that a file's name says. */
export function typeOf(path: string): string | undefined {
  return MIME.get(extname(path).toLowerCase());
}

export type ImageContent = { type: "image"; data: string; mimeType: string };

function run(cmd: string, args: string[]): Promise<string | null> {
  return new Promise((resolve) => {
    execFile(cmd, args, { timeout: 20_000 }, (err, stdout) => resolve(err ? null : stdout));
  });
}

/** How to shrink `file` in place to a MAX_EDGE longest edge, in the order to try: `sips` on macOS; ImageMagick elsewhere, when installed. */
function shrinkCommands(file: string): { cmd: string; args: string[] }[] {
  if (IS_MAC) return [{ cmd: "sips", args: ["-Z", String(MAX_EDGE), file] }];
  const args = [file, "-resize", `${MAX_EDGE}x${MAX_EDGE}>`, file];
  return [
    { cmd: "magick", args },
    { cmd: "convert", args },
  ];
}

/**
 * Downscales to a MAX_EDGE longest edge (`sips -Z` on macOS, ImageMagick's
 * `magick` or `convert` elsewhere). Returns the original bytes when smaller,
 * or when no tool can do it.
 */
export async function downscale(path: string, bytes: Buffer, mime: string): Promise<Buffer> {
  const dim = imageSize(bytes);
  if (!dim || Math.max(dim.w, dim.h) <= MAX_EDGE) return bytes;
  const dir = join(tmpdir(), "hyperspanner-images");
  mkdirSync(dir, { recursive: true });
  const tmp = join(dir, `scaled-${Date.now()}-${randomBytes(3).toString("hex")}${extname(path) || ".png"}`);
  try {
    writeFileSync(tmp, bytes);
    let shrunk = false;
    for (const { cmd, args } of shrinkCommands(tmp)) if ((shrunk = (await run(cmd, args)) !== null)) break;
    if (!shrunk) return bytes;
    const out = readFileSync(tmp);
    return out.length && sniff(out) === mime ? out : bytes;
  } catch {
    return bytes;
  } finally {
    try {
      unlinkSync(tmp);
    } catch {}
  }
}

export const MAX_SOURCE_BYTES = 64 * 1024 * 1024;

/**
 * A piece of an image file that the host has saved, and the size of the whole file. The end of its name is its type, as
 * the host has checked it.
 */
export function readPiece(path: string, offset: number, length: number): { data: string; bytes: number; type: string } {
  let file: number;
  try {
    file = openSync(path, "r");
  } catch {
    throw new Error("This image is gone");
  }
  try {
    const piece = Buffer.alloc(length);
    const read = readSync(file, piece, 0, length, offset);
    const type = typeOf(path) ?? "";
    return { data: piece.toString("base64", 0, read), bytes: fstatSync(file).size, type };
  } finally {
    closeSync(file);
  }
}

/** An image file's bytes and MIME type, checked. Throws with a user-facing message. */
export function readImage(p: string): { bytes: Buffer; mime: string } {
  if (/^[a-z]+:\/\//i.test(p)) throw new Error("Image URLs aren't supported: save the image and attach the file");
  const mime = typeOf(p);
  if (!mime) throw new Error(`Unsupported image type: ${p}`);
  let bytes: Buffer;
  try {
    if (statSync(p).size > MAX_SOURCE_BYTES) throw new Error("too big");
    bytes = readFileSync(p);
  } catch {
    throw new Error(`Could not read image (or larger than 64 MiB): ${p}`);
  }
  if (!bytes.length) throw new Error(`Image is empty: ${p}`);
  if (sniff(bytes) !== mime) throw new Error(`Not a valid ${mime.slice(6).toUpperCase()} file: ${p}`);
  return { bytes, mime };
}

/** Reads and checks image files, downscaling large ones first. The caps apply to what is sent. */
export async function loadImages(paths: string[]): Promise<ImageContent[]> {
  if (paths.length > IMAGE_LIMITS.count) throw new Error(`Too many images (at most ${IMAGE_LIMITS.count})`);
  let total = 0;
  const out: ImageContent[] = [];
  for (const p of paths) {
    const { mime, bytes: raw } = readImage(p);
    const bytes = await downscale(p, raw, mime);
    if (bytes.length > IMAGE_LIMITS.bytes) throw new Error(`Image is larger than 5 MiB: ${p}`);
    total += bytes.length;
    if (total > IMAGE_LIMITS.total) throw new Error("Images are larger than 20 MiB in total");
    out.push({ type: "image", data: bytes.toString("base64"), mimeType: mime });
  }
  return out;
}
