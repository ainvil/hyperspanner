import type { Readable } from "node:stream";

/** More than any of these lines has. */
const MAX_LINE = 4096;

/** Reads the first line of a stream. What follows stays in the stream, which waits until somebody reads on. */
export function firstLine(stream: Readable): Promise<string> {
  return new Promise((resolve, reject) => {
    let got = Buffer.alloc(0);
    const done = () => {
      stream.pause();
      stream.off("data", data).off("close", ended).off("end", ended);
    };
    const data = (piece: Buffer) => {
      got = Buffer.concat([got, piece]);
      const end = got.indexOf("\n");
      const long = (end < 0 ? got.length : end) > MAX_LINE;
      if (end < 0 && !long) return;
      done();
      if (long) return reject(new Error("The first line of the connection is too long."));
      if (end + 1 < got.length) stream.unshift(got.subarray(end + 1));
      resolve(got.toString("utf8", 0, end));
    };
    const ended = () => {
      done();
      reject(new Error("The connection has ended."));
    };
    stream.on("data", data).on("close", ended).on("end", ended);
  });
}
