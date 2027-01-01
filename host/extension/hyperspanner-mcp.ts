// Gives the agent the tools that manage other sessions: the runner's MCP server (runner/docs/protocol.md, "The command mcp").
// The host loads this extension if it knows the runner's program (src/providers/pi/adapter.ts).
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

export default function hyperspannerMcp(pi: ExtensionAPI) {
  const { HYPERSPANNER_RUNNER, PI_CHAT_ID, PI_CHAT_STATE_DIR } = process.env;
  // A Pi from before 0.99 does not support MCP servers, and the chat goes on without the tools.
  if (!HYPERSPANNER_RUNNER || !PI_CHAT_ID || !PI_CHAT_STATE_DIR || !pi.registerMcpServer) return;
  pi.registerMcpServer("hyperspanner", {
    command: HYPERSPANNER_RUNNER,
    args: ["mcp", "--session", PI_CHAT_ID, "--state-dir", PI_CHAT_STATE_DIR],
    description: "Start, read and message other agent sessions",
    exposure: "direct", // the agent sees the tools without a search
    timeout: 180, // seconds: a new session's host and its Pi have to start
  });
}
