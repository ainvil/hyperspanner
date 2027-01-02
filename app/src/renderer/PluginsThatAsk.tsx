import { useState } from "react";
import type { Plugin } from "../shared/api.ts";
import { installed } from "./store.ts";

/** The plugins whose server part waits for the person's yes, also while the panel with the plugins is closed. */
export function PluginsThatAsk() {
  const plugins = installed.use((plugins) => plugins);
  return plugins?.filter((p) => p.server?.state === "asks").map((p) => <PluginThatAsks key={p.id} plugin={p} />);
}

function PluginThatAsks({ plugin: { id, name } }: { plugin: Plugin }) {
  const [later, setLater] = useState(false);
  const [problem, setProblem] = useState("");
  if (later) return null;
  const answer = () => {
    setProblem("");
    window.hyperspanner.allowServerPart(id).catch((e: Error) => setProblem(e.message));
  };
  return (
    <div className="app-update">
      <div className="app-update-head">
        <p role="status">
          The plugin “{name}” has a part for your server. It runs only after your yes. {problem}
        </p>
        {/* A dialog of the system says what the yes allows. */}
        <button type="button" className="button quiet" onClick={answer}>
          Answer…
        </button>
        <button type="button" className="button quiet" onClick={() => setLater(true)}>
          Later
        </button>
      </div>
    </div>
  );
}
