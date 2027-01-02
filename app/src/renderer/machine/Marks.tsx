import type { Mark } from "./standing.ts";

/** Each state has a shape of its own, so that it does not depend on the colour. The words beside it say the same. */
export function MachineMark({ mark }: { mark: Mark }) {
  return (
    <svg className="machine-mark" data-mark={mark} viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
      {mark === "on" && <circle cx="8" cy="8" r="4" fill="currentColor" />}
      {mark === "off" && <circle cx="8" cy="8" r="4" fill="none" stroke="currentColor" strokeWidth="1.5" />}
      {mark === "moves" && (
        <path d="M8 3a5 5 0 1 1-5 5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
      )}
      {mark === "asleep" && <path d="M12.8 9.9A5.4 5.4 0 0 1 6.1 3.2a5.4 5.4 0 1 0 6.7 6.7z" fill="currentColor" />}
    </svg>
  );
}

export function WarningMark() {
  return (
    <svg className="machine-warning-mark" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
      <path
        d="M8 2.2 14.6 13.8H1.4zM8 6.6v3.2M8 11.6v.4"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}
