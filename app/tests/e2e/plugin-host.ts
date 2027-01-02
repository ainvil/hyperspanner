import { join } from "node:path";
import type { Machine } from "./machine.ts";
import { startProgram } from "./program.ts";
import type { TestServer } from "./server.ts";

/** Starts a plugin host for the person, as its container does, and returns what stops it. `more`: variables for the server parts. */
export function startPluginHost(m: Machine, s: TestServer, more: Record<string, string> = {}): () => Promise<unknown> {
  const token = "the-token-of-a-plugin-host";
  s.sql(`INSERT INTO plugin_hosts (owner, token_hash, token_expires)
    SELECT id, sha256('${token}'), now() + interval '1 hour' FROM people`);
  const program = join(process.env.PROGRAMS ?? "", "hyperspanner-runner");
  const args = ["plugins", "--state-dir", join(m.home, "plugin-host"), "--node", process.execPath];
  const env = { ...more, HYPERSPANNER_PUBLIC_URL: s.runnerAddress, HYPERSPANNER_PLUGIN_HOST_TOKEN: token };
  return startProgram(program, args, { env, stderr: "ignore" }).stop;
}
