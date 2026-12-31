import { join } from "node:path";
import { app, BrowserWindow, dialog, ipcMain, shell } from "electron";
import type { Api, AppEvent, Connection } from "../shared/api.ts";
import { Client } from "./client.ts";
import { type LinkEvents, ProcessLink } from "./link.ts";
import { PAGE, registerPageScheme, servePage } from "./page.ts";
import { connectCommand } from "./settings.ts";

let window: BrowserWindow | null = null;

function openWindow(): void {
  window = new BrowserWindow({
    title: "Hyperspanner",
    width: 1200,
    height: 800,
    minWidth: 640,
    minHeight: 400,
    webPreferences: { preload: join(import.meta.dirname, "../preload/index.cjs"), sandbox: true },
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
  void window.loadURL(PAGE);
}

function emit(event: AppEvent): void {
  window?.webContents.send("event", event);
}

/** What the preload script offers the page, except for the events. */
function serve(client: Client | null, notConnected: Connection): void {
  const need = () => {
    if (!client) throw new Error("No machine is set up");
    return client;
  };
  const functions: { [K in Exclude<keyof Api, "onEvent">]: (...args: Parameters<Api[K]>) => unknown } = {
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
  };
  for (const [name, call] of Object.entries(functions))
    ipcMain.handle(name, (_event, ...args) => (call as (...args: unknown[]) => unknown)(...args));
}

registerPageScheme();
// Two apps with one outbox would each send its messages.
if (!app.requestSingleInstanceLock()) app.quit();
else {
  app.on("second-instance", () => {
    if (!window) return openWindow();
    if (window.isMinimized()) window.restore();
    window.focus();
  });
  void app.whenReady().then(() => {
    const folder = app.getPath("userData");
    const file = join(folder, "settings.json");
    let client: Client | null = null;
    let problem = "";
    try {
      const command = connectCommand(file);
      const link = (events: LinkEvents) => new ProcessLink(command, events);
      client = new Client(join(folder, "outbox.json"), link, emit, command.install);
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
