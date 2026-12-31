import { Card, Code, Output, type ToolItem } from "hyperspanner";

/** For the tools that have no card of their own, such as those of pi's extensions and of MCP servers. */
export function General({ item }: { item: ToolItem }) {
  return (
    <Card item={item}>
      {item.args && item.args !== "{}" && <Code code={item.args} language="json" maxLines={12} />}
      <Output item={item} />
    </Card>
  );
}
