// The colours of a bash tool's output (src/ansi.ts): which escapes stay, and how a cut output keeps its colours.
import assert from "node:assert/strict";
import { test } from "node:test";
import { keepSgr, type Span, sgrTail, stripAnsi, toSpans } from "../src/ansi.ts";

/** Each character with its style, however the text is split into spans. */
const styled = (text: string): string[] =>
  toSpans(text).flatMap(({ text: t, ...style }: Span) => t.split("").map((c) => c + JSON.stringify(style)));

/** Pseudo-random numbers below `n`, the same on every run. */
function random(seed: number): (n: number) => number {
  let s = seed;
  return (n) => {
    s = (Math.imul(s, 1103515245) + 12345) >>> 0;
    return (s >>> 8) % n;
  };
}

const CODES = [
  ...["", "0", "1", "2", "3", "4", "7", "22", "23", "24", "27", "39", "49", "31", "44", "92", "103", "1;31;42"],
  ...["38;5;4", "38;5;12", "38;5;200", "48;5;240", "38;2;1;20;255", "48;2;0;0;0"],
];

test("keepSgr keeps the colours and drops every other escape", () => {
  const text = "\x1b]0;title\x07\x1b[2K\x1b[31mred\x1b[0m\r\n\x1b[1Aplain\x1b[1;4";
  assert.equal(keepSgr(text), "\x1b[31mred\x1b[0m\nplain");
});

test("sgrTail returns a text that fits as it is", () => {
  assert.equal(sgrTail("\x1b[31mred", 100), "\x1b[31mred");
  assert.equal(sgrTail("", 5), "");
});

test("a cut output shows the end of the text in the colours that it had, wherever the cut falls", () => {
  for (let seed = 1; seed <= 60; seed++) {
    const pick = random(seed);
    let text = "";
    for (let i = pick(12) + 1; i > 0; i--)
      text += pick(3) ? `\x1b[${CODES[pick(CODES.length)]}m` : "abc de\nfgh".slice(pick(9));
    assert.equal(keepSgr(text), text);
    const all = styled(text);
    for (let limit = 1; limit <= text.length; limit++) {
      const tail = sgrTail(text, limit);
      const got = styled(tail);
      const about = `seed ${seed}, limit ${limit}: ${JSON.stringify(text)} -> ${JSON.stringify(tail)}`;
      assert.deepEqual(got, got.length ? all.slice(-got.length) : [], about);
      // Nothing is lost beyond an escape that the cut fell into.
      assert.ok(got.length >= stripAnsi(text).length - (text.length - limit), about);
    }
  }
});
