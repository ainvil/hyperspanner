// Runs a part of a plugin in a Node process of its own, which the runner's program starts (../program.go).
// What the plugin prints goes to its log. The records to and from the runner's program have files of their own (records.ts).

import { fail, listen, tell } from "./records.ts";

listen();
// It does not count as a handler, so that Node still ends the process, unless the plugin has a handler of its own.
process.on("uncaughtExceptionMonitor", fail);

const build = new URL("plugin.mjs", import.meta.url).href;
const { default: entry }: { default?: unknown } = await import(build).catch((error) => {
  fail(error);
  process.exit(1);
});
if (typeof entry !== "function") throw new Error("The file of this part has no function as its default export.");
entry();
tell({ t: "running" });
