import type { Connection } from "../shared/api.ts";
import { AppUpdate } from "./AppUpdate.tsx";
import { ConnectionBar } from "./ConnectionBar.tsx";
import { ModProblems } from "./ModProblems.tsx";
import { useThemeColors } from "./mods/theme.ts";
import { NoMods } from "./NoMods.tsx";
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
  if (connection.state === "no-server")
    return (
      <Setup title="No server is set up">
        <p className="error">{connection.problem}</p>
        <p>
          The app reaches your machines through a server of your own. Run this in a terminal, with its address in place
          of hyperspanner.example. The command also installs the app that belongs to the server.
        </p>
        <pre>curl -fsSL https://hyperspanner.example/install.sh | sh</pre>
        <p>Or name the server in this file, and then open the app again.</p>
        <pre>{connection.file}</pre>
        <pre>{'{"server": "https://hyperspanner.example"}'}</pre>
      </Setup>
    );
  if (connection.state === "wrong-version")
    return (
      <Setup title={`The app and the ${connection.part} have different versions`}>
        <p>
          The {connection.part === "runner" ? "runner on the machine" : "server"} speaks version {connection.version} of
          the protocol, and this app speaks version {connection.app}. Run this in a terminal on this Mac to install the
          app that belongs to the server.
        </p>
        <pre>{connection.appInstallCommand}</pre>
        {connection.part === "runner" && (
          <>
            <p>
              The machine updates its runner by itself, which takes about a minute. Then quit the app and open it again.
              If you see this page once more, run this on the machine.
            </p>
            <pre>{connection.runnerInstallCommand}</pre>
          </>
        )}
      </Setup>
    );
  if (connection.state === "signed-out") return <SignIn {...connection} />;
  return (
    <div className="app">
      <Sidebar />
      <main className="main">
        <ConnectionBar connection={connection} />
        <AppUpdate />
        <ModProblems />
        <NoMods />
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
