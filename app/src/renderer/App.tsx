import { ConnectionBar } from "./ConnectionBar.tsx";
import { ModProblems } from "./ModProblems.tsx";
import { useThemeColors } from "./mods/theme.ts";
import { Panels } from "./panel/Panels.tsx";
import { SessionView } from "./session/SessionView.tsx";
import { Sidebar } from "./sessions/Sidebar.tsx";
import { useApp } from "./store.ts";
import { Toasts } from "./Toasts.tsx";

export function App() {
  useThemeColors();
  const connection = useApp((s) => s.connection);
  const session = useApp((s) => s.sessions?.find((x) => x.id === s.selected));
  if (connection.state === "no-machine")
    return (
      <Setup title="No machine is set up">
        <p className="error">{connection.problem}</p>
        <p>
          Name the machine that runs pi, as you would for <code>ssh</code>, in this file. Then open the app again.
        </p>
        <pre>{connection.file}</pre>
        <pre>{'{"machine": "devbox"}'}</pre>
      </Setup>
    );
  if (connection.state === "wrong-version")
    return (
      <Setup title="The app and the runner have different versions">
        <p>
          The runner on the machine speaks version {connection.runner} of the protocol, and this app speaks version{" "}
          {connection.app}. Run this in a terminal to install the newest version of both.
        </p>
        <pre>{connection.install}</pre>
      </Setup>
    );
  return (
    <div className="app">
      <Sidebar />
      <main className="main">
        <ConnectionBar connection={connection} />
        <ModProblems />
        {session ? <SessionView key={session.id} session={session} /> : <Nothing />}
      </main>
      <Panels />
      <Toasts />
    </div>
  );
}

function Setup({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <main className="setup">
      <h1>{title}</h1>
      {children}
    </main>
  );
}

function Nothing() {
  const some = useApp((s) => s.sessions && s.sessions.length > 0);
  if (some === null) return null;
  return <p className="nothing">{some ? "Choose a session." : "Start a session to chat with pi in a folder."}</p>;
}
