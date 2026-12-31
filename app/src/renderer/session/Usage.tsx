import { Meter } from "@base-ui/react/meter";
import type { ClientState } from "../../shared/api.ts";
import { costText, percentText, tokensText } from "./numbers.ts";

/** From here on, the meter warns: pi soon compacts the conversation. */
const NEARLY_FULL = 80;

export function Usage({ usage }: { usage: ClientState["usage"] }) {
  if (!usage) return null;
  const { contextTokens: tokens, contextWindow: size, percent, cost } = usage;
  return (
    <div className="usage">
      {size !== null && (
        <Meter.Root
          className="context"
          value={percent ?? 0}
          aria-label="Context"
          aria-valuetext={percent === null ? "unknown until the next answer" : `${percentText(percent)} full`}
          data-full={(percent !== null && percent >= NEARLY_FULL) || undefined}
          title={
            tokens === null
              ? "Pi knows the size of the context after its next answer."
              : `The context holds ${tokens.toLocaleString("en")} of ${size.toLocaleString("en")} tokens.`
          }
        >
          <Meter.Track className="context-track">
            <Meter.Indicator className="context-used" />
          </Meter.Track>
          <span className="context-text">
            {percent === null ? "–" : percentText(percent)} of {tokensText(size)}
          </span>
        </Meter.Root>
      )}
      {cost !== null && (
        <span className="cost" title="What the session has cost">
          {costText(cost)}
        </span>
      )}
    </div>
  );
}
