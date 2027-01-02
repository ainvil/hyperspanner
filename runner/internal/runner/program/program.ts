// The module `hyperspanner/program`, which the server part of a plugin imports from.

import { ask } from "./host.ts";

/** The entry function of the server part, which its file exports as the default. It runs once after each start. */
export type Program = () => void | Promise<void>;

/**
 * Returns a token with which another service, such as OpenBao, can check that it speaks with a server part of this person's plugins.
 * The audience is the name that this service expects in a token for it, such as its address. The token is valid for five minutes.
 */
export async function identity(audience: string): Promise<string> {
  // The plugin host would not see another request as one, and never answer.
  if (typeof audience !== "string" || audience.length > 1000) {
    throw new Error("The receiver of the token has to be a text of at most 1000 characters.");
  }
  return ask({ t: "identity", audience });
}
