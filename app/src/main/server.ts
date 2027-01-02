import { readFileSync, rmSync } from "node:fs";
import type { Duplex } from "node:stream";
import { setTimeout as wait } from "node:timers/promises";
import { createWebSocketStream, type WebSocket } from "ws";
import type { AppUpdate, Connection, Plugin, PluginRequest, Project, ProjectRequest, Setup } from "../shared/api.ts";
import { appSessionId } from "./client.ts";
import { writePrivate } from "./files.ts";
import { type Link, type LinkEvents, RETRY_MS, recordFramer, STARTS_MS, WAKING_MS } from "./link.ts";
import { appInstallCommand } from "./settings.ts";
import { codeIn, SignIn } from "./signin.ts";
import {
  ASLEEP,
  ask,
  bearer,
  explain,
  fetchBytes,
  holdOpen,
  NOT_CONNECTED,
  Refused,
  UPDATING,
  WAKING,
} from "./socket.ts";

/** `ProtocolVersion` in server/internal/server/control.go. */
const SERVER_VERSION = 1;

/** With these, the token will never work again. After any other refusal, the app keeps it and tries again. */
const DEAD_TOKEN = ["unknown_token", "removed", "expired"];

/** Only what can stand in a header, since an error about a header that cannot be sent quotes it. */
const isToken = (value: unknown): value is string => typeof value === "string" && /^[\w.~+/=-]+$/.test(value);

type Options = {
  /** The server's address, without a path. */
  server: string;
  tokenFile: string;
  /** The app's name on the server. */
  name: string;
  /** The app's own build, or `dev` for one from the source. */
  version: string;
  openBrowser(address: string): Promise<void>;
};

/**
 * A machine as the server's list names it (`MachineStatus`). `asks`: its deletion waits for the person's answer.
 * `shortName`: its name in addresses, which stays if the person renames the machine. An older server does not send it.
 * `web`: the form of its web addresses, such as `https://{port}--dev-box.apps.example.com`, which is missing if the
 * server has none.
 */
export type NamedMachine = {
  id: string;
  name: string;
  asks?: boolean;
  shortName?: string;
  setup?: Setup | null;
  web?: string;
};

type Events = {
  connection(connection: Connection): void;
  /** The server has another version of the app, which this command installs, or null if it has the same one. */
  appUpdate(update: AppUpdate | null): void;
  /** Gets the list of machines, now and after each change, in the order in which the person added them. */
  machines(machines: NamedMachine[]): void;
  /** The server has a new list of this machine's sessions. */
  sessionsChanged(machine: string): void;
  /** The same for the plugins. */
  plugins(plugins: Plugin[]): void;
  /** The same for what the agents ask the person for. */
  pluginRequests(requests: PluginRequest[]): void;
  /** The same for the projects. */
  projects(projects: Project[]): void;
  /** The same for the projects that agents ask the person to put on a machine. */
  projectRequests(requests: ProjectRequest[]): void;
  /** The server part of a plugin has sent this value, or its machine part on this machine. */
  pluginUpdate(plugin: string, value: unknown, machine: string | null): void;
};

/**
 * The app's sign-in and its connections to the server. The control connection shows that the server speaks the app's
 * version, and brings the lists of machines, plugins and projects. Each machine has one more (`linkTo`), which the server joins to
 * the machine's runner.
 *
 * The app's token opens all of the person's machines. It stays in here, in the file and in the headers of the requests:
 * no event and no error has it.
 */
export class ServerLink {
  private options: Options;
  private events: Events;
  connection: Connection = { state: "connecting", error: null };
  /** The last `appUpdate`. */
  appUpdate: AppUpdate | null = null;
  /** Ends the connections and the tries. Null while there are none. */
  private connections: AbortController | null = null;
  /** The token that the connections use. */
  private token: string | null = null;
  /** Connect to the machines' runners. The app does so once it knows that the server speaks its version. */
  private links = new Set<(token: string, signal: AbortSignal) => void>();
  private reached = false;
  private signingIn: SignIn | null = null;
  /** The newest list of plugins, or null until the server has sent one. */
  plugins: Plugin[] | null = null;
  /** The same for the projects. */
  projects: Project[] | null = null;
  /** The newest list of what the agents ask the person for. */
  pluginRequests: PluginRequest[] = [];
  projectRequests: ProjectRequest[] = [];
  /** Ends with the control connection, and the requests that would otherwise wait for a lost network end too. */
  private control: AbortSignal = AbortSignal.abort();

