import { readFileSync } from "node:fs";

/** What the person runs on the Mac to install the app that belongs to the server at this address. */
export const appInstallCommand = (server: string) => `curl -fsSL '${server}/install.sh' | sh`;

/** The same on a machine, for its runner. With a token, the machine joins the server. Without one, it stays as it is. */
export const runnerInstallCommand = (server: string, token?: string) =>
  `curl -fsSL '${server}/install-runner.sh' | ${token ? `HYPERSPANNER_TOKEN=${token} ` : ""}sh`;

/**
 * Returns the server's address, or throws a text for the person if the settings file does not have one.
 * HYPERSPANNER_SERVER replaces the file.
 */
export function readSettings(settingsFile: string, env: NodeJS.ProcessEnv = process.env): string {
  if (env.HYPERSPANNER_SERVER) return serverAddress(env.HYPERSPANNER_SERVER);
  let text: string;
  try {
    text = readFileSync(settingsFile, "utf8");
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") throw new Error("The settings file does not exist yet.");
    throw e;
  }
  let settings: { server?: unknown; machine?: unknown } | null;
  try {
    settings = JSON.parse(text);
  } catch (e) {
    throw new Error(`The settings file is not valid JSON: ${(e as Error).message}`);
  }
  const { server, machine } = settings ?? {};
  if (server !== undefined) return serverAddress(server);
  if (machine !== undefined)
    throw new Error(
      "The settings file names a machine for SSH, which the app does not use any more. It needs a server.",
    );
  throw new Error('The settings file has no "server".');
}

/** Whether a token or a login can go there: over https://, or http:// on this computer. */
export function takesSecrets({ protocol, hostname }: URL): boolean {
  return protocol === "https:" || (protocol === "http:" && /^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/.test(hostname));
}

/** Takes only an address to which the token can go, as `ParseAddress` in internal/wire/wire.go does for the runner. */
function serverAddress(value: unknown): string {
  const url = typeof value === "string" ? URL.parse(value) : null;
  if (!url || !takesSecrets(url))
    throw new Error("The server's address has to start with https://, or be an http:// one of this computer.");
  if (url.href !== `${url.origin}/`) throw new Error("The server's address cannot have more than a host and a port.");
  // It stands in commands for a shell, in quotes.
  if (!/^[\w.:[\]-]+$/.test(url.host))
    throw new Error("The host in the server's address can only have letters, digits, dots, - and _.");
  return url.origin;
}
