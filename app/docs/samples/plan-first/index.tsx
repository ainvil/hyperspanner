import type { Hyperspanner } from "hyperspanner";

const Icon = () => (
  <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" aria-hidden="true">
    <path d="M2 4l1.5 1.5L6 3M2 11l1.5 1.5L6 10M8.5 4.5H14M8.5 11.5H14" />
  </svg>
);

export default function planFirst(app: Hyperspanner) {
  app.addComposerButton({
    id: "plan",
    label: "Ask for a plan first",
    Icon,
    run: (composer) => composer.setText(`Make a plan, and wait for my yes before you change a file.\n${composer.text}`),
  });
}
