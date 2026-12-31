// What an image of a message can be. In a file of its own without Node's modules, since the app imports it too.

/** The types of image that pi takes, and the ending of a file of each. */
export const IMAGE_TYPES: Record<string, string> = {
  "image/png": "png",
  "image/jpeg": "jpg",
  "image/gif": "gif",
  "image/webp": "webp",
};

/** The type of an image as its bytes say, whatever its name is. */
export function sniff(b: Uint8Array): string | null {
  const has = (text: string, at = 0) => [...text].every((c, i) => b[at + i] === c.charCodeAt(0));
  if (has("\x89PNG\r\n\x1a\n")) return "image/png";
  if (has("\xff\xd8\xff")) return "image/jpeg";
  if (has("GIF87a") || has("GIF89a")) return "image/gif";
  if (has("RIFF") && has("WEBP", 8)) return "image/webp";
  return null;
}

/** The limits of a message's images. Pi gets them no larger than MAX_EDGE on their longest edge, in pixels. */
export const IMAGE_LIMITS = { bytes: 5 * 1024 * 1024, count: 20, total: 20 * 1024 * 1024 };
export const MAX_EDGE = 2000;

/** The most bytes of an image in one record, so that an image does not hold up the records behind it. */
export const PIECE_BYTES = 256 * 1024;