  constructor(options: Options, events: Events) {
    this.options = options;
    this.events = events;
  }

  start(): void {
    const token = this.savedToken();
    if (token) this.connect(token);
    else this.signedOut(null);
  }

  stop(): void {
    this.connections?.abort();
    this.connections = null;
    this.token = null;
    this.reached = false;
    this.signingIn?.stop();
    this.signingIn = null;
  }

  /** The server's address, which also gives out the installers. */
  get server(): string {
    return this.options.server;
  }

  /**
   * Sends one of the requests in server/docs/protocol.md. It goes on if the connections end, as after the app removed
   * itself. The server has `limit` milliseconds for its answer.
   */
  async request(method: string, path: string, body?: object, limit?: number): Promise<unknown> {
    if (!this.token) throw new Error("The app is not signed in.");
    const headers = { ...bearer(this.token), "Content-Type": "application/json" };
    return ask(this.address("http", path), { method, headers, ...(body && { body: JSON.stringify(body) }) }, limit);
  }

  /**
   * The code of a plugin's build. It tries again after each failure, since the page asks only once for each build, and
   * gives up once the list has another build.
   */
  async pluginCode(plugin: string, hash: string): Promise<Buffer> {
    for (let failures = 0; ; failures++) {
      if (!this.plugins?.some((m) => m.id === plugin && m.hash === hash))
        throw new Error("the plugin has changed or is gone");
      try {
        if (!this.token) throw new Error("The app is not signed in.");
        const address = this.address("http", `/api/plugins/${encodeURIComponent(plugin)}/${hash}`);
        return await fetchBytes(address, { headers: bearer(this.token), signal: this.control });
      } catch (e) {
        console.error(`The code of the plugin ${plugin} did not come:`, explain(e as Error));
      }
      await wait(RETRY_MS[Math.min(failures, RETRY_MS.length - 1)]);
    }
  }

  // ---------------------------------------------------------------- the sign-in

  /** Opens the server's login page in the browser. The code comes back from there through `opened`. */
  async signIn(): Promise<void> {
    if (this.connections) return;
    this.stop();
    const { server, name, openBrowser } = this.options;
    const signIn = new SignIn(server);
    this.signingIn = signIn;
    this.signedOut(null);
    try {
      await openBrowser(signIn.address(name));
    } catch (e) {
      if (this.signingIn === signIn) this.endSignIn(`The sign-in could not start: ${(e as Error).message}`);
    }
  }

  /**
   * The browser has opened the app with this address. Any page can do that, and the code can belong to a sign-in that
   * somebody else has started. So the app goes on waiting after a code that does not work. An app that does not wait
   * sends the code too, with a verifier that cannot fit: the code is then used up, and no plugin can talk the person into
   * handing it over.
   */
  async opened(address: string): Promise<void> {
    const code = codeIn(address);
    if (!code) return;
    const signIn = this.signingIn ?? new SignIn(this.options.server);
    try {
      const answer = await signIn.exchange(code);
      if (this.signingIn === signIn) this.signedIn((answer as { token?: unknown } | null)?.token);
    } catch (e) {
      if (this.signingIn === signIn) this.signedOut((e as Error).message);
    }
  }

  endSignIn(problem: string | null = null): void {
    if (!this.signingIn) return;
    this.stop();
    this.signedOut(problem);
  }

  private signedIn(token: unknown): void {
    if (!isToken(token)) throw new Error("The address does not answer like a server of Hyperspanner.");
    writePrivate(this.options.tokenFile, JSON.stringify({ server: this.options.server, token }));
    this.stop();
    this.connect(token);
  }

  private signedOut(problem: string | null): void {
    const signingIn = this.signingIn !== null;
    this.setConnection({ state: "signed-out", server: this.options.server, signingIn, problem });
  }

