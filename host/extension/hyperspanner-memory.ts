// Has Linux end a program that Pi has started, and not Pi, if there is no memory left, at the limit of the sessions or on the whole machine.
// It also tells the agent that Linux has ended a program of its session.
// The result of a command does not say so: its exit code can be 0, as of `build | tail`, if the shell goes on.
// The host loads this extension if it knows the runner's program (src/providers/pi/adapter.ts).
// That runner sets the limit (runner/internal/runner/memory.go).
import { subscribe } from "node:diagnostics_channel";
import { readFileSync, writeFileSync } from "node:fs";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

/** How many programs of this session Linux has ended for their memory, or 0 if Linux does not count them here. */
function ended(): number {
  try {
    const group = /^0::(.*)$/m.exec(readFileSync("/proc/self/cgroup", "utf8"))![1]!;
    const events = readFileSync(`/sys/fs/cgroup${group}/memory.events`, "utf8");
    return Number(/^oom_kill (\d+)$/m.exec(events)![1]);
  } catch {
    return 0;
  }
}

/** Linux first ends the programs with the highest value here, and of those the largest. */
const SCORE = "/proc/self/oom_score_adj";

/**
 * Gives each program that Pi starts the highest value, from its first moment on.
 * A program inherits the value of the one that starts it, so Pi has this value while it starts one.
 * If Pi set the value of the new program instead, that could have started others by then.
 * A process may lower its value again as far as the one that it got.
 * The runner's MCP server lowers its own, so that Linux ends it only after the commands (runner/internal/runner/memory.go).
 * Node tells of every new process, so this also covers subagents, background processes and MCP servers, which do not use Pi's tool `bash`.
 * It does not tell of a start that Pi waits for, such as with `spawnSync`.
 */
function endTheseFirst(): void {
  // Pi loads this file again after a /reload.
  const done = Symbol.for("hyperspanner-memory");
  const all = globalThis as { [done]?: boolean };
  if (all[done]) return;
  let own: string;
  try {
    own = readFileSync(SCORE, "utf8");
  } catch {
    return; // not on Linux
  }
  all[done] = true;
  const set = (value: string) => {
    try {
      writeFileSync(SCORE, value);
    } catch {} // the program starts anyway
  };
  // The channels that tell when a start begins and ends came only with Node 24.15.
  subscribe("child_process", (message) => {
    const { process: child } = message as { process: { spawn(options: unknown): unknown } };
    const { spawn } = child;
    child.spawn = (options) => {
      set("1000");
      try {
        return spawn.call(child, options);
      } finally {
        set(own);
      }
    };
  });
}

export default function hyperspannerMemory(pi: ExtensionAPI) {
  if (!process.env.HYPERSPANNER_RUNNER) return;
  endTheseFirst();
  let told = ended();
  pi.on("tool_result", (event) => {
    if (event.parentToolCallId) return; // the agent may not see this result, and gets the text with the outer one
    const now = ended();
    if (now <= told) return;
    const what = now - told === 1 ? "a program" : `${now - told} programs`;
    told = now;
    // It can also have been a program in the background, and not one of this tool call.
    const text = `Linux has ended ${what} of this session, because there was no memory left. All agent sessions on this machine share its memory. Use less of it, such as with fewer parallel jobs, before you try again.`;
    return { content: [...event.content, { type: "text", text }] };
  });
}
