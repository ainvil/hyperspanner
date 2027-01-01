# Protocol of the server (version 1)

The contract between the server, the apps and the runners.
The server speaks plain HTTP, and whatever stands in front of it, such as an ingress, adds TLS.
An app and a runner accept only an `https://` address, except for one of their own computer.

## Addresses

| Address                          | Needs                   | What it does                                                                      |
| -------------------------------- | ----------------------- | --------------------------------------------------------------------------------- |
| `GET /health`                    | nothing                 | Answers 200 if the server reaches its database, and else 503                      |
| `GET /install.sh`                | nothing                 | Gives out the app's installer                                                     |
| `GET /install-runner.sh`         | nothing                 | Gives out the runner's installer                                                  |
| `GET /release/<archive>`         | nothing                 | Gives out an [archive of the release](#the-release)                               |
| `GET /login`                     | nothing                 | Starts the [sign-in](#sign-in) in the browser                                     |
| `GET /login/callback`            | the browser's cookie    | Takes the person back from the login provider                                     |
| `POST /login/confirm`            | the cookie and a secret | Takes the person's yes                                                            |
| `POST /login/token`              | a code                  | Gives the app its token                                                           |
| `GET /api/apps`                  | an app's token          | Lists the person's signed-in apps                                                 |
| `DELETE /api/apps/<id>`          | an app's token          | Removes one of them, and ends its connections. It answers 204                     |
| `GET /api/app/control`           | an app's token          | Opens the app's [control connection](#control-connection-of-an-app)               |
| `GET /api/machines`              | an app's token          | Lists the person's [machines](#machines)                                          |
| `POST /api/machines`             | an app's token          | Adds a machine, and answers with a token for its runner                           |
| `PATCH /api/machines/<id>`       | an app's token          | Renames a machine                                                                 |
| `DELETE /api/machines/<id>`      | an app's token          | Removes a machine, and ends its connections. It answers 204                       |
| `POST /api/machines/<id>/token`  | an app's token          | Answers with a new token for the machine's runner                                 |
| `POST /api/machines/<id>/update` | an app's token          | Has the runner try a failed [update](#updates-of-a-runner) again. It answers 204  |
| `GET /api/machines/<id>/connect` | an app's token          | Opens a [connection to the machine's runner](#connection-from-an-app-to-a-runner) |
| `POST /api/runner/join`          | a machine's token       | Gives the runner its key                                                          |
| `GET /api/runner/control`        | a runner's key          | Opens the runner's [control connection](#control-connection-of-a-runner)          |
| `GET /api/runner/connect/<id>`   | a runner's key          | Opens the runner's side of a connection that an app waits for                     |

An app sends its token in a header, as in `Authorization: Bearer <token>`, and a runner its key in the same way.
The server does not look for them in an address, since logs often contain addresses.
Neither follows a redirect.

The server checks the token or key on each request and each new connection, and also whether the person is still on its list.
It repeats the check every 30 seconds while a connection is open.
An app's token ends after 90 days without use, or when the person removes the app.
An open connection counts as use.

The address `GET /api/apps` answers with the apps in the order in which they were added.
The `self` is the ID of the app that asks:

```jsonc
{
  "apps": [{ "id": "…", "name": "Ada's Mac", "created": "2027-01-01T12:00:00Z", "used": "2027-01-02T12:00:00Z" }],
  "self": "…"
}
```

### Refusals

A refusal is JSON with a code for the program and a text for the person, as in `{"code":"removed","error":"This app was removed on the server. Sign in again."}`.

| Status | Code            | Why                                                                                             |
| ------ | --------------- | ----------------------------------------------------------------------------------------------- |
| 401    | `no_token`      | The header has no token                                                                         |
| 401    | `unknown_token` | The server never gave out this token                                                            |
| 401    | `removed`       | The person removed this app or this machine                                                     |
| 401    | `expired`       | The app was not used for 90 days                                                                |
| 403    | `not_allowed`   | The person is not on the server's list                                                          |
| 401    | `no_key`        | The header has no key                                                                           |
| 401    | `unknown_key`   | No machine has this key, or a runner has joined with a newer token                              |
| 403    | `bad_code`      | The code was used already, is older than a minute, or has another verifier                      |
| 404    | `no_release`    | This server does not have a release, as one from the source                                     |
| 404    | `no_app`        | The person has no app with this ID                                                              |
| 403    | `bad_token`     | The machine's token was used already, is older than ten minutes, or was replaced by a newer one |
| 404    | `no_machine`    | The person has no machine with this ID                                                          |
| 503    | `not_connected` | The machine's runner is not connected                                                           |
| 503    | `updating`      | The machine's runner restarts, since it [updates itself](#updates-of-a-runner)                  |
| 504    | `no_answer`     | The machine's runner did not open a connection within ten seconds                               |
| 409    | `same_key`      | Another runner with the same key is connected                                                   |
| 404    | `no_call`       | No app waits for a connection with this ID to this machine                                      |
| 400    | `bad_name`      | The name of a machine is empty, too long or has invisible characters                            |
| 400    | `bad_request`   | The body of the request is not valid                                                            |
| 503    | `stopping`      | The server is stopping                                                                          |
| 500    | `failed`        | The server has a problem, such as a database that does not answer                               |

Only the codes `unknown_token`, `removed` and `expired` mean that the token will never work again.
After any other answer, the app keeps its token and tries again later.

A runner stops trying only after `removed`, until it joins a server again.
After `same_key` it tries again once a minute, and after any other answer within ten seconds.

## Sign-in

1. The app makes a PKCE pair: a random `code_verifier`, and a `code_challenge`, which is its SHA-256 in base64url without padding.
2. The app opens this address in the browser: `<server>/login?name=<name>&code_challenge=<challenge>`.
   The name tells the person's apps apart, and is by default the computer's.
   It has 1 to 100 characters, without control characters and other invisible marks.
3. The server sends the browser on to the login provider, with a PKCE pair, a `state` and a `nonce` of its own.
   It keeps these and the app's two values in a cookie, which ends after ten minutes.
4. The provider sends the browser back to `/login/callback`.
   If the person is not on the server's list, the page shows their `sub`, and the app gets no answer.
   Otherwise the page asks whether to sign in this app.
5. After the person's yes, the server's last page opens `hyperspanner://signin?code=<code>`, and has a link to it.
   The operating system hands this address to the program that is installed for it, which is the app.
6. The app sends `{"code":"<code>","code_verifier":"<verifier>"}` to `POST /login/token`.
   The code works once, and for one minute.
   It is used up even if the verifier is wrong.
7. The answer is `{"token":"<token>","app":{…}}`, with the same fields for the app as in `GET /api/apps`.

Anybody can open the login page with a PKCE pair of their own, such as a mod or a link in an answer, and the person cannot tell it from the app's.
So the code only goes to the app on the person's computer, which does not have the verifier of such a pair.
The server does not offer a port on 127.0.0.1 in its place, since an editor can forward one from another machine.
It refuses a `port` in the address of the login page, which an app from before this rule sends.

Any page in the browser can open the app's address.
If the exchange of a code fails, such as with `bad_code`, the app goes on waiting until the person ends the sign-in.
An app that does not wait for a code sends it to the server too, which uses it up.

## Machines

The address `GET /api/machines` answers with `{"machines":[Machine, …]}`, in the order in which they were added:

```jsonc
{
  "id": "…",
  "name": "devbox",
  "created": "2027-01-01T12:00:00Z",
  "connected": true,
  "sameKey": false,
  "unusedToken": false,
  "update": null // or { "version": "…", "error": "…" }
}
```

- The `sameKey` is true if the server has refused a second runner with the machine's key in the last 90 seconds.
  It ends at once if a runner joins with a new token.
- The `unusedToken` is true while a runner can still join with the machine's last token.
- The `update` is there while the runner updates itself to this version of the server, and if that failed.
  Only a failed one has an `error`, which is a text for the person.

- Adding and renaming take `{"name":"<name>"}`, with the same rules as for the name of an app.
- Both, and the request for a new token, answer with `{"machine":{…}}`.
  The first and the last have a `token` beside it, which works once and for ten minutes.
- A new token replaces one that was not used yet.
- Removing an app does not end the tokens and keys that it got for machines.
  If somebody else had the app, also renew or remove the machines.
- The machine keeps its ID and its name if a runner joins with a new token.
  The last key then stops working, and its connections end.

A runner joins in these steps:

1. The person runs the command from the app on the machine.
   The runner's installer then starts `hyperspanner-runner join <address>`, and gives it the token on its input.
2. The command passes both to the running runner, over its Unix socket.
3. The runner sends `{"token":"<token>"}` to `POST /api/runner/join`.
   The answer is `{"key":"<key>","machine":{"id":"…","name":"…"}}`.
4. The runner saves the address and the key in its state folder, and opens its control connection.

## The release

The server gives out the app, the runner and the chat host of its own commit, to anybody.
Two archives hold them:

- The app for Macs with Apple silicon is in `hyperspanner-mac-arm64.tar.gz`, as `Hyperspanner.app`.
- The runner and the chat host for Linux on x86-64 are in `hyperspanner-linux-x64.tar.gz`, with the program `hyperspanner-runner` at the top.
  Unpacked into a folder of `~/.local/share/hyperspanner`, its command `install` makes it the version that runs.

The two installers are shell scripts, in which the server has filled in its public address.
Each downloads its archive from that address, and follows no redirect.

- The app's installer also writes the address into the app's settings.
- The runner's installer takes a machine's token from the variable `HYPERSPANNER_TOKEN`, and then joins the machine.
  The token is not an argument, since other users of the machine can see those.
  Without a token, it updates the runner of a machine that has joined before, and leaves everything else as it is.

## Updates of a runner

Each runner updates itself to the server's build, also if its own one is newer, since the person may have gone back to an older server.
Only an installed runner does this, which is one that runs as the service from `~/.local/share/hyperspanner/`.

1. The server's `welcome` names its build as the `version`, and the SHA-256 of the archive for Linux as the `sha256`.
   A server without a release leaves the `sha256` out, and then no runner updates itself.
2. A runner of another build sends the record `update`.
   It downloads the archive, compares its SHA-256, and unpacks it into a new folder of `~/.local/share/hyperspanner`.
   If the download fails, it tries two more times.
3. It starts the command `hyperspanner-runner install --update=<version>` from that folder, with `systemd-run --user`.
   The command is then outside the runner's own service, whose restart ends every process in it.
4. The command has the service run the new version, and restarts it.
   The sessions go on, since each chat host runs in a scope of its own.
5. The update counts once the new runner has got the server's `welcome`.
   If that takes more than a minute, the command writes the reason to the file `update.json`, and starts the old version again.
   If the machine restarts within that minute, nothing starts the old version again, and the new one stays.
6. The old runner reads that file, and tells the server with the record `update`.
   It does not try this build again until the person asks for it in the app, which comes as the record `update` from the server.
   It does try any other build.

If the connection to the server ends during the download, the runner looks again at what the next `welcome` names.

### What must never change

An old runner has to be able to update itself to any later build.
So these stay as they are, whatever else changes:

- The address of the control connection, `GET /api/runner/control`, and how a runner shows its key there.
- The runner's `hello` and the server's `welcome`, with the fields `t`, `v`, `version` and `sha256`.
  Either can get more fields.
- The address `GET /release/hyperspanner-linux-x64.tar.gz`, which needs no key.
- The form of that archive: a tar file with gzip, and the program `hyperspanner-runner` at its top.
- The command `hyperspanner-runner install --update=<version>`, which goes back to the old version by itself.
  If the command ends and the old runner still runs, the update has failed.
- The file `update.json` in `~/.local/state/hyperspanner`, as in `{"version":"<the build that failed>","error":"<a text for the person>"}`.
  The build that failed writes it, and the old runner reads it.

## Connections

Every connection is a WebSocket.
The refusals above come as an HTTP answer in its place.

**Pings:** both ends send a ping every five seconds, also while they have other data to send.
An end gives up if nothing at all has come for 15 seconds: data, a ping and a pong all count.
It does not count the time in which it does not read, since it then cannot see what came.
So a side that reads slowly stays connected.

**The end:** if the server ends a connection by itself, the close has one of these codes.

| Code | Why                                                                                               |
| ---- | ------------------------------------------------------------------------------------------------- |
| 4001 | The token or key does not work any more. The reason is the code of the refusal, such as `removed` |
| 4004 | The person removed the machine that the app was connected to                                      |
| 1001 | The other side of the connection between an app and a runner has ended                            |
| 1008 | The runner did not say hello within ten seconds                                                   |
| 1012 | The server is stopping, such as for an update                                                     |

With 1001, the reason is `updating` if the runner restarts since it [updates itself](#updates-of-a-runner).

After any end but 4001 and 4004, the app and the runner connect again.
After 4001, the app asks the server once more, since the refusal has the text for the person.
After 4004, it uses another machine only once the person has opened it again.
The server ends a connection within half a second.
A side that has not read everything by then does not get the code.

### Control connection of an app

Each message of a control connection holds one record in JSON, with its kind in `t`.
Both sides ignore a record whose kind they do not know.

The server sends the first record:

```jsonc
{ "t": "welcome", "v": 1, "version": "…" }
```

- The `v` is the version of this protocol, `ProtocolVersion` in `server/internal/server/control.go`.
  Raise it with a change that breaks existing apps or runners.
- The `version` is the server's build.
  If the app is of another one, it shows the command that installs the server's.

An app does not send any records yet.

### Control connection of a runner

The runner sends the first record, its hello, and the server answers with its `welcome`:

```jsonc
{ "t": "hello", "v": 1, "version": "…" }   // from the runner: the version of this protocol and its build
{ "t": "welcome", "v": 1, "version": "…", "sha256": "…" } // from the server: its build, and the archive with its runner
{ "t": "connect", "id": "…", "app": "Ada's Mac" } // from the server: this app wants to reach the runner
{ "t": "update", "version": "…" } // from the runner: it updates itself to this build
{ "t": "update", "version": "…", "error": "…" } // from the runner: it could not, and does not try again by itself
{ "t": "update" } // from the server: the person wants the runner to try again
```

**Two runners with one key,** as after a virtual machine was cloned: the server pings the one that is connected.
If it answers within two seconds, the server refuses the new one with `same_key`.
Otherwise the new one takes its place, as after a network cut.

### Connection from an app to a runner

1. The app opens `GET /api/machines/<id>/connect`.
2. The server sends the record `connect` to the machine's runner, with a random ID that works once.
3. The runner opens `GET /api/runner/connect/<that ID>`.
   The server checks that it made the ID for the machine that this key belongs to.
4. The server accepts the app's WebSocket, and passes everything on between the two, unread.

What they pass is the [protocol of the runner](../../runner/docs/protocol.md).
Its records are lines of JSON, but a message can hold any part of the stream, such as half a line or half a character.
The server sends binary messages of at most 32 KiB, and takes text and binary ones of any size.

If one side reads slowly, the server stops reading from the other one.
If one side ends, the server ends the other one at once.
Before that, it passes on what had come from the side that ended.

## What the server keeps

The server keeps its data in PostgreSQL, and brings the tables up to date when it starts.
It does not start with the database of a newer server.
Each token, code and secret has 32 random bytes, and the database holds only its SHA-256.
The row of a removed app or machine stays, so that the server can say why it refuses the token or key.

Run one server for each database.
An app or a machine that is removed on one server would stay connected to another for up to 30 seconds.
An app also reaches only the runners that are connected to the same server.