  /** The token goes only to the server that gave it out. */
  private savedToken(): string | null {
    try {
      const { server, token } = JSON.parse(readFileSync(this.options.tokenFile, "utf8"));
      return server === this.options.server && isToken(token) ? token : null;
    } catch {
      return null; // there is none, or the file is damaged: a new sign-in replaces it
    }
  }

  // ---------------------------------------------------------------- the connections

  private connect(token: string): void {
    const connections = new AbortController();
    this.connections = connections;
    this.token = token;
    const { signal } = connections;
    this.setConnection({ state: "connecting", error: null });
    const control = (works: () => void) => {
      const open = new AbortController();
      this.control = open.signal;
      return holdOpen(this.address("ws", "/api/app/control"), token, signal, {
        message: (data) => {
          const rec = parse(data.toString());
          if (rec?.t === "plugins") {
            this.plugins = rec.plugins as Plugin[];
            this.events.plugins(this.plugins);
          }
          if (rec?.t === "requests") {
            this.pluginRequests = (rec.requests as PluginRequest[]).map((q) =>
              q.folder === undefined ? q : { ...q, title: q.title ?? "", session: appSessionId(q.machine, q.session) },
            );
            this.events.pluginRequests(this.pluginRequests);
          }
          if (rec?.t === "project_requests") {
            this.projectRequests = (rec.project_requests as ProjectRequest[]).map((q) => ({
              ...q,
              by: { ...q.by, session: appSessionId(q.by.machine, q.by.session) },
            }));
            this.events.projectRequests(this.projectRequests);
          }
          if (rec?.t === "projects") {
            this.projects = rec.projects as Project[];
            this.events.projects(this.projects);
          }
          if (rec?.t === "plugin_update")
            this.events.pluginUpdate(String(rec.plugin), rec.value, rec.machine ? String(rec.machine) : null);
          if (rec?.t === "sessions_changed") this.events.sessionsChanged(String(rec.machine));
          if (rec?.t === "machines") this.events.machines(rec.machines as NamedMachine[]);
          if (rec?.t !== "welcome") return;
          if (rec.v !== SERVER_VERSION) {
            const versions = { version: Number(rec.v), app: SERVER_VERSION };
            this.stop();
            const install = appInstallCommand(this.options.server);
            this.setConnection({ state: "wrong-version", ...versions, appInstallCommand: install });
            return;
          }
          works();
          const { version } = this.options;
          const differs = version !== "dev" && rec.version !== version;
          this.appUpdate = differs
            ? { version: String(rec.version), command: appInstallCommand(this.options.server) }
            : null;
          this.events.appUpdate(this.appUpdate);
          this.setConnection({ state: "connected" });
          if (this.reached) return;
          this.reached = true;
          for (const connect of this.links) connect(token, signal);
        },
      }).finally(() => open.abort());
    };
    void this.keepTrying(signal, control, (e) => {
      this.setConnection({ state: "connecting", error: explain(e) });
    });
  }

  private setConnection(connection: Connection): void {
    this.connection = connection;
    this.events.connection(connection);
  }

  /** The connection to the runner of this machine. It stands while the app is signed in, each time anew. */
  linkTo(machine: string, events: LinkEvents): Link {
    const ended = new AbortController();
    let toRunner: ((data: string) => void) | null = null;
    const pause = { end: () => {} };
    const connect = (token: string, signedIn: AbortSignal) => {
      const signal = AbortSignal.any([signedIn, ended.signal]);
      const address = this.address("ws", `/api/machines/${encodeURIComponent(machine)}/connect`);
      let wake = false;
      const reach = (works: () => void) => {
        wake = events.wakes();
        const framer = recordFramer((rec) => {
          works();
          if (!signal.aborted) events.record(rec); // one message can hold several, and the first can end the link
        });
        return holdOpen(wake ? `${address}?wake=true` : address, token, signal, {
          open: (send) => {
            toRunner = send;
          },
          message: (data) => framer.push(data),
        }).finally(() => {
          toRunner = null;
        });
      };
      const failed = (e: Error) => {
        const code = e instanceof Refused ? e.code : "";
        if (code === WAKING) {
          events.down({ state: "waking" });
          return WAKING_MS;
        }
        if (code === UPDATING) events.down({ state: "updating" });
        else if (code === ASLEEP) {
          events.down({ state: "asleep" });
          if (events.wakes()) return RETRY_MS[0];
        } else events.down({ state: "connecting", error: explain(e) }, wake && code === NOT_CONNECTED);
      };
      void this.keepTrying(signal, reach, failed, pause).then(() => {
        if (!ended.signal.aborted) events.down({ state: "connecting", error: null }); // until the next sign-in
      });
    };
    return {
      start: () => {
        this.links.add(connect);
        if (this.reached && this.token && this.connections) connect(this.token, this.connections.signal);
      },
      stop: () => {
        this.links.delete(connect);
        ended.abort();
      },
      hurry: () => pause.end(),
      send: (rec) => toRunner?.(`${JSON.stringify(rec)}\n`),
    };
  }

