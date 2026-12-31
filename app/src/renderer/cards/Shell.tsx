import { Card, Code, Output, type ToolItem } from "hyperspanner";

export function Shell({ item }: { item: ToolItem }) {
  const command = item.detail.type === "bash" ? item.detail.command.trim() : "";
  return (
    <Card item={item} defaultOpen>
      {/* The title has the first line only, and cuts a long one off. */}
      {(command.includes("\n") || command.length > 80) && <Code code={command} language="sh" maxLines={12} />}
      <Output item={item} />
    </Card>
  );
}
