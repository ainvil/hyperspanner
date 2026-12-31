import { Card, Code, Output, type ToolItem } from "hyperspanner";

function size(bytes: number): string {
  if (bytes < 1000) return bytes === 1 ? "1 byte" : `${bytes} bytes`;
  return bytes < 1_000_000 ? `${(bytes / 1000).toFixed(1)} kB` : `${(bytes / 1_000_000).toFixed(1)} MB`;
}

export function Write({ item }: { item: ToolItem }) {
  if (item.detail.type !== "write") return null;
  const { path, bytes, content } = item.detail;
  const cut = content !== undefined && bytes !== undefined && new TextEncoder().encode(content).length < bytes;
  return (
    <Card item={item} defaultOpen meta={bytes !== undefined && size(bytes)}>
      {content && <Code code={content} path={path} firstLine={1} maxLines={12} />}
      {cut && <p className="quiet-text">The file goes on. The app has only its start.</p>}
      {(!content || item.status === "error") && <Output item={item} />}
    </Card>
  );
}
