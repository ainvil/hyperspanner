import { homedir, hostname } from "node:os";
import { join } from "node:path";
import { app, BrowserWindow, dialog, ipcMain, shell } from "electron";
import type { Api, AppEvent, Connection } from "../shared/api.ts";
import type { ServerList } from "./client.ts";
import { Machines } from "./machines.ts";
import { management, type Question } from "./management.ts";
import { setAside } from "./outbox.ts";
import { PAGE, registerPageScheme, servePage } from "./page.ts";
import { ServerLink } from "./server.ts";
import { readSettings } from "./settings.ts";
import { SSH } from "./ssh.ts";

/** The build sets it (electron.vite.config.ts). */
declare const APP_VERSION: string;

let window: BrowserWindow | null = null;
let server: ServerLink | null = null;
let machines: Machines | null = null;

function openWindow(): void {
  window = new BrowserWindow({
    title: "Hyperspanner",
    width: 1200,
    height: 800,
    minWidth: 640,
    minHeight: 400,
    webPreferences: {
      preload: join(import.meta.dirname, "../preload/index.cjs"),
      sandbox: true,
      disableDialogs: true, // a plugin's `confirm()` would look like one of the questions that the app asks
    },
  });
  window.on("closed", () => {
    window = null;
  });
  // The window shows the app's own page only. A link in an answer opens in the browser.
  window.webContents.setWindowOpenHandler(({ url }) => {
    void openLink(url);
    return { action: "deny" };
  });
  window.webContents.on("will-navigate", (e) => e.preventDefault());
  // Electron grants each permission unless told otherwise, and a plugin could then read a token from the clipboard.
  const granted = (permission: string) => permission === "clipboard-sanitized-write"; // for the copy buttons
  const { session } = window.webContents;
  session.setPermissionCheckHandler((_contents, permission) => granted(permission));
  session.setPermissionRequestHandler((_contents, permission, answer) => answer(granted(permission)));
  void window.loadURL(PAGE);
}

/** Opens a link that the person has clicked. Anybody can have written it, such as a program in the `terminal`. */
async function openLink(url: string, terminal?: string): Promise<void> {
  if (!URL.canParse(url)) return;
  const { protocol, href } = new URL(url);
  if (!["http:", "https:", "mailto:"].includes(protocol)) return;
  try {
    await shell.openExternal(machines?.addressOf(href, terminal) ?? href);
  } catch (e) {
    dialog.showErrorBox("The link did not open", (e as Error).message);
  }
}

function emit(event: AppEvent): void {
  window?.webContents.send("event", event);
}

/** Asks in a dialog of the system, which a plugin can neither draw nor answer. */
async function confirm({ yes, message, detail }: Question): Promise<boolean> {
  const options = { type: "question" as const, buttons: ["Cancel", yes], defaultId: 0, cancelId: 0, message, detail };
  const { response } = await (window ? dialog.showMessageBox(window, options) : dialog.showMessageBox(options));
  return response === 1;
}

/** What the app is called on the server, which refuses long names and invisible marks. */
function appName(): string {
  const name = hostname().replace(/\.local$/, "");
  return (
    name
      .replace(/[^\p{L}\p{N}\p{P} ]/gu, "")
      .slice(0, 100)
      .trim() || "Hyperspanner"
  );
}

/** Starts the app as it runs now, but on a Mac without coming to the front. */
function startCommand(): string[] {
  const bundle = /^.*\.app(?=\/Contents\/MacOS\/)/.exec(process.execPath)?.[0];
  if (app.isPackaged && bundle) return ["/usr/bin/open", "-g", bundle];
  // The others are the source's folder, or an address with the code of a sign-in.
  const options = process.argv.slice(1).filter((arg) => arg.startsWith("--"));
  return [process.execPath, ...(app.isPackaged ? [] : [app.getAppPath()]), ...options];
}

