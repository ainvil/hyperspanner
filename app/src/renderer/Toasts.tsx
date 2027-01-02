import { closeToast, useApp } from "./store.ts";

/** Short messages at the top of the window. They have a row of their own, so that none lies over a button. */
export function Toasts() {
  const toasts = useApp((s) => s.toasts);
  return (
    <div className="toasts" role="log">
      {toasts.map((t) => (
        <div key={t.id} className="toast" data-level={t.level}>
          <p>{t.text}</p>
          <button
            type="button"
            className="button quiet small"
            aria-label="Close this message"
            onClick={() => closeToast(t.id)}
          >
            ×
          </button>
        </div>
      ))}
    </div>
  );
}