  /**
   * Opens a connection to an `sshd` on this machine, which lets in this public key, and hands it to `use`. It wakes the
   * machine, and waits until that one has started. Returns once the connection has ended, and fails if there was none.
   */
  async openSSH(machine: string, key: string, gone: AbortSignal, use: (stream: Duplex) => void): Promise<void> {
    if (this.connection.state === "wrong-version")
      throw new Error("Your server needs another version of the app. The app shows the command that installs it.");
    if (!this.token || !this.connections) throw new Error("The app is not signed in.");
    const { token } = this;
    const signal = AbortSignal.any([this.connections.signal, gone]);
    const query = new URLSearchParams({ key, wake: "true" });
    const address = this.address("ws", `/api/machines/${encodeURIComponent(machine)}/ssh?${query}`);
    let opened = false;
    const open = (_: unknown, ws: WebSocket) => {
      opened = true;
      use(createWebSocketStream(ws).on("error", () => {})); // it ends then, which is all that matters
    };
    for (const end = Date.now() + STARTS_MS; ; ) {
      try {
        await holdOpen(address, token, signal, { open });
      } catch (e) {
        if (opened) return;
        const starts = e instanceof Refused && [WAKING, ASLEEP, UPDATING].includes(e.code) && Date.now() < end;
        if (!starts) throw new Error(explain(e as Error));
      }
      await wait(WAKING_MS, null, { signal });
    }
  }

  /**
   * Connects, now and again each time after the connection has ended, until `signal` ends. `failed` can return the wait
   * before the next try, and `pause.end` ends it.
   */
  private async keepTrying(
    signal: AbortSignal,
    connect: (works: () => void) => Promise<never>,
    // biome-ignore lint/suspicious/noConfusingVoidType: most failures leave the wait to this function
    failed: (e: Error) => number | undefined | void,
    pause = { end: () => {} },
  ): Promise<void> {
    let failures = 0;
    const works = () => {
      failures = 0;
    };
    while (!signal.aborted) {
      let ms: number | undefined;
      try {
        await connect(works);
      } catch (e) {
        if (signal.aborted) return;
        if (e instanceof Refused && DEAD_TOKEN.includes(e.code)) return this.forgetToken(e.message);
        ms = failed(e as Error) ?? undefined;
      }
      const ended = new AbortController();
      pause.end = () => ended.abort();
      ms ??= RETRY_MS[Math.min(failures++, RETRY_MS.length - 1)];
      await wait(ms, null, { signal: AbortSignal.any([signal, ended.signal]) }).catch(() => {});
    }
  }

  private forgetToken(why: string): void {
    this.stop();
    rmSync(this.options.tokenFile, { force: true });
    this.signedOut(why);
  }

  private address(protocol: "http" | "ws", path: string): string {
    return this.options.server.replace(/^http/, protocol) + path;
  }
}

type Parsed = Partial<
  Record<
    | "t"
    | "v"
    | "version"
    | "machine"
    | "machines"
    | "plugins"
    | "requests"
    | "plugin"
    | "projects"
    | "project_requests"
    | "value",
    unknown
  >
>;

function parse(text: string): Parsed | null {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}
