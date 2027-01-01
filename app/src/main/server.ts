import { readFileSync, rmSync } from "node:fs";
import { setTimeout as wait } from "node:timers/promises";
import type { Mod } from "../shared/api.ts";
import { writePrivate } from "./files.ts";
import { type Link, type LinkEvents, RETRY_MS, recordFramer } from "./link.ts";
import { appInstallCommand } from "./settings.ts";
import { codeIn, SignIn } from "./signin.ts";
import { ask, bearer, explain, fetchBytes, holdOpen, Refused, UPDATING } from "./socket.ts";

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
  /** Gets the list of mods, now and after each change. */
  modsChanged(mods: Mod[]): void;
};

/**
 * The runner's records over a WebSocket of the server, which joins it to a machine. A second one, the control
 * connection, shows that the server speaks the app's version, and brings the list of mods.
 *
 * The app's token opens all of the person's machines. It stays in here, in the file and in the headers of the requests:
 * no event and no error has it.
 */
export class ServerLink implements Link {
  private options: Options;
  private events: LinkEvents;
  /** Ends the connections and the tries. Null while there are none. */
  private connections: AbortController | null = null;
  /** The token that the connections use. */
  private token: string | null = null;
  /**
   * The ID of the machine that the app uses until it quits. Another one must not get the requests that wait for this
   * one, nor the calls of its mods, whose code stays in the window.
   */
  private machine: string | undefined;
  private toRunner: ((data: string) => void) | null = null;
  private signingIn: SignIn | null = null;
  /** The newest list of mods, or null until the server has sent one. */
  mods: Mod[] | null = null;
  /** Ends with the control connection, and the requests that would otherwise wait for a lost network end too. */
  private control: AbortSignal = AbortSignal.abort();

  constructor(options: Options, events: LinkEvents) {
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
    this.signingIn?.stop();
    this.signingIn = null;
  }

  send(rec: object): void {
    this.toRunner?.(`${JSON.stringify(rec)}\n`);
  }

  /** The server's address, which also gives out the installers. */
  get server(): string {
    return this.options.server;
  }

  /** Sends one of the requests in server/docs/protocol.md. It goes on if the connections end, as after the app removed itself. */
  async request(method: string, path: string, body?: object): Promise<unknown> {
    if (!this.token) throw new Error("The app is not signed in.");
    const headers = { ...bearer(this.token), "Content-Type": "application/json" };
    return ask(this.address("http", path), { method, headers, ...(body && { body: JSON.stringify(body) }) });
  }

  /**
   * The code of a mod's build. It tries again after each failure, since the page asks only once for each build, and
   * gives up once the list has another build.
   */
  async modCode(mod: string, hash: string): Promise<Buffer> {
    for (let failures = 0; ; failures++) {
      if (!this.mods?.some((m) => m.id === mod && m.hash === hash)) throw new Error("the mod has changed or is gone");
      try {
        if (!this.token) throw new Error("The app is not signed in.");
        const address = this.address("http", `/api/mods/${encodeURIComponent(mod)}/${hash}`);
        return await fetchBytes(address, { headers: bearer(this.token), signal: this.control });
      } catch (e) {
        console.error(`The code of the mod ${mod} did not come:`, explain(e as Error));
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
   * sends the code too, with a verifier that cannot fit: the code is then used up, and no mod can talk the person into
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
    this.events.down({ state: "signed-out", server: this.options.server, signingIn, problem });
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
    this.events.down({ state: "connecting", error: null });
    let reaching = false;
    const control = (works: () => void) => {
      const open = new AbortController();
      this.control = open.signal;
      return holdOpen(this.address("ws", "/api/app/control"), token, signal, {
        message: (data) => {
          const rec = parse(data.toString());
          if (rec?.t === "mods") {
            this.mods = rec.mods as Mod[];
            this.options.modsChanged(this.mods);
          }
          if (rec?.t !== "welcome") return;
          if (rec.v !== SERVER_VERSION) {
            const versions = { version: Number(rec.v), app: SERVER_VERSION };
            this.stop();
            const install = appInstallCommand(this.options.server);
            this.events.down({ state: "wrong-version", part: "server", ...versions, appInstallCommand: install });
            return;
          }
          works();
          const { version } = this.options;
          const differs = version !== "dev" && rec.version !== version;
          this.events.appUpdate(
            differs ? { version: String(rec.version), command: appInstallCommand(this.options.server) } : null,
          );
          if (reaching) return;
          reaching = true;
          void this.keepTrying(signal, (works) => this.reachMachine(token, signal, works), failed);
        },
      }).finally(() => open.abort());
    };
    const failed = (e: Error) => {
      const updating = e instanceof Refused && e.code === UPDATING;
      this.events.down(updating ? { state: "updating" } : { state: "connecting", error: explain(e) });
    };
    // Once the app reaches for the machine, only that connection says whether the app is connected.
    void this.keepTrying(signal, control, (e) => {
      if (!reaching) failed(e);
    });
  }

  /** Asks for the machines each time, since the person may have added the first one. */
  private async reachMachine(token: string, signal: AbortSignal, works: () => void): Promise<never> {
    const list = await ask(this.address("http", "/api/machines"), { headers: bearer(token), signal });
    const machines = (list as { machines?: { id: string }[] } | null)?.machines ?? [];
    this.machine ??= machines[0]?.id;
    if (!this.machine) throw new Error("The server has no machine yet. Add one in the panel.");
    if (!machines.some((m) => m.id === this.machine))
      throw new Error("The machine was removed on the server. To use another one, quit the app and open it again.");
    const framer = recordFramer((rec) => {
      works();
      if (!signal.aborted) this.events.record(rec); // one message can hold several, and the first can end the link
    });
    const address = this.address("ws", `/api/machines/${encodeURIComponent(this.machine)}/connect`);
    return holdOpen(address, token, signal, {
      open: (send) => {
        this.toRunner = send;
      },
      message: (data) => framer.push(data),
    }).finally(() => {
      this.toRunner = null;
    });
  }

  /** Connects, now and again each time after the connection has ended, until `signal` ends. */
  private async keepTrying(
    signal: AbortSignal,
    connect: (works: () => void) => Promise<never>,
    failed: (e: Error) => void,
  ): Promise<void> {
    let failures = 0;
    const works = () => {
      failures = 0;
    };
    while (!signal.aborted) {
      try {
        await connect(works);
      } catch (e) {
        if (signal.aborted) return;
        if (e instanceof Refused && DEAD_TOKEN.includes(e.code)) return this.forgetToken(e.message);
        failed(e as Error);
      }
      await wait(RETRY_MS[Math.min(failures++, RETRY_MS.length - 1)], null, { signal }).catch(() => {});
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

function parse(text: string): { t?: unknown; v?: unknown; version?: unknown; mods?: unknown } | null {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}
