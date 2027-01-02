import type { ItemOf } from "../../../shared/api.ts";
import { SessionLink } from "../../sessions/SessionLink.tsx";
import { PluginName } from "../../sessions/StartedBy.tsx";
import { Pictures } from "../Pictures.tsx";

/** The runner's name for the sender of a report about several sessions (`nextReport` in runner/internal/runner/reports.go). */
const SEVERAL = /^\d+ sessions$/;

export function User({ item }: { item: ItemOf<"user"> }) {
  const skills = item.skills?.map((s) => `/${s.command}`).join(" ");
  const text = [skills, item.text].filter(Boolean).join(" ");
  if (item.fromSession)
    return (
      <section className="session-message" aria-label="Message of another session">
        <p className="from">
          From {SEVERAL.test(item.from ?? "") ? item.from : <SessionLink session={item.fromSession} name={item.from} />}
        </p>
        {text && <p className="text">{text}</p>}
        <Pictures item={item} />
      </section>
    );
  if (item.fromPlugin)
    return (
      <section className="session-message" aria-label="Message of a plugin">
        <p className="from">
          From <PluginName id={item.fromPlugin} />
        </p>
        {text && <p className="text">{text}</p>}
        <Pictures item={item} />
      </section>
    );
  return (
    <>
      {item.from && <p className="from">From {item.from}</p>}
      {text && <p className="text user-text">{text}</p>}
      <Pictures item={item} />
    </>
  );
}
