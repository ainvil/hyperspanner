// Reading Pi's JSONL session files: which files, their lines without
// decoding what isn't needed, and folders as Pi records them.
import { closeSync, openSync, readdirSync, readSync, realpathSync } from "node:fs";
import { join } from "node:path";

const CHUNK = 1 << 20;
const HEAD = 512;
let chunk: Buffer | null = null; // one for every read (eachLine is synchronous), made on the first

/**
 * A JSONL file's lines without decoding all of it: `want` sees each line's first
 * bytes (up to 512) and says whether `take` gets the whole line. A session's tool
 * output and images (most of a Pi session's bytes) are skipped, not decoded. It begins at the
 * byte `from`, and `take` also gets the byte at which the line begins.
 */
export function eachLine(
  path: string,
  want: (head: string) => boolean,
  take: (line: string, at: number) => void,
  from = 0,
): void {
  const fd = openSync(path, "r");
  const buf = (chunk ??= Buffer.allocUnsafe(CHUNK));
  let parts: Buffer[] = [];
  let size = 0;
  let read = from;
  let lineAt = from;
  let keep: boolean | null = null; // null: not decided yet
  const decide = () => {
    if (keep === null) keep = want(Buffer.concat(parts).subarray(0, HEAD).toString("utf8"));
    if (!keep) parts = [];
  };
  try {
    for (let n: number; (n = readSync(fd, buf, 0, CHUNK, read)) > 0; read += n) {
      for (let i = 0; i < n; ) {
        const nl = buf.indexOf(10, i);
        const end = nl === -1 || nl >= n ? n : nl;
        let start = i;
        if (keep === null && end > start) {
          // the head first: most lines stop there
          const to = Math.min(end, start + HEAD - size);
          parts.push(Buffer.from(buf.subarray(start, to)));
          size += to - start;
          start = to;
          if (size >= HEAD) decide();
        }
        if (keep === true && end > start) {
          parts.push(Buffer.from(buf.subarray(start, end)));
          size += end - start;
        }
        if (end === n) break;
        decide();
        if (keep) take(Buffer.concat(parts).toString("utf8"), lineAt);
        parts = [];
        size = 0;
        keep = null;
        i = end + 1;
        lineAt = read + i;
      }
    }
    if (size) {
      decide();
      if (keep) take(Buffer.concat(parts).toString("utf8"), lineAt);
    }
  } finally {
    closeSync(fd);
  }
}

/** The folders in `root` (Pi's per-project session folders); none if it can't be read. */
export function subdirs(root: string): string[] {
  try {
    return readdirSync(root, { withFileTypes: true })
      .filter((e) => e.isDirectory() || e.isSymbolicLink())
      .map((e) => join(root, e.name));
  } catch {
    return [];
  }
}

/** The `.jsonl` files in these folders. */
export function jsonlFiles(dirs: string[]): string[] {
  const out: string[] = [];
  for (const dir of dirs) {
    try {
      for (const n of readdirSync(dir)) if (n.endsWith(".jsonl")) out.push(join(dir, n));
    } catch {}
  }
  return out;
}

/** A folder as Pi records it, resolved (macOS /tmp → /private/tmp); a gone one as given. */
export function realDir(p: string): string {
  try {
    return realpathSync(p);
  } catch {
    return p.replace(/\/+$/, "");
  }
}
