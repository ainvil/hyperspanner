import { Card, Output, type ToolItem } from "hyperspanner";

export function Search({ item }: { item: ToolItem }) {
  return (
    <Card item={item}>
      <Output item={item} />
    </Card>
  );
}
