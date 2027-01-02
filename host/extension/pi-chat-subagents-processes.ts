// Lists the running subagents, workflows and background processes in a chat, one line for each.
// It also lists the subagents that wait for a free slot, and those that failed since the person's last message.
//
// They belong to the extensions @tintinweb/pi-subagents and @aliou/pi-processes, which have panels for them in Pi's TUI.
// Pi drops such panels in RPC mode, so a chat doesn't get them.
// But both extensions answer requests for their lists on Pi's event bus.
// After each event that may have changed a list, this extension asks for that list again.
// It sends the chat its lines as plain text, which Pi passes on in RPC mode.
// If one of the two extensions isn't installed, nobody answers the requests for its lists, and the chat shows nothing for it.
//
// The chat lists only what its session started itself, and not what its subagents or workflows start.
//
// It also tells the host how many of them run, in a status that the host takes for itself (src/providers/pi/adapter.ts).
// The host's machine does not go to sleep while one does.
//
// A chat's host sets HERDR_CHAT_HOST=1 for its own Pi.
// Without that variable, as in the TUI, this extension does nothing, because the TUI has the panels.
//
// The host passes this extension to its Pi with -e (src/providers/pi/adapter.ts).

import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

// What this extension reads of the two extensions' own types.
type Subagent = {
  id: string;
  type: string;
  description?: string;
  status: string;
  error?: string;
  completedAt?: number;
  parentAgentId?: string;
  workflowId?: string;
};
type Workflow = { name: string; description: string; status: string };
type Process = { name: string; pid: number; status: string };

// What the chat says for each status of a process.
// A process with any other status has ended, so the chat doesn't list it.
const STATUS: Record<string, string> = {
  running: "running",
  terminating: "stopping",
  terminate_timeout: "did not stop in time",
};

/** Whether a subagent failed. One with the status "stopped" didn't: somebody ended it on purpose. */
const hasFailed = (a: Subagent) => a.status === "error" || a.status === "aborted";

/** A subagent's line in the chat. */
function subagentLine(a: Subagent): string {
  const parts = [a.type, ...(a.description ? [a.description] : [])];
  if (a.status === "queued") parts.push("waiting");
  if (hasFailed(a)) {
    // Pi-subagents ends a subagent as "aborted" at its turn limit, and gives no error for that.
    const reason = a.status === "aborted" ? "reached its turn limit" : a.error?.trim().split("\n")[0];
    parts.push(reason ? `failed: ${reason}` : "failed");
  }
  return parts.join(" · ");
}

/** Whether a process or one of its children still runs. A process and its children form a process group, whose ID is the PID of the process. */
function stillRuns(pid: number): boolean {
  try {
    return process.kill(-pid, 0); // with the signal 0, this only checks whether there is such a group
  } catch (e) {
    return (e as NodeJS.ErrnoException).code === "EPERM"; // the group belongs to another user
  }
}

/**
 * When the person sent their last message, as the chat's host wrote it in the chat's registry (src/registry.ts).
 * Pi can't tell: it gets a queued message only when the host sends it, and gets other senders' messages in the same way.
 */
function lastMessageAt(): number {
  const { PI_CHAT_ID: chat, PI_CHAT_STATE_DIR: stateDir } = process.env;
  try {
    return JSON.parse(readFileSync(join(stateDir!, "chats", `${chat}.json`), "utf8")).lastMessageAt;
  } catch {
    return 0; // the entry was removed, and the host writes it again within seconds
  }
}

