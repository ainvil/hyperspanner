import { useState } from "react";
import { installed } from "./store.ts";

/** The parts of plugins that wait for the person's yes, also while the panel with the plugins is closed. */
export function PluginsThatAsk() {
  const plugins = installed.use((plugins) => plugins);
  const { allowServerPart, allowMachinePart, allowAgentPart } = window.hyperspanner;
  return plugins?.flatMap(({ id, name, server, machinePart, agentPart }) => [
    server?.state === "asks" && (
      <PartThatAsks key={`${id}/server`} name={name} where="your server" onAnswer={() => allowServerPart(id)} />
    ),
    machinePart === "asks" && (
      <PartThatAsks key={`${id}/machine`} name={name} where="your machines" onAnswer={() => allowMachinePart(id)} />
    ),
    agentPart === "asks" && (
      <PartThatAsks key={`${id}/agent`} name={name} where="the agent" onAnswer={() => allowAgentPart(id)} />
    ),
  ]);
}

type PartProps = { name: string; where: string; onAnswer(): Promise<boolean> };

function PartThatAsks({ name, where, onAnswer }: PartProps) {
  const [later, setLater] = useState(false);
  const [problem, setProblem] = useState("");
  if (later) return null;
  const answer = () => {
    setProblem("");
    onAnswer().catch((e: Error) => setProblem(e.message));
  };
  return (
    <div className="app-update">
      <div className="app-update-head">
        <p role="status">
          The plugin “{name}” has a part for {where}. It runs only after your yes. {problem}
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
