import type { Connection, MachineStatus, Session } from "../shared/api.ts";
import { machineOf, useApp } from "./store.ts";

/** Why the app is not connected to the machine, in a sentence. */
export function machineProblem({ name, connection }: MachineStatus): string {
  switch (connection.state) {
    case "connecting":
      return connection.error ? `No connection to “${name}”. Trying again.` : `Connecting to “${name}”.`;
    case "updating":
      return `“${name}” is updating its runner. Its sessions go on.`;
    case "asleep":
      return `“${name}” is asleep. It wakes up once you open a session or send a message.`;
    case "waking":
      return `“${name}” is waking up. This can take a few minutes.`;
    case "wrong-version":
      return `The runner on “${name}” has another version than the app.`;
    case "connected":
      return "";
  }
}

/** Above the chat: why the app cannot reach the server, or else the machine of the session on screen. */
export function ConnectionBar({ connection, session }: { connection: Connection; session: Session | null }) {
  const machine = useApp((s) => machineOf(s, session?.machine));
  if (connection.state === "connecting")
    return (
      <Bar
        why={connection.error ? "No connection to the server. Trying again." : "Connecting to the server."}
        error={connection.error}
      />
    );
  if (!machine || machine.connection.state === "connected") return null;
  return (
    <Bar
      why={machineProblem(machine)}
      error={machine.connection.state === "connecting" ? machine.connection.error : null}
    />
  );
}

function Bar({ why, error }: { why: string; error: string | null }) {
  return (
    <div className="connection" role="status">
      <span>{why}</span>
      {error && (
        <span className="connection-error" title={error}>
          {error}
        </span>
      )}
    </div>
  );
}