/** What the preload script offers the page, except for the events. */
function serve(ssh: SSH | null, notConnected: Connection): void {
  const need = () => {
    if (!machines) throw new Error("No server is set up");
    return machines;
  };
  const functions: { [K in Exclude<keyof Api, "onEvent">]: (...args: Parameters<Api[K]>) => unknown } = {
    signIn: () => server?.signIn(),
    endSignIn: () => server?.endSignIn(),
    ready: () => {
      emit({ type: "connection", connection: server?.connection ?? notConnected });
      emit({ type: "app-update", update: server?.appUpdate ?? null });
      if (server?.projects) emit({ type: "projects", projects: server.projects }); // before the sessions, which it groups
      machines?.windowReady();
      if (server?.plugins) emit({ type: "plugins", plugins: server.plugins });
      if (server) emit({ type: "plugin-requests", requests: server.pluginRequests });
      if (server) emit({ type: "project-requests", requests: server.projectRequests });
    },
    select: (session, open) => machines?.select(session, open),
    use: (session) => machines?.use(session),
    resync: (session) => need().resync(session),
    startSession: (machine, folder, file) => need().startSession(machine, folder, file),
    sessionOp: (op, session) => need().sessionOp(op, session),
    archivedSessions: (machine) => need().archivedSessions(machine),
    setGuard: (session, on) => need().setGuard(session, on),
    savedSessions: (machine, query, refresh) => need().savedSessions(machine, query, refresh),
    closeSavedSessions: (machine) => need().closeSavedSessions(machine),
    openTerminal: (place) => need().openTerminal(place),
    closeTerminal: (terminal) => need().closeTerminal(terminal),
    showTerminal: (terminal, shows) => machines?.showTerminal(terminal, shows),
    toTerminal: (terminal, rec) => machines?.toTerminal(terminal, rec),
    openTerminalLink: (terminal, url) => openLink(url, terminal),
    hostOp: (session, op, args) => need().hostOp(session, op, args),
    send: (session, message) => need().send(session, message),
    sendAgain: (message) => need().sendAgain(message),
    discard: (message) => need().discard(message),
    pluginStartsSession: (plugin, session) => need().pluginStartsSession(plugin, session),
    pluginReadsSession: (plugin, session, options) => need().pluginReadsSession(plugin, session, options),
    pluginSendsMessage: (plugin, session, text, afterRun) => need().pluginSendsMessage(plugin, session, text, afterRun),
    pluginEndsSession: (plugin, op, session) => need().pluginEndsSession(plugin, op, session),
    ...management(server, confirm, machines, ssh),
  };
  for (const [name, call] of Object.entries(functions))
    ipcMain.handle(name, (_event, ...args) => (call as (...args: unknown[]) => unknown)(...args));
}

registerPageScheme();
// Two apps with one outbox would each send its messages.
if (!app.requestSingleInstanceLock()) app.quit();
else {
  // How the browser opens the app at the end of a sign-in: macOS sends the address, and Linux starts the app with it.
  app.on("open-url", (_event, address) => void server?.opened(address));
  app.on("second-instance", (_event, args) => {
    for (const arg of args) void server?.opened(arg);
    if (!window) return openWindow();
    if (window.isMinimized()) window.restore();
    window.focus();
  });
  void app.whenReady().then(() => {
    const folder = app.getPath("userData");
    const file = join(folder, "settings.json");
    let ssh: SSH | null = null;
    let problem = "";
    let notSent: string | null = null;
    try {
      const address = readSettings(file);
      const options = {
        server: address,
        tokenFile: join(folder, "token.json"),
        name: appName(),
        version: APP_VERSION,
        openBrowser: (address: string) => shell.openExternal(address),
      };
      // From the time with SSH. The machine on the server can be another one, which does not have these sessions.
      notSent = setAside(join(folder, "outbox.json"));
      const link = new ServerLink(options, {
        connection: (connection) => emit({ type: "connection", connection }),
        appUpdate: (update) => emit({ type: "app-update", update }),
        machines: (list) => {
          all.update(list);
          names.update(list);
        },
        sessionsChanged: (machine) => all.sessionsChanged(machine),
        plugins: (plugins) => emit({ type: "plugins", plugins }),
        pluginRequests: (requests) => emit({ type: "plugin-requests", requests }),
        projects: (projects) => emit({ type: "projects", projects }),
        projectRequests: (requests) => emit({ type: "project-requests", requests }),
        pluginUpdate: (plugin, value, machine) => emit({ type: "plugin-update", plugin, value, machine }),
      });
      // In a folder of its own, so that the pictures of the messages before stay.
      const outbox = join(folder, "server", "outbox.json");
      const readList = (machine: string) =>
        link.request("GET", `/api/machines/${encodeURIComponent(machine)}/sessions`) as Promise<ServerList>;
      const all = new Machines(outbox, (machine, events) => link.linkTo(machine, events), emit, address, readList);
      const names = new SSH({
        folder: join(folder, "ssh"),
        configFile: join(homedir(), ".ssh/config"),
        command: [process.execPath, join(import.meta.dirname, "ssh-command.js")],
        start: startCommand(),
        open: (...args) => link.openSSH(...args),
      });
      server = link;
      machines = all;
      ssh = names;
      link.start();
      names.start().catch((e) => dialog.showErrorBox("Your machines cannot be reached over SSH", e.message));
    } catch (e) {
      problem = (e as Error).message;
    }
    const none = () => {
      throw new Error("No server is set up");
    };
    servePage({
      picture: async (ref) => (machines ?? none()).picture(ref),
      pluginCode: async (plugin, hash) => (server ?? none()).pluginCode(plugin, hash),
    });
    serve(ssh, { state: "no-server", file, problem });
    if (machines?.outbox.unreadable)
      dialog.showErrorBox(
        "Some messages may not have been sent",
        `The app could not read the messages that waited to be sent. They are in ${machines.outbox.unreadable}.`,
      );
    if (notSent)
      dialog.showErrorBox(
        "Some messages may not have been sent",
        `They waited for the connection over SSH, which the app does not use any more. They are in ${notSent}.`,
      );
    app.on("will-quit", () => {
      ssh?.stop();
      server?.stop();
    });
    openWindow();
  });
  app.on("activate", () => {
    if (!window && app.isReady()) openWindow();
  });
  app.on("window-all-closed", () => {
    if (process.platform !== "darwin") app.quit();
  });
}
