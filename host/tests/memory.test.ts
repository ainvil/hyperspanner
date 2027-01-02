// If memory runs out, Linux first ends what pi has started, and not pi (extension/hyperspanner-memory.ts).
// These tests read the values by which Linux chooses. A test of the runner fills the memory
// (TestMemoryLimit in runner/internal/runner/memory_test.go).
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { idle, ROOT, tempDir } from "./harness.ts";
import { PROCESSES, packageMissing, piMissing, SUBAGENTS, start } from "./real-pi.ts";

const linux = process.platform === "linux";
const skip = linux ? false : "only Linux has these values";
const opts = { skip: skip || piMissing() || packageMissing, timeout: 120_000 };
const own = linux ? readFileSync("/proc/self/oom_score_adj", "utf8").trim() : "";

test("Linux ends a command of pi, of a subagent or in the background before pi", opts, async (t) => {
  const out = tempDir("memory-");
  const files = { "settings.json": JSON.stringify({ packages: [SUBAGENTS, PROCESSES] }) };
  const h = await start("memory", files, { runner: "/bin/false" });
  t.after(() => h.stop());
  const show = (name: string) => `sh -c 'cat /proc/self/oom_score_adj >${out}/${name}'`;
  const call = (tool: string, args: object) => `${tool} ${JSON.stringify(args)}`;
  const run = async (...calls: string[]) => {
    const before = h.items("tool").length;
    await h.client.req("send", { text: calls.join("\nthen {}\n") });
    await h.client.waitFor((x: any) => idle(x) && h.items("tool").length >= before + calls.length, 60_000, "the end");
  };
  const prompt = call("bash", { command: show("subagent") });
  await run(
    call("bash", { command: `${show("command")}; cat /proc/$PPID/oom_score_adj >${out}/pi` }),
    call("Agent", { subagent_type: "general-purpose", description: "Help", prompt, run_in_background: false }),
    // Without `ignore`, a message about the end of the process could come before the next call, and the model would not make it.
    call("process", { action: "start", name: "p", command: show("process"), notify: { onSuccess: "ignore" } }),
    call("bash", { command: `until [ -s ${out}/process ]; do sleep 0.1; done` }),
    call("bash", { command: `cat /proc/$PPID/oom_score_adj >${out}/later` }),
  );
  const value = (name: string) => readFileSync(join(out, name), "utf8").trim();
  for (const name of ["command", "subagent", "process"]) assert.equal(value(name), "1000", name);
  for (const name of ["pi", "later"]) assert.equal(value(name), own, name);
});

test("pi keeps its own value, also if a program does not start", { skip }, async (t) => {
  process.env.HYPERSPANNER_RUNNER = "/bin/false";
  t.after(() => delete process.env.HYPERSPANNER_RUNNER);
  const value = () => readFileSync("/proc/self/oom_score_adj", "utf8").trim();
  const { default: hyperspannerMemory } = await import(join(ROOT, "extension", "hyperspanner-memory.ts"));
  // Pi loads the extension again after a /reload.
  for (let i = 0; i < 2; i++) hyperspannerMemory({ on() {} });
  const child = spawn("cat", ["/proc/self/oom_score_adj"]);
  assert.equal(value(), own);
  assert.equal(String((await once(child.stdout, "data"))[0]).trim(), "1000");
  const missing = spawn("/no/such/program");
  assert.equal(value(), own);
  await once(missing, "error");
  assert.throws(() => spawn("true", { uid: 2 ** 31 - 2 }), { code: "EPERM" }); // it may not become another user
  assert.equal(value(), own);
});
