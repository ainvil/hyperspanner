import { useState } from "react";
import { Code } from "./components/Code.tsx";
import { useApp } from "./store.ts";

/** How to update the app, if the server has another version of it. */
export function AppUpdate() {
  const update = useApp((s) => s.appUpdate);
  const [dismissed, setDismissed] = useState(""); // the version
  if (!update || update.version === dismissed) return null;
  return (
    <div className="app-update">
      <div className="app-update-head">
        <p role="status">
          Your server has another version of the app. Run this in a terminal on this Mac to install it. That restarts
          the app, which loses text that you have typed and not sent.
        </p>
        <button type="button" className="button quiet" onClick={() => setDismissed(update.version)}>
          Dismiss
        </button>
      </div>
      <Code code={update.command} />
    </div>
  );
}
