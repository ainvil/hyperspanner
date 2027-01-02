// What plugins bring for the agent, with the real pi. A test of the server has the whole way from a plugin to pi
// (server/internal/server/agentparts_test.go).
import assert from "node:assert/strict";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { failedParts } from "../src/providers/pi/adapter.ts";
import type { AgentPart } from "../src/providers/types.ts";
import { fakeRunner, type Host, idle, tempDir } from "./harness.ts";
import { piMissing, start } from "./real-pi.ts";

const tool = (name: string) => `import { Type } from "typebox";
export default (pi) => pi.registerTool({
  name: "${name}", label: "T", description: "T.", parameters: Type.Object({}),
  execute: async () => ({ content: [{ type: "text", text: import.meta.url }], details: {} }),
});`;

/** Without that of pi about the MCP server of the runner, which these chats do not have. */
const notices = (h: Host): string[] =>
  h
    .items("notice")
    .map((i) => i.text)
    .filter((text) => !text.startsWith("MCP servers"));
const reload = async (h: Host) => {
  await h.client.req("send", { text: "/reload" }, 60_000);
  await h.client.waitFor(idle, 30_000, "pi's start");
};

test("pi starts without the plugins that it cannot load", { skip: piMissing(), timeout: 120_000 }, async (t) => {
  const dir = tempDir("agent-parts-");
  const part = (plugin: string, files: Record<string, string>): AgentPart => {
    const folder = join(dir, "plugins", plugin);
    for (const [name, text] of Object.entries(files)) {
      mkdirSync(dirname(join(folder, name)), { recursive: true });
      writeFileSync(join(folder, name), text);
    }
    return { plugin, folder };
  };
  const good = part("good", {
    "extensions/a.js": tool("one"),
    "skills/tickets/SKILL.md": "---\nname: tickets\ndescription: Tickets.\n---\nText.",
    "prompts/plan.md": "Make a plan.",
  });
  const same = part("same", { "extensions/b.js": tool("one") });
  const throws = part("throws", { "extensions/c.js": 'export default () => { throw new Error("no such thing"); }' });
  const exits = part("exits", { "extensions/d.js": "export default () => process.exit(3);" });
  // The person's own extension has this tool already.
  const taken = part("taken", { "extensions/e.js": tool("own") });
  let got: object = {};
  const gives = (parts: AgentPart[], error = "") => (got = { ok: true, data: { parts, error } });

  gives([good, same, throws, taken]);
  t.after(
    await fakeRunner(
      join(dir, "state"),
      () => ({ ok: true, data: { variables: {} } }),
      () => got,
    ),
  );
  const h = await start("agent-parts", { "extensions/own.js": tool("own") }, { dir, runner: "/bin/false" });
  // The host's own commands are there before those of pi.
  const hasCommand = (name: string) =>
    h.client.waitFor((x) => x.state.commands.some((c: any) => c.name === name), 10_000, `the command ${name}`);
  await h.client.waitFor(idle, 30_000, "pi's start");
  const all = notices(h);
  assert.equal(all.length, 3, all.join("\n"));
  assert.match(all.join("\n"), /of the plugin “same”: Tool "one" conflicts with/);
  assert.match(all.join("\n"), /of the plugin “throws”: .*no such thing/);
  assert.match(all.join("\n"), /of the plugin “taken”: Tool "own" conflicts with/);
  await hasCommand("skill:tickets");
  await hasCommand("plan");

  // Pi does not say which one ended it.
  gives([good, exits]);
  await reload(h);
  const without = (plugin: string) => new RegExp(`of the plugin “${plugin}”: Pi ended at its start`);
  assert.match(notices(h).slice(3).join("\n"), without("good"));
  assert.match(notices(h).slice(3).join("\n"), without("exits"));

  // The server was out of reach.
  gives([good], "no connection");
  await reload(h);
  assert.match(notices(h).at(-1)!, /with the skills and extensions of plugins that it had before, .*: no connection/);
  await hasCommand("skill:tickets");
  assert.equal(notices(h).length, 6);
});

test("the cause of a failed start is a plugin that pi names", () => {
  const [a, b] = [
    { plugin: "a", folder: "/s/agents/x/a" },
    { plugin: "ab", folder: "/s/agents/x/ab" },
  ];
  const failed = (stderr: string) => [...failedParts({ stderr }, [a!, b!]).keys()].map((p) => p.plugin);
  assert.deepEqual(failed('\x1b[31mError: Failed to load extension "/s/agents/x/ab/extensions/i.js": bad\x1b[39m'), [
    "ab",
  ]);
  // An extension of the person that comes later than one of a plugin.
  assert.deepEqual(
    failed('Failed to load extension "/own.js": Tool "x" conflicts with /s/agents/x/a/extensions/i.js'),
    ["a"],
  );
  // The fault is not with a plugin.
  assert.deepEqual(failed('Failed to load extension "/own.js": bad'), []);
  assert.deepEqual(failed("Segmentation fault"), ["a", "ab"]);
});
