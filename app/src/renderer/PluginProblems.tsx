import { Code } from "./components/Code.tsx";
import { dismissProblem, type Problem, useProblems } from "./plugins/problems.ts";

/** What is wrong with the plugins. A problem goes by itself once a saved change has mended it. */
export function PluginProblems() {
  const problems = useProblems();
  return problems.map((p) => !p.dismissed && <PluginProblem key={`${p.kind} ${p.plugin}`} problem={p} />);
}

function PluginProblem({ problem }: { problem: Problem }) {
  return (
    <div className="plugin-problem">
      <div className="plugin-problem-head">
        <p role="alert">{problem.text}</p>
        <button type="button" className="button quiet" onClick={() => dismissProblem(problem)}>
          Dismiss
        </button>
      </div>
      {problem.detail && <Code code={problem.detail} />}
    </div>
  );
}
