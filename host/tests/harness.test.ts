import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { jsonLines, tempDir } from "./harness.ts";

test("the records of a file leave out a last one that is still being written", () => {
  const path = join(tempDir("pich-lines-"), "log.jsonl");
  const records = [{ type: "_start", env: {} }, { type: "prompt", message: 'a "}" b' }, { type: "_exit" }];
  const lines = records.map((r) => JSON.stringify(r));
  // The fake Pi writes the line break after a record, and the host's file of messages has it before.
  for (const text of [lines.map((l) => `${l}\n`).join(""), lines.map((l) => `\n${l}`).join("")])
    for (let n = 0; n <= text.length; n++) {
      const written = text.slice(0, n);
      writeFileSync(path, written);
      const whole = records.filter((_, i) => written.includes(lines[i]!));
      assert.deepEqual(jsonLines(path), whole, JSON.stringify(written));
    }
  writeFileSync(path, '{"type":\n{"type":"_exit"}\n');
  assert.throws(() => jsonLines(path), SyntaxError, "a broken line before the last one");
});
