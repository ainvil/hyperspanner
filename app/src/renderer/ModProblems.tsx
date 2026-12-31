import { Code } from "./components/Code.tsx";
import { dismissProblem, type Problem, useProblems } from "./mods/problems.ts";

/** What is wrong with the mods. A problem goes by itself once a saved change has mended it. */
export function ModProblems() {
  const problems = useProblems();
  return problems.map((p) => !p.dismissed && <ModProblem key={`${p.kind} ${p.folder}`} problem={p} />);
}

function ModProblem({ problem }: { problem: Problem }) {
  return (
    <div className="mod-problem">
      <div className="mod-problem-head">
        <p role="alert">{problem.text}</p>
        <button type="button" className="button quiet" onClick={() => dismissProblem(problem)}>
          Dismiss
        </button>
      </div>
      {problem.detail && <Code code={problem.detail} />}
    </div>
  );
}
