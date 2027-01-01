// Tells the chat host when Pi has opened another session.
//
// Pi doesn't say which session an extension's status, widget, title or question comes from, and in RPC mode it doesn't
// say either when an extension's command opens another session.
// But it waits until the old session's extensions have handled `session_shutdown` before it starts the new session's.
// It starts those in the order in which it loaded them, and the host makes this extension the first one
// (src/providers/pi/adapter.ts).
// So all that the old session's extensions set as they end comes before this status, and all that the new session's set
// comes after it.
// The host takes the status for itself, so the chat never shows it.
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

export default function sessionChange(pi: ExtensionAPI) {
  pi.on("session_start", ({ reason }, ctx) => {
    if (reason === "startup" || reason === "reload") return; // the same session
    ctx.ui.setStatus("pi-chat-session-change", reason);
  });
}
