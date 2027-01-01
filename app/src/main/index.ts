import { hostname } from "node:os";
import { join } from "node:path";
import { app, BrowserWindow, dialog, ipcMain, shell } from "electron";
import type { Api, AppEvent, Connection } from "../shared/api.ts";
import { Client } from "./client.ts";
import { type LinkEvents, ProcessLink } from "./link.ts";
import { management, type Question } from "./management.ts";
import { setAside } from "./outbox.ts";
import { PAGE, registerPageScheme, servePage } from "./page.ts";
import { ServerLink } from "./server.ts";
import { INSTALL_APP, readSettings } from "./settings.ts";

let window: BrowserWindow | null = null;
let server: ServerLink | null = null;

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
      disableDialogs: true, // a mod's `confirm()` would look like one of the questions that the app asks
    },
  });
  window.on("closed", () => {
    window = null;
  });
  // The window shows the app's own page only. A link in an answer opens in the browser.
  window.webContents.setWindowOpenHandler(({ url }) => {
    if (/^(https?|mailto):/i.test(url))
      shell.openExternal(url).catch((e) => dialog.showErrorBox("The link did not open", e.message));
    return { action: "deny" };
  });
  window.webContents.on("will-navigate", (e) => e.preventDefault());
  // Electron grants each permission unless told otherwise, and a mod could then read a token from the clipboard.
  const granted = (permission: string) => permission === "clipboard-sanitized-write"; // for the copy buttons
  const { session } = window.webContents;
  session.setPermissionCheckHandler((_contents, permission) => granted(permission));
  session.setPermissionRequestHandler((_contents, permission, answer) => answer(granted(permission)));
  void window.loadURL(PAGE);
}

function emit(event: AppEvent): void {
  window?.webContents.send("event", event);
}

/** Asks in a dialog of the system, which a mod can neither draw nor answer. */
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

/** What the preload script offers the page, except for the events. */
function serve(client: Client | null, notConnected: Connection): void {
  const need = () => {
    if (!client) throw new Error("No machine is set up");
    return client;
  };
  const functions: { [K in Exclude<keyof Api, "onEvent">]: (...args: Parameters<Api[K]>) => unknown } = {
    signIn: () => server?.signIn(),
    endSignIn: () => server?.endSignIn(),
    ready: () => (client ? client.windowReady() : emit({ type: "connection", connection: notConnected })),
    select: (session) => client?.select(session),
    resync: (session) => need().resync(session),
    sessionOp: (op, session, folder, file) => need().sessionOp(op, session, folder, file),
    savedSessions: (query, refresh) => need().savedSessions(query, refresh),
    closeSavedSessions: () => need().closeSavedSessions(),
    hostOp: (session, op, args) => need().hostOp(session, op, args),
    send: (session, message) => need().send(session, message),
    sendAgain: (message) => need().sendAgain(message),
    discard: (message) => need().discard(message),
    ...management(server, confirm),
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
    let client: Client | null = null;
    let problem = "";
    let notSent: string | null = null;
    try {
      const settings = readSettings(file);
      const outbox = join(folder, "outbox.json");
      if ("server" in settings) {
        const options = {
          server: settings.server,
          tokenFile: join(folder, "token.json"),
          name: appName(),
          openBrowser: (address: string) => shell.openExternal(address),
        };
        // The machine on the server can be another one, which does not have the sessions of these messages.
        notSent = setAside(outbox);
        const link = (events: LinkEvents) => {
          server = new ServerLink(options, events);
          return server;
        };
        // In a folder of its own, so that the pictures of the messages before stay.
        client = new Client(join(folder, "server", "outbox.json"), link, emit, INSTALL_APP);
      } else {
        const { command } = settings;
        client = new Client(outbox, (events) => new ProcessLink(command, events), emit, command.install);
      }
    } catch (e) {
      problem = (e as Error).message;
    }
    const machine = () => {
      if (!client) throw new Error("No machine is set up");
      return client;
    };
    servePage({
      picture: async (ref) => machine().picture(ref),
      modCode: async (mod, hash) => machine().modCode(mod, hash),
    });
    serve(client, { state: "no-machine", file, problem });
    if (client?.outbox.unreadable)
      dialog.showErrorBox(
        "Some messages may not have been sent",
        `The app could not read the messages that waited to be sent. They are in ${client.outbox.unreadable}.`,
      );
    if (notSent)
      dialog.showErrorBox(
        "Some messages may not have been sent",
        `They waited for the connection over SSH, which the app does not use any more. They are in ${notSent}.`,
      );
    app.on("will-quit", () => client?.stop());
    openWindow();
  });
  app.on("activate", () => {
    if (!window && app.isReady()) openWindow();
  });
  app.on("window-all-closed", () => {
    if (process.platform !== "darwin") app.quit();
  });
}
