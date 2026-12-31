import { Card, Diff, DiffCounts, Output, type ToolItem } from "hyperspanner";

export function Edit({ item }: { item: ToolItem }) {
  const diff = item.detail.type === "edit" ? item.detail.diff : null;
  return (
    <Card item={item} defaultOpen meta={diff && <DiffCounts diff={diff} />}>
      {diff && <Diff diff={diff} />}
      {(!diff || item.status === "error") && <Output item={item} />}
    </Card>
  );
}
