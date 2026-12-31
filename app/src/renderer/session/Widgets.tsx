import type { ClientState } from "../../shared/api.ts";
import { plainText } from "./plainText.ts";

type Props = { widgets: ClientState["widgets"] | undefined; placement: "aboveEditor" | "belowEditor" };

/** What pi's extensions list, such as the subagents that run, above or below the text box. */
export function Widgets({ widgets, placement }: Props) {
  return widgets
    ?.filter((w) => w.placement === placement)
    .map((w) => (
      <pre key={w.key} className="widget">
        {w.lines.map(plainText).join("\n")}
      </pre>
    ));
}
