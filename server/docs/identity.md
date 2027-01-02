# Log in to other services without a stored secret

The server can sign a token that says which machine asks, or that a server part of your plugins asks.
A service such as [OpenBao](https://openbao.org) or Vault checks the signature with the server's public key, and its own rules say what may be read with the token.
So neither a machine nor the plugin host has to store a secret for that service, and Hyperspanner does not hold one either.

## Set it up on the server

1. Make a private key:

   ```sh
   openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out identity.pem
   ```

2. Give the server the file, and name its path in the variable `HYPERSPANNER_IDENTITY_KEY_FILE`.
   [Deploy the server](deploy/README.md#a-signed-identity) says how with Docker Compose and on Kubernetes.
3. Check that `https://hyperspanner.example.com/.well-known/openid-configuration` answers, with your server's name.

Keep the key as safe as the secrets that it leads to: whoever has it can sign a token for any of your machines.
It is not in the database, so a backup of the database does not have it.
To replace the key, replace the file and start the server again.
OpenBao fetches the new public key once it gets a token that the new key has signed.
Until then, it goes on to accept the old key, so log in once after the change, above all if somebody else had the old key.

## Set up OpenBao

OpenBao has to reach the server at its public address.
Vault has the same kind of login, but our tests cover only OpenBao.

First, have OpenBao accept the tokens of your server:

<!-- A test runs the commands of this page. -->

```sh
bao auth enable -path=hyperspanner jwt
bao write auth/hyperspanner/config \
  oidc_discovery_url=https://hyperspanner.example.com \
  bound_issuer=https://hyperspanner.example.com
```

Then allow one machine to read one secret.
The page of the machine on your server shows its identity, which starts with `machine:`:

```sh
bao policy write devbox - <<END
path "secret/data/devbox" { capabilities = ["read"] }
END
bao write auth/hyperspanner/role/devbox role_type=jwt user_claim=sub \
  bound_audiences=https://openbao.example.com \
  bound_subject=machine:<ID> \
  token_policies=devbox token_ttl=12h
```

For the server parts of your plugins, the page “Plugin host” shows the identity, which starts with `plugins:`:

```sh
bao policy write plugins - <<END
path "secret/data/plugins" { capabilities = ["read"] }
END
bao write auth/hyperspanner/role/plugins role_type=jwt user_claim=sub \
  bound_audiences=https://openbao.example.com \
  bound_subject=plugins:<ID> \
  token_policies=plugins token_ttl=1h
```

### A rule for a project

The token of a machine also names the projects on the machine, and its owner.
So one role is enough for a project, and it also holds for the next machine of the project.
The page of each of your machines shows the ID of its owner, which is you:

```sh
bao policy write shop - <<END
path "secret/data/shop" { capabilities = ["read"] }
END
bao write auth/hyperspanner/role/shop - <<END
{
  "role_type": "jwt",
  "user_claim": "sub",
  "bound_audiences": "https://openbao.example.com",
  "bound_claims": { "owner": "<ID>", "projects": "shop" },
  "token_policies": "shop",
  "token_ttl": "1h"
}
END
```

The role is written as JSON here, since `bao` takes `bound_claims` only in this form.
The claim `projects` is a list, and OpenBao accepts the login if one of its names is `shop`.
With a list in the role, such as `["shop", "blog"]`, one of these projects is enough.

### What each role needs

**Always set `bound_audiences`, and either `bound_subject` or both of the claims `owner` and `projects`:**

- Without the subject or the owner, the machines of every person on your server can log in with the role.
  Another person can have a project with the same name as yours.
- The audience is the receiver of the token. Choose a name that only this service has, such as its address.
  A service that gets a token could otherwise use it itself, to log in to another one that expects the same name.

## Use it on a machine

This command prints a token, which is valid for five minutes:

```sh
hyperspanner-runner identity --audience https://openbao.example.com
```

It is meant for a login right away, whose result then lasts longer, such as the 12 hours above.

To log in before each start of pi, use the script [`start`](../../runner/docs/examples/openbao/start), which [the docs on scripts](../../runner/docs/scripts.md) explain.
The session's commands then have the variable `BAO_TOKEN`, and Hyperspanner does not save it.

### In the script `setup` of a project

This script logs in with the role of the project, and keeps a secret in a file that only your user can read:

```sh
#!/bin/sh
set -eu
export BAO_ADDR=https://openbao.example.com

identity=$("$HOME/.local/bin/hyperspanner-runner" identity --audience https://openbao.example.com)

# Over the input, since other users can see the arguments of a program.
BAO_TOKEN=$(printf %s "$identity" | bao write -field=token auth/hyperspanner/login role=shop jwt=-)
export BAO_TOKEN

umask 077
mkdir -p "$HOME/.config/shop"
bao kv get -field=token secret/shop >"$HOME/.config/shop/token"
```

It needs the program `bao`, and must not print the secret.
The [example with Ansible](../../runner/docs/projects.md#examples) does the same in a playbook.

## Use it in a plugin

The server part of a plugin gets a token from the function `identity`:

```ts
import { identity, type Program } from "hyperspanner/program";

const OPENBAO = "https://openbao.example.com";

async function readSecret(): Promise<string> {
  const login = await fetch(`${OPENBAO}/v1/auth/hyperspanner/login`, {
    method: "POST",
    body: JSON.stringify({ role: "plugins", jwt: await identity(OPENBAO) }),
  });
  if (!login.ok) throw new Error(`OpenBao refuses the login: ${login.status}`);
  const { auth } = await login.json();
  const secret = await fetch(`${OPENBAO}/v1/secret/data/plugins`, { headers: { "X-Vault-Token": auth.client_token } });
  if (!secret.ok) throw new Error(`OpenBao refuses the secret: ${secret.status}`);
  return (await secret.json()).data.data.token;
}

export default (async () => {
  const token = await readSecret();
  console.log(`The secret has ${token.length} characters.`);
}) satisfies Program;
```

In the machine part of a plugin, `identity` returns a token with the identity of its machine.

## What an identity is worth

- **All programs of your user on a machine can get the machine's identity,** and so can every agent there.
  So allow a machine only what each of them may read.
- **All programs on a machine can read the secrets of all projects there,** since they run as the same user.
  A project that must be kept apart needs a machine of its own.
- **A machine that may reach your others can get their identities too,** since its agents can start a session there.
- **The identity belongs to the machine's entry on the server.**
  If you get a new command for the machine and run it on another computer, that one has the identity from then on.
- **If you take a project off its machine,** the machine's new tokens do not name the project any more.
  What the machine has already stays valid: a token as below, a login as long as the role says, and a secret that a script has saved until you change the secret.
- **All server parts share one identity.**
  They run side by side and can read the key of the plugin host, so each can do what any other can.
  Allow `plugins:<ID>` only what every server part may read.
- **Each person has their own `plugins:<ID>`,** so the plugins of another person on your server cannot use yours.
- **Removing a machine takes effect at once for new tokens.**
  A token from before is valid until its five minutes are over, and OpenBao accepts it for one more minute by default.
  A login that has worked already lasts as long as OpenBao says, so revoke it there.

## The token

The token is a JWT, signed with RS256:

| Claim      | What it holds                                                                     |
| ---------- | --------------------------------------------------------------------------------- |
| `iss`      | The server's public address, without a slash at its end                           |
| `aud`      | The receiver, as the program has named it                                         |
| `sub`      | `machine:<the machine's ID>`, or `plugins:<the person's ID>` for the server parts |
| `owner`    | Only for a machine: the ID of the person it belongs to                            |
| `projects` | Only for a machine with projects: the list of their names                         |
| `iat`      | The time at which the server has signed it                                        |
| `exp`      | Five minutes later                                                                |

The server has its public key at `/.well-known/jwks.json`.
At `/.well-known/openid-configuration`, it says so with the fields of [OpenID Connect Discovery](https://openid.net/specs/openid-connect-discovery-1_0.html), without the addresses for a sign-in, which it does not offer.
A service can also take the second address alone, which OpenBao calls `jwks_url`.
