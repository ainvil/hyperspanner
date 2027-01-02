import type { Hyperspanner } from "hyperspanner";
import { useCallback, useEffect, useRef, useState } from "react";
import type { Check } from "./server.ts";

function OpenBao({ app }: { app: Hyperspanner }) {
  const [result, setResult] = useState<Check>();
  const [problem, setProblem] = useState("");
  const asked = useRef(0);
  const check = useCallback(async () => {
    const turn = ++asked.current;
    // A slow answer must not replace that of a later click.
    const last = () => turn === asked.current;
    setProblem("");
    try {
      const next = await app.callServer<Check>("check");
      if (last()) setResult(next);
    } catch (error) {
      if (last()) setProblem((error as Error).message);
    }
  }, [app]);
  useEffect(() => void check(), [check]);
  return (
    <>
      {result && (
        <p role="status">
          {result.problem ?? `The plugins can read ${result.secret}.`}{" "}
          <small>Checked at {new Date(result.checked).toLocaleTimeString()}</small>
        </p>
      )}
      {problem && <p role="alert">{problem}</p>}
      <button type="button" onClick={check}>
        Check again
      </button>
    </>
  );
}

export default function openBao(app: Hyperspanner) {
  app.addPanel({ id: "openbao", title: "OpenBao", Panel: () => <OpenBao app={app} /> });
}
