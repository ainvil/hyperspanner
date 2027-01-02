// Reads a secret from OpenBao, with the signed identity of your plugins in place of a stored token.
// Another plugin can take this file as it is. The page server/docs/identity.md says how to set up OpenBao for it.

import { identity } from "hyperspanner/program";

/** The role from that page. */
const ROLE = "plugins";

/** Returns the fields of a secret, such as the one at `secret/data/plugins`. Keep them in a variable only. */
export async function readSecret(path: string): Promise<Record<string, string>> {
  const address = process.env.BAO_ADDR?.replace(/\/+$/, "");
  if (!address) throw new Error("The plugin host has no variable BAO_ADDR with the address of OpenBao.");
  // OpenBao's address is also the receiver of the token, which the role calls `bound_audiences`.
  const login = await ask(`${address}/v1/auth/hyperspanner/login`, {
    method: "POST",
    body: JSON.stringify({ role: ROLE, jwt: await identity(address) }),
  });
  if (!login.ok) throw new Error(`OpenBao refuses the login: ${login.status}`);
  const { auth } = (await login.json()) as { auth: { client_token: string } };
  const secret = await ask(`${address}/v1/${path}`, { headers: { "X-Vault-Token": auth.client_token } });
  if (!secret.ok) throw new Error(`OpenBao does not give out ${path}: ${secret.status}`);
  const { data } = (await secret.json()) as { data: { data: Record<string, string> } };
  return data.data;
}

// An error says only what failed: it goes to the app and into the log, and an answer of OpenBao can hold a token.
async function ask(url: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, { ...init, signal: AbortSignal.timeout(10_000) });
  } catch (error) {
    const { name, cause } = error as Error & { cause?: { code?: string } };
    throw new Error(`No connection to OpenBao at ${new URL(url).host}: ${cause?.code ?? name}`);
  }
}
