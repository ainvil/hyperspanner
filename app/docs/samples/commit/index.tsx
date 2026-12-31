import { type Hyperspanner, type Session, sendMessage } from "hyperspanner";

async function commit(session: Session | null) {
  if (!session) throw new Error("There is no session on screen.");
  await sendMessage(session.id, "Commit your changes, with a message that says why you made them.");
}

export default function commitCommand(app: Hyperspanner) {
  app.addCommand({ name: "commit", description: "Have pi commit its changes", key: "Mod+Shift+K", run: commit });
}
