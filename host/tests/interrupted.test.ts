// What the chat's next host says about a run that the end of the last one cut off.

import assert from "node:assert/strict";
import { test } from "node:test";
import { Host, idle, startHost } from "./harness.ts";

const COMPACTS = { prompts: [{ steps: [{ compaction: { duration: 60_000 } }] }] };
for (const [signal, phase, scenario] of [
  ["SIGTERM", "working", "tools.json"],
  ["SIGKILL", "working", "tools.json"],
  ["SIGTERM", "compacting", COMPACTS],
] as const) {
  test(`the host ended by ${signal} while Pi was ${phase}: the next one is idle and says that the run was interrupted, once`, async () => {
    const h = await startHost({ name: `interrupted-${signal}-${phase}`, scenario, speed: 0.2 });
    await h.client.waitFor(idle, 10_000);
    await h.client.req("send", { text: "Look around the repo" });
    await h.client.waitFor((x) => x.state.phase === phase, 5_000);
    h.proc.kill(signal);
    await h.exited;
    const interrupted = (x: { items: any[] }) =>
      x.items.filter((i) => i.kind === "notice" && /was interrupted/.test(i.text)).length;
    for (const times of [1, 0]) {
      const again = await new Host({ name: "interrupted", scenario: "tools.json", dir: h.dir }).start();
      await again.client.waitFor(idle, 10_000);
      assert.equal(interrupted(again.client), times);
      await again.stop();
    }
  });
}
