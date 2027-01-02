// The host has the runner run the person's script `start` before each start of Pi.
// Tests of the runner have the real script (runner/internal/runner/start_test.go).
import assert from "node:assert/strict";
import { chmodSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { FAKE_PI, fakeRunner, Host, idle, sleep, tempDir } from "./harness.ts";

const variables = (TOKEN: string) => ({ ok: true, data: { variables: { TOKEN } } });

/** A host whose Pi writes down the variable TOKEN at each start. */
function host(name: string) {
  const dir = tempDir(`start-${name}-`);
  const pi = join(dir, "pi.sh");
  const tokens = join(dir, "tokens");
  writeFileSync(tokens, "");
  writeFileSync(
    pi,
    `#!/bin/sh\nif [ "$1" = --mode ]; then echo "<$TOKEN>" >>'${tokens}'; fi\nexec '${process.execPath}' '${FAKE_PI}' "$@"\n`,
  );
  chmodSync(pi, 0o700);
  const h = new Host({ name, dir, pi, runner: "/bin/false", scenario: { default: [{ assistant: { text: "hi" } }] } });
  return { h, starts: () => readFileSync(tokens, "utf8").split("\n").filter(Boolean) };
}
async function until(what: string, ok: () => boolean) {
  for (const end = Date.now() + 10_000; !ok(); await sleep(20)) assert.ok(Date.now() < end, what);
}
const notices = (h: Host) => h.items("notice").map((i) => i.text as string);
const reload = (h: Host) => h.client.req("send", { text: "/reload" }, 60_000);

test("each start of Pi gets new variables, and a failed script none", async (t) => {
  const { h, starts } = host("each");
  let n = 0;
  const end = await fakeRunner(h.stateDir, () =>
    ++n === 2 ? { ok: false, error: "the script start failed: exit status 1\nno login" } : variables(`t${n}`),
  );
  t.after(end);
  await h.start();
  await h.client.waitFor(idle, 20_000, "Pi's start");
  assert.deepEqual(notices(h), []);
  await reload(h);
  await reload(h);
  assert.deepEqual(starts(), ["<t1>", "<>", "<t3>"]);
  const [notice, ...others] = notices(h);
  assert.match(notice!, /without the variables of your script `start`.*exit status 1\nno login/);
  assert.deepEqual(others, []);
});

test("a reload while the script runs ends it, and only one Pi starts", async (t) => {
  const { h, starts } = host("overtaken");
  let n = 0;
  let first: AbortSignal | undefined;
  const end = await fakeRunner(h.stateDir, async (gone) => {
    if (++n > 1) return variables("second");
    first = gone;
    await sleep(1500);
    return variables("first");
  });
  t.after(end);
  await h.start();
  await until("the script runs", () => first !== undefined);
  await reload(h);
  assert.equal(first!.aborted, true);
  await sleep(1500);
  assert.deepEqual(starts(), ["<second>"]);
  assert.deepEqual(notices(h), []);
});

test("a message waits for a slow script, which does not count as a slow start of Pi", async (t) => {
  const { h, starts } = host("slow");
  t.after(
    await fakeRunner(h.stateDir, async () => {
      await sleep(47_000);
      return variables("late");
    }),
  );
  await h.start();
  await h.client.req("send", { text: "hello" }, 90_000);
  await h.client.waitFor((x) => idle(x) && x.items.some((i: any) => i.kind === "assistant"), 20_000, "the answer");
  assert.deepEqual(starts(), ["<late>"]);
  assert.deepEqual(notices(h), []);
});

test("the host asks again if the runner starts late or ends before its answer", async (t) => {
  const { h, starts } = host("again");
  await h.start();
  await sleep(500);
  let asked = false;
  const end = await fakeRunner(h.stateDir, () => {
    asked = true;
    return new Promise(() => {});
  });
  await until("the first request", () => asked);
  await sleep(10_500); // longer than the host tries to reach a runner
  end();
  await sleep(500);
  t.after(await fakeRunner(h.stateDir, () => variables("again")));
  await h.client.waitFor(idle, 20_000, "Pi's start");
  assert.deepEqual(starts(), ["<again>"]);
  assert.deepEqual(notices(h), []);
});

test("without a runner, Pi starts after a while, and a notice says why", async () => {
  const { h, starts } = host("no-runner");
  await h.start();
  await h.client.waitFor(idle, 30_000, "Pi's start");
  assert.deepEqual(starts(), ["<>"]);
  assert.match(notices(h).join(), /could not reach the runner/);
});
