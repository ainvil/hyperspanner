// The app's own commands. They are a plugin like any other, so they import from `hyperspanner` only (biome.json checks it).

import {
  type Hyperspanner,
  openPicker,
  openSavedSessions,
  type Session,
  showToast,
  startSession,
  timelineOf,
  togglePanel,
} from "hyperspanner";

export default function commands(app: Hyperspanner): void {
  app.addCommand({ name: "new", description: "Start a new session in this folder", run: newSession });
  app.addCommand({ name: "clear", description: "Start a new session in this folder, as /new does", run: newSession });
  app.addCommand({ name: "resume", description: "Open another of pi's sessions", run: openSavedSessions });
  app.addCommand({ name: "copy", description: "Copy pi's last answer", run: copyAnswer });
  app.addCommand({ name: "model", description: "Choose the model", run: chooseModel });
  app.addCommand({ name: "thinking", description: "Choose the thinking level", run: chooseThinking });
  app.addCommand({ name: "panel", description: "Show or hide the panel", key: "Mod+J", run: showPanel });
}

async function newSession(session: Session | null): Promise<void> {
  if (session) await startSession(session.folder);
}

async function copyAnswer(session: Session | null): Promise<void> {
  const answer = timelineOf(session?.id ?? "").findLast((it) => it.kind === "assistant" && it.text.trim() !== "");
  if (answer?.kind !== "assistant") throw new Error("There is no answer to copy yet.");
  await navigator.clipboard.writeText(answer.text);
  showToast("info", "Copied pi's last answer.");
}

function chooseModel(): void {
  if (!openPicker("model")) throw new Error("Pi has not named its model yet.");
}

function chooseThinking(): void {
  if (!openPicker("thinking")) throw new Error("This model has no thinking levels to choose from.");
}

function showPanel(): void {
  if (!togglePanel()) throw new Error("No plugin has added a panel.");
}
