import { readFileSync } from "node:fs";
import { join } from "node:path";

/** The example of the guide for plugins that begins like this. */
export function guideExample(begin: string): string {
  const text = readFileSync(join(import.meta.dirname, "../../docs/plugins.md"), "utf8");
  const at = text.indexOf(begin);
  if (at < 0) throw new Error(`The guide has no example that begins with ${begin}`);
  return text.slice(at).split("```")[0] ?? "";
}
