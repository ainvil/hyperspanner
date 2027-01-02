import type { Session } from "../../shared/api.ts";
import { installed } from "../store.ts";
import { SessionLink } from "./SessionLink.tsx";

/** Names a plugin as the person knows it. One that is gone has only its ID. */
export function PluginName({ id }: { id: string }) {
  const name = installed.use((plugins) => plugins?.find((p) => p.id === id)?.name ?? id);
  return <>the plugin “{name}”</>;
}

/** Who has started the session, if not the person. */
export function StartedBy({ session }: { session: Session }) {
  const { startedBy, startedByPlugin } = session;
  if (startedByPlugin)
    return (
      <span className="started-by">
        Started by <PluginName id={startedByPlugin} />
      </span>
    );
  if (!startedBy) return null;
  return (
    <span className="started-by">
      Started by <SessionLink session={startedBy} />
    </span>
  );
}
