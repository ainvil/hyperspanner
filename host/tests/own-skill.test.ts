// The skill of our own, with the real pi. A test of the installer checks that its files are on a machine (install/tests/linux.test.ts).
import assert from "node:assert/strict";
import { join } from "node:path";
import { test } from "node:test";
import { idle, ROOT } from "./harness.ts";
import { piMissing, start } from "./real-pi.ts";

test("a session of the runner has the skill, which the model gets", {
  skip: piMissing(),
  timeout: 60_000,
}, async () => {
  const h = await start("own-skill", {}, { runner: "/bin/false" });
  try {
    const listed = (x: any) => idle(x) && x.state.commands.some((c: any) => c.name === "skill:hyperspanner");
    await h.client.waitFor(listed, 30_000, "the skill");
    await h.client.req("send", { text: "/skill:hyperspanner make a panel" }, 30_000);
    // The scripted model answers with what it was sent.
    const answered = (x: any) => idle(x) && x.items.some((i: any) => i.kind === "assistant");
    await h.client.waitFor(answered, 30_000, "the answer");
    const [sent] = JSON.parse(h.items("assistant")[0].text);
    assert.ok(sent.includes(`location="${join(ROOT, "skills/hyperspanner/SKILL.md")}"`), sent);
    assert.match(sent, /\(plugins\.md\).*make a panel$/s);
  } finally {
    await h.stop();
  }
});
