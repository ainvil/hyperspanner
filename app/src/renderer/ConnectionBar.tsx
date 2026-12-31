import type { Connection } from "../shared/api.ts";

export function ConnectionBar({ connection }: { connection: Connection }) {
  if (connection.state !== "connecting") return null;
  return (
    <div className="connection" role="status">
      <span>{connection.error ? "No connection to the machine. Trying again." : "Connecting to the machine."}</span>
      {connection.error && (
        <span className="connection-error" title={connection.error}>
          {connection.error}
        </span>
      )}
    </div>
  );
}
