import { useChat } from "../store.ts";
import { ModelPicker } from "./ModelPicker.tsx";
import { plainText } from "./plainText.ts";
import { ThinkingPicker } from "./ThinkingPicker.tsx";
import { Usage } from "./Usage.tsx";

/** Below the text box: the model and its thinking level, the statuses of pi's extensions, the context and the cost. */
export function StatusLine({ session }: { session: string }) {
  const { state } = useChat(session);
  if (!state) return null;
  return (
    <footer className="status-line">
      <ModelPicker session={session} model={state.model} />
      {state.thinking && state.thinkingLevels.length > 1 && (
        <ThinkingPicker session={session} level={state.thinking} levels={state.thinkingLevels} />
      )}
      <ul className="statuses" aria-label="Statuses of extensions">
        {state.statuses.map(({ key, spans }) => (
          <li key={key} title={plainText(spans)}>
            {plainText(spans)}
          </li>
        ))}
      </ul>
      <Usage usage={state.usage} />
    </footer>
  );
}