export default function piChatSubagentsProcesses(pi: ExtensionAPI) {
  if (process.env.HERDR_CHAT_HOST !== "1") return;

  let ui: ExtensionContext["ui"] | null = null; // the chat, while a session is open
  // There are three widgets, because the chat shows only the first line of a widget until somebody opens it.
  const show = (key: "subagents" | "workflows" | "processes", lines: string[]) =>
    ui?.setWidget(key, lines.length ? lines : undefined);

  const count = { subagents: 0, workflows: 0, processes: 0 };
  let told = "";
  /** Tells the host what runs. A workflow counts as a subagent. */
  const tell = (change: Partial<typeof count>) => {
    Object.assign(count, change);
    const now = JSON.stringify({ subagents: count.subagents + count.workflows, processes: count.processes });
    if (now === told) return;
    told = now;
    ui?.setStatus("pi-chat-running", now);
  };

  let nextList: NodeJS.Timeout | undefined;
  const askForSubagents = () => pi.events.emit("subagents:rpc:list", { requestId: "pi-chat" });
  pi.events.on("subagents:rpc:list:reply:pi-chat", (reply) => {
    const { agents } = (reply as { data: { agents: Subagent[] } }).data;
    // A subagent with a parentAgentId or a workflowId reports to the subagent or workflow that started it, and not to the chat's session.
    const own = agents.filter((a) => !a.parentAgentId && !a.workflowId);
    // A resumed subagent keeps its ID, so the time tells a new failure from one that the person's message took off the list.
    const since = lastMessageAt();
    const failed = own.filter((a) => hasFailed(a) && a.completedAt! > since);
    const active = own.filter((a) => a.status === "running" || a.status === "queued");
    // The failed ones come first, because a closed widget shows only its first line.
    show("subagents", [...failed, ...active].map(subagentLine));
    // Those that a subagent or a workflow started count too: they can outlive it.
    const working = agents.filter((a) => a.status === "running" || a.status === "queued").length;
    tell({ subagents: working });
    // Pi-subagents sends no event when somebody stops a waiting subagent, or when it drops the record of a failed one.
    // Nor does it send one for each end of a subagent that the chat does not list.
    // So this extension asks again every 30 seconds while there is such a subagent, or one that works.
    clearTimeout(nextList);
    if (ui && (failed.length || working)) nextList = setTimeout(askForSubagents, 30_000).unref();
  });
  const askForWorkflows = () => pi.events.emit("subagents:rpc:workflow_list", { requestId: "pi-chat" });
  pi.events.on("subagents:rpc:workflow_list:reply:pi-chat", (reply) => {
    const { workflows } = (reply as { data: { workflows: Workflow[] } }).data;
    // A workflow can also be "paused", but a user can pause it only in the TUI.
    const running = workflows.filter((w) => w.status === "running");
    show(
      "workflows",
      running.map((w) => `${w.name} · ${w.description}`),
    );
    tell({ workflows: running.length });
  });
  // If a process did not stop in time and ends later, pi-processes doesn't notice (aliou/pi-processes#184).
  // So this extension checks for itself whether each process still runs.
  // Once somebody has told a process to stop, the extension repeats this check every five seconds until that process has ended.
  let nextCheck: NodeJS.Timeout | undefined;
  const showProcesses = (all: Process[]) => {
    const running = all.filter((p) => STATUS[p.status] && stillRuns(p.pid));
    show(
      "processes",
      running.map((p) => `${p.name} · ${STATUS[p.status]}`),
    );
    tell({ processes: running.length });
    clearTimeout(nextCheck);
    if (ui && running.some((p) => p.status !== "running")) nextCheck = setTimeout(showProcesses, 5000, all);
  };
  const askForProcesses = () => pi.events.emit("processes:request:list", { reply: showProcesses });

  // A background subagent that waits for a free slot has sent only "created".
  for (const change of ["created", "started", "completed", "failed"])
    pi.events.on(`subagents:${change}`, askForSubagents);
  // If a subagent is resumed in the foreground, pi-subagents doesn't send these events.
  // So this extension also asks for the list after each message of a subagent, and after each tool call.
  // The tool call that resumed a subagent ends when the subagent ends.
  pi.events.on("subagents:usage", askForSubagents);
  pi.on("tool_execution_end", askForSubagents);
  pi.on("input", (event) => {
    if (event.source === "extension") return; // the message isn't the person's
    askForSubagents();
  });
  for (const change of ["started", "settled"]) pi.events.on(`subagents:workflow_${change}`, askForWorkflows);
  pi.events.on("processes:changed", askForProcesses);

  pi.on("session_start", (_event, ctx) => {
    ui = ctx.ui;
    askForSubagents();
    askForWorkflows();
    askForProcesses();
  });
  pi.on("session_shutdown", () => {
    // After an extension's command that changes the session, the same chat shows another one, and Pi starts a new instance of this extension for it.
    // So this instance takes its lists away, and shows nothing from here on.
    show("subagents", []);
    show("workflows", []);
    show("processes", []);
    tell({ subagents: 0, workflows: 0, processes: 0 });
    clearTimeout(nextList);
    ui = null;
  });
}
