import { Card, Code, Output, type ToolItem, useFullOutput } from "hyperspanner";

export function Read({ item }: { item: ToolItem }) {
  // The output of a failed call is an error, and that of a picture says only that it is one.
  const isFile = item.status === "done" && !item.images?.length;
  return <Card item={item}>{isFile ? <FileLines item={item} /> : <Output item={item} />}</Card>;
}

function FileLines({ item }: { item: ToolItem }) {
  const { text, complete, error } = useFullOutput(item);
  if (item.detail.type !== "read") return null;
  const { path, offset = 1 } = item.detail;
  return (
    <>
      {error && <p className="error">The start of the file is missing: {error}</p>}
      <Code code={text} path={path} firstLine={complete ? offset : undefined} maxLines={20} />
    </>
  );
}
