import { Card, Code, Output, type ToolItem } from "hyperspanner";

export const WORKTREE_TOOL = "mcp__hyperspanner__create_worktree"; // as pi names it

/** An object from a text in JSON, or an empty one if the text is something else, such as an error or only a part. */
function parse(text: string | undefined): Record<string, unknown> {
  try {
    return Object(JSON.parse(text ?? ""));
  } catch {
    return {};
  }
}

/** The card of the tool create_worktree. It opens to what the person's script `setup` has printed. */
export function Worktree({ item }: { item: ToolItem }) {
  const { branch } = parse(item.args);
  const { path, setup } = parse(item.output);
  return (
    <Card item={item} title="Create worktree" meta={typeof branch === "string" && branch}>
      {item.args && item.args !== "{}" && <Code code={item.args} language="json" maxLines={12} />}
      {typeof path === "string" ? (
        <>
          <Code code={path} />
          <Output item={{ ...item, output: typeof setup === "string" ? setup : "" }} />
        </>
      ) : (
        <Output item={item} />
      )}
    </Card>
  );
}
