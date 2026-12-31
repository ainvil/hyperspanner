import { useApp } from "./store.ts";

export function Toasts() {
  const toasts = useApp((s) => s.toasts);
  return (
    <div className="toasts" role="log">
      {toasts.map((t) => (
        <p key={t.id} className="toast" data-level={t.level}>
          {t.text}
        </p>
      ))}
    </div>
  );
}
