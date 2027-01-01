import type { Connection } from "../shared/api.ts";

export function ConnectionBar({ connection }: { connection: Connection }) {
  if (connection.state === "updating")
    return (
      <div className="connection" role="status">
        The machine is updating its runner. Its sessions go on.
      </div>
    );
  if (connection.state !== "connecting") return null;
  const { error } = connection;
  const why = error ? "No connection to the machine. Trying again." : "Connecting to the machine.";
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
