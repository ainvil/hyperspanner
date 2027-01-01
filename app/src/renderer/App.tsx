import type { Connection } from "../shared/api.ts";
import { ConnectionBar } from "./ConnectionBar.tsx";
import { ModProblems } from "./ModProblems.tsx";
import { useThemeColors } from "./mods/theme.ts";
import { PanelButton } from "./panel/PanelButton.tsx";
import { Panels } from "./panel/Panels.tsx";
import { SessionView } from "./session/SessionView.tsx";
import { Sidebar } from "./sessions/Sidebar.tsx";
import { onScreen, useApp } from "./store.ts";
import { Toasts } from "./Toasts.tsx";

export function App() {
  useThemeColors();
  const connection = useApp((s) => s.connection);
  const session = useApp(onScreen);
  if (connection.state === "no-machine")
    return (
      <Setup title="No machine is set up">
        <p className="error">{connection.problem}</p>
        <p>
          Name your server in this file, or the machine that runs pi as you would for <code>ssh</code>. Then open the
          app again.
        </p>
        <pre>{connection.file}</pre>
        <pre>{'{"server": "https://hyperspanner.example"}'}</pre>
        <pre>{'{"machine": "devbox"}'}</pre>
      </Setup>
    );
  if (connection.state === "wrong-version")
    return (
      <Setup title={`The app and the ${connection.part} have different versions`}>
        <p>
          The {connection.part === "runner" ? "runner on the machine" : "server"} speaks version {connection.version} of
          the protocol, and this app speaks version {connection.app}.{" "}
          {connection.part === "runner"
            ? "Run this in a terminal to install the newest version of both."
            : "If the server's version is the lower one, update the server, then quit the app and open it again. Otherwise, run this in a terminal to install the newest app."}
          {connection.install.includes("<machine>") && " Put the machine's name for ssh in place of <machine>."}
        </p>
        <pre>{connection.install}</pre>
      </Setup>
    );
  if (connection.state === "signed-out") return <SignIn {...connection} />;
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

function SignIn({ server, signingIn, problem }: Extract<Connection, { state: "signed-out" }>) {
  return (
    <Setup title="Sign in to your server">
      <pre>{server}</pre>
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      {signingIn ? (
        <>
          <p role="status">Go on in your browser. The app waits until you have signed in there.</p>
          <button type="button" className="button" onClick={() => void window.hyperspanner.endSignIn()}>
            Cancel
          </button>
        </>
      ) : (
        <>
          <p>The server&apos;s login page opens in your browser.</p>
          <button type="button" className="button primary" onClick={() => void window.hyperspanner.signIn()}>
            Sign in
          </button>
        </>
      )}
    </Setup>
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
  return (
    <>
      <div className="panel-button-alone">
        <PanelButton />
      </div>
      {some !== null && (
        <p className="nothing">{some ? "Choose a session." : "Start a session to chat with pi in a folder."}</p>
      )}
    </>
  );
}
