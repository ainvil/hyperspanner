// The slash menu: Pi's built-ins that the chat has, and the commands that Pi lists.

import assert from "node:assert/strict";
import { test } from "node:test";
import * as commands from "../src/commands.ts";
import { idle, startHost } from "./harness.ts";

// The protocol's contract is the name and handler table (protocol.md "Built-in slash commands"), in menu order.
test("menu: the built-ins of the chat, with descriptions that name Pi", async () => {
  const h = await startHost({ name: "menu", speed: 4 });
  try {
    await h.client.waitFor(idle, 10_000);
    const builtins = h.client.state.commands.filter((c: any) => c.source === "builtin");
    assert.deepEqual(
      builtins.map((c: any) => [c.name, c.handler]),
      [
        ["model", "client"],
        ["thinking", "client"],
        ["compact", "host"],
        ["new", "client"],
        ["clear", "client"],
        ["name", "host"],
        ["resume", "client"],
        ["login", "host"],
        ["reload", "host"],
        ["copy", "client"],
      ],
    );
    assert.match(builtins.find((c: any) => c.name === "reload").description, /^Restart Pi on this session/);
  } finally {
    await h.stop();
  }
});

test("menu: an extension's command or a prompt with a built-in's name isn't listed", () => {
  const own = ["copy", "new"].map(
    (name): commands.Command => ({ name, description: "", source: "builtin", handler: "client" }),
  );
  const got = commands.mergeCommands(own, [
    { name: "copy", source: "extension" },
    { name: "new", source: "prompt" },
    { name: "review", description: "Review a change", source: "prompt" },
  ]);
  assert.deepEqual(
    got.map((c) => [c.name, c.source]),
    [
      ["copy", "builtin"],
      ["new", "builtin"],
      ["review", "prompt"],
    ],
  );
});
