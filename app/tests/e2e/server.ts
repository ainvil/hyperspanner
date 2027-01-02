// A real server with a database of its own, behind two networks: one to the app and one to the runner.

import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { join } from "node:path";
import { setTimeout as wait } from "node:timers/promises";
import type { Page } from "@playwright/test";
import { codeIn, SignIn } from "../../src/main/signin.ts";
import { ownPort } from "./port.ts";
import { startProgram } from "./program.ts";
import { Network } from "./proxy.ts";

export class TestServer {
  private program: { stop(): Promise<unknown> } | null = null;
  private env: Record<string, string>;
  private readonly database = `test_${randomUUID().replaceAll("-", "")}`;
  readonly toApp: Network;
  readonly toRunner: Network;
  /** Those of `newNetwork`. */
  private networks: Network[] = [];
  /** The server's address for the app and the browser. */
  readonly address: string;
  /** The same for the runner. */
  readonly runnerAddress: string;
  /** The port on which the server itself listens, without a network in between. */
  readonly port: number;
  private readonly releasePort: () => void;

  private constructor(
    { port, release }: Awaited<ReturnType<typeof ownPort>>,
    toApp: Network,
    toRunner: Network,
    address: string,
    runnerAddress: string,
    backend?: string,
  ) {
    this.toApp = toApp;
    this.toRunner = toRunner;
    this.address = address;
    this.runnerAddress = runnerAddress;
    this.port = port;
    this.releasePort = release;
    const { database } = this;
    const container = process.env.POSTGRES_CONTAINER ?? "";
    execFileSync("docker", ["exec", container, "createdb", "--username", "postgres", database]);
    this.env = {
      HYPERSPANNER_LISTEN: `127.0.0.1:${port}`,
      HYPERSPANNER_PUBLIC_URL: address,
      HYPERSPANNER_WEB_URL: `http://*.apps.localhost:${new URL(address).port}`,
      HYPERSPANNER_DATABASE_URL: `${process.env.POSTGRES_URL}/${database}`,
      HYPERSPANNER_OIDC_ISSUER: process.env.OIDC_ISSUER ?? "",
      HYPERSPANNER_OIDC_CLIENT_ID: "hyperspanner",
      HYPERSPANNER_OIDC_CLIENT_SECRET: process.env.OIDC_SECRET ?? "",
      HYPERSPANNER_OIDC_SCOPES: "openid",
      HYPERSPANNER_ALLOWED_SUBS: "ada",
      ...(backend && {
        HYPERSPANNER_BACKEND: join(process.env.PROGRAMS ?? "", "fake-backend"),
        FAKE_BACKEND_DIR: backend,
      }),
    };
  }

  /** `backend`: the folder of the fake backend (server/tests/fake-backend), with which the server creates machines. */
  static async create(backend?: string): Promise<TestServer> {
    const own = await ownPort();
    const toApp = new Network(own.port);
    const toRunner = new Network(own.port);
    const server = new TestServer(own, toApp, toRunner, await toApp.listen(), await toRunner.listen(), backend);
    await server.start();
    return server;
  }

  /** One more network to the server, for a runner that a test cuts off alone. */
  async newNetwork(): Promise<{ network: Network; address: string }> {
    const network = new Network(this.port);
    this.networks.push(network);
    return { network, address: await network.listen() };
  }

  async start(): Promise<void> {
    const program = join(process.env.PROGRAMS ?? "", "hyperspanner-server");
    const started = startProgram(program, [], { env: this.env, stderr: "pipe" });
    this.program = started;
    let log = "";
    let ended = false;
    started.stderr?.setEncoding("utf8");
    started.stderr?.on("data", (text: string) => {
      log = (log + text).slice(-2000);
    });
    // The shell around the server does not hold this pipe, so it closes with the server.
    started.stderr?.on("end", () => {
      ended = true;
    });
    for (let tries = 0; ; tries++) {
      const healthy = await fetch(`http://${this.env.HYPERSPANNER_LISTEN}/health`).then(
        (res) => res.ok,
        () => false,
      );
      if (ended) throw new Error(`The server has ended:\n${log}`);
      if (healthy) return;
      if (tries === 100) throw new Error(`The server does not start:\n${log}`);
      await wait(100);
    }
  }

  /** Starts the server anew, with this variable too. */
  async restartWith(name: string, value: string): Promise<void> {
    await this.stop();
    this.env[name] = value;
    await this.start();
  }

  /** The address of a web server on this port of a machine with this short name. A browser finds such a name on its own computer. */
  webAddress(machine: string, port: number): string {
    return `http://${port}--${machine}.apps.localhost:${new URL(this.address).port}`;
  }

  /** Changes the server's database. */
  sql(text: string): void {
    const psql = ["psql", "--username", "postgres", "--dbname", this.database, "--set", "ON_ERROR_STOP=1"];
    execFileSync("docker", ["exec", "--interactive", process.env.POSTGRES_CONTAINER ?? "", ...psql], { input: text });
  }

  async stop(): Promise<void> {
    const { program } = this;
    this.program = null;
    await program?.stop();
  }

  async end(): Promise<void> {
    await this.stop();
    this.releasePort();
    this.toApp.close();
    this.toRunner.close();
    for (const network of this.networks) network.close();
  }

  /**
   * What a person does in the browser after it has opened this address. Returns the address with which the last page
   * opens the app, or the empty text if the server refuses the sign-in.
   */
  async signIn(address: string): Promise<string> {
    let cookie = "";
    const go = async (url: string, form?: Record<string, string>) => {
      const res = await fetch(url, {
        redirect: "manual",
        headers: { Cookie: cookie, ...(form && { Origin: new URL(url).origin }) },
        ...(form && { method: "POST", body: new URLSearchParams(form) }),
      });
      cookie = res.headers.get("set-cookie")?.split(";")[0] ?? cookie;
      return { next: res.headers.get("location") ?? "", page: await res.text() };
    };
    const login = await go(address);
    if (!login.next) return "";
    const provider = await go(login.next, { sub: "ada" });
    const { page } = await go(provider.next);
    const secret = /name="secret" value="([^"]+)"/.exec(page)?.[1] ?? "";
    const confirmed = await go(new URL("/login/confirm", address).href, { secret });
    // The server does not send the browser on. If it did, the code would go to whoever listens there.
    const last = confirmed.next ? await go(confirmed.next) : confirmed;
    return /href="(hyperspanner:[^"]+)"/.exec(last.page)?.[1] ?? "";
  }

  /** Signs in an app without a window, and returns its token. */
  async signInApp(): Promise<string> {
    const signIn = new SignIn(this.address);
    const code = codeIn(await this.signIn(signIn.address("Ada's Mac")));
    return ((await signIn.exchange(code ?? "")) as { token: string }).token;
  }

  /** Sends a request with the app's token. */
  async ask(token: string, method: string, path: string, body?: object): Promise<unknown> {
    const res = await fetch(this.address + path, {
      method,
      headers: { Authorization: `Bearer ${token}` },
      ...(body && { body: JSON.stringify(body) }),
    });
    if (!res.ok) throw new Error(await res.text());
    return res.status === 204 ? null : res.json();
  }
}

/** Opens the server's pages in a browser. */
export async function signInOnPage(page: Page, server: TestServer, sub = "ada"): Promise<void> {
  await page.goto(server.address);
  await page.getByRole("link", { name: "Sign in" }).click();
  await page.getByLabel("sub").fill(sub);
  await page.getByRole("button", { name: "Sign in" }).click();
}
