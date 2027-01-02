import type { Connection } from "../shared/api.ts";
import { AppUpdate } from "./AppUpdate.tsx";
import { ConnectionBar } from "./ConnectionBar.tsx";
import { MachinesThatAsk } from "./MachinesThatAsk.tsx";
import { MachinePage } from "./machine/MachinePage.tsx";
import { NoPlugins } from "./NoPlugins.tsx";
import { PluginProblems } from "./PluginProblems.tsx";
import { PluginsThatAsk } from "./PluginsThatAsk.tsx";
import { PanelButton } from "./panel/PanelButton.tsx";
import { Panels } from "./panel/Panels.tsx";
import { useThemeColors } from "./plugins/theme.ts";
import { RequestsThatAsk } from "./RequestsThatAsk.tsx";
import { SessionView } from "./session/SessionView.tsx";
import { Sidebar } from "./sessions/Sidebar.tsx";
import { machineOnScreen, onScreen, useApp } from "./store.ts";
import { Toasts } from "./Toasts.tsx";

export function App() {
  useThemeColors();
  const connection = useApp((s) => s.connection);
  const session = useApp(onScreen);
  const machine = useApp(machineOnScreen);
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
      <Setup title="The app and the server have different versions">
        <p>
          The server speaks version {connection.version} of the protocol, and this app speaks version {connection.app}.
          Run this in a terminal on this Mac to install the app that belongs to the server.
        </p>
        <pre>{connection.appInstallCommand}</pre>
      </Setup>
    );
  if (connection.state === "signed-out") return <SignIn {...connection} />;
  return (
    <div className="app">
      <Sidebar />
      <main className="main">
        <ConnectionBar connection={connection} session={machine ? null : session} />
        <AppUpdate />
        <MachinesThatAsk />
        <PluginsThatAsk />
        <RequestsThatAsk />
        <PluginProblems />
        <NoPlugins />
        <div className="main-view">
          {/* Below the page of a machine, the chat keeps its place and what the person has typed. */}
          <div className="main-chat" inert={machine !== undefined}>
            {session ? <SessionView key={session.id} session={session} /> : <Nothing />}
          </div>
          {machine && <MachinePage key={machine.id} status={machine} hasChat={session !== null} />}
        </div>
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
  const noMachine = useApp((s) => s.machines?.length === 0);
  const some = useApp((s) => s.sessions && s.sessions.length > 0);
  return (
    <>
      <div className="panel-button-alone">
        <PanelButton />
      </div>
      {noMachine && <p className="nothing">To start, add a machine in the panel “Machines and apps”.</p>}
      {!noMachine && some !== null && (
        <p className="nothing">{some ? "Choose a session." : "Start a session to chat with pi in a folder."}</p>
      )}
    </>
  );
}
