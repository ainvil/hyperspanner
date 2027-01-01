import { Card, Code, Output, SessionLink, type ToolItem } from "hyperspanner";

/** The tools of our own MCP server that name a session, and what their cards say. */
const TITLES: Record<string, string> = {
  start_session: "Start session",
  send_message: "Message session",
  read_session: "Read session",
  stop_run: "Stop run",
  close_session: "Close session",
  archive_session: "Archive session",
};

/** As pi names them. */
export const SESSION_TOOLS = Object.keys(TITLES).map((tool) => `mcp__hyperspanner__${tool}`);

export function SessionCall({ item }: { item: ToolItem }) {
  if (item.detail.type !== "generic") return null;
  const { tool, session } = item.detail;
  return (
    <Card item={item} title={TITLES[tool]} aside={session && <SessionLink session={session} />}>
      {item.args && item.args !== "{}" && <Code code={item.args} language="json" maxLines={12} />}
      <Output item={item} />
    </Card>
  );
}
