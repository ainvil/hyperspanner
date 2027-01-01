// Tells the agent that Linux has ended a program of its session for lack of memory, at the limit of the sessions or on the whole machine.
// The result of a command does not say so: its exit code can be 0, as of `build | tail`, if the shell goes on.
// The host loads this extension if it knows the runner's program (src/providers/pi/adapter.ts).
// That runner sets the limit (runner/internal/runner/memory.go).
import { readFileSync } from "node:fs";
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

export default function hyperspannerMemory(pi: ExtensionAPI) {
  if (!process.env.HYPERSPANNER_RUNNER) return;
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
