// Runs a part of a plugin in a Node process of its own, which the runner's program starts (../program.go).
//
// The two speak in lines of JSON over the input and the output of the process (host.ts). This end says:
//
// - {"t":"running"}: the entry function has returned.
// - {"t":"error","error":"…"}: an error that nobody has caught, which ends the process.
// - {"t":"identity","id":1,"audience":"…"}: the plugin asks for a token. The answer is {"id":1,"value":"…"} or {"id":1,"error":"…"}.

import { inspect } from "node:util";
import { listen, tell } from "./host.ts";

// The plugin host takes no record of more than 64 KiB, and shows less than this.
const fail = (error: unknown) => tell({ t: "error", error: inspect(error).slice(0, 5000) });

// What the plugin prints goes to its log. Without this, it would stand between the records.
Object.defineProperty(process, "stdout", { get: () => process.stderr });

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
