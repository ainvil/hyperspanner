# Protocol of the server (version 1)

The contract between the server and the apps.
The server speaks plain HTTP, and whatever stands in front of it, such as an ingress, adds TLS.
An app accepts only an `https://` address, except for one of its own computer.

## Addresses

| Address                 | Needs                   | What it does                                                  |
| ----------------------- | ----------------------- | ------------------------------------------------------------- |
| `GET /health`           | nothing                 | Answers 200 if the server reaches its database, and else 503  |
| `GET /login`            | nothing                 | Starts the [sign-in](#sign-in) in the browser                 |
| `GET /login/callback`   | the browser's cookie    | Takes the person back from the login provider                 |
| `POST /login/confirm`   | the cookie and a secret | Takes the person's yes                                        |
| `POST /login/token`     | a code                  | Gives the app its token                                       |
| `GET /api/apps`         | an app's token          | Lists the person's signed-in apps                             |
| `DELETE /api/apps/<id>` | an app's token          | Removes one of them, and ends its connections. It answers 204 |
| `GET /api/app/control`  | an app's token          | Opens the app's [control connection](#control-connection)     |

An app sends its token in a header, as in `Authorization: Bearer <token>`.
The server does not look for it in an address, since logs often contain addresses.

The server checks the token on each request and each new connection, and also whether the person is still on its list.
It repeats the check every 30 seconds while a connection is open.
A token ends after 90 days without use, or when the person removes the app.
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

| Status | Code            | Why                                                                        |
| ------ | --------------- | -------------------------------------------------------------------------- |
| 401    | `no_token`      | The header has no token                                                    |
| 401    | `unknown_token` | The server never gave out this token                                       |
| 401    | `removed`       | The person removed this app                                                |
| 401    | `expired`       | The app was not used for 90 days                                           |
| 403    | `not_allowed`   | The person is not on the server's list                                     |
| 403    | `bad_code`      | The code was used already, is older than a minute, or has another verifier |
| 404    | `no_app`        | The person has no app with this ID                                         |
| 400    | `bad_request`   | The body of the request is not valid                                       |
| 503    | `stopping`      | The server is stopping                                                     |
| 500    | `failed`        | The server has a problem, such as a database that does not answer          |

Only the codes `unknown_token`, `removed` and `expired` mean that the token will never work again.
After any other answer, the app keeps its token and tries again later.

## Sign-in

1. The app makes a PKCE pair: a random `code_verifier`, and a `code_challenge`, which is its SHA-256 in base64url without padding.
   It listens on a free port of 127.0.0.1.
2. The app opens this address in the browser: `<server>/login?port=<port>&name=<name>&code_challenge=<challenge>`.
   The name tells the person's apps apart, and is by default the computer's.
   It has 1 to 100 characters, without control characters and other invisible marks.
3. The server sends the browser on to the login provider, with a PKCE pair, a `state` and a `nonce` of its own.
   It keeps these and the app's three values in a cookie, which ends after ten minutes.
4. The provider sends the browser back to `/login/callback`.
   If the person is not on the server's list, the page shows their `sub`, and the app gets no answer.
   Otherwise the page asks whether to sign in this app.
5. After the person's yes, the server sends the browser to `http://127.0.0.1:<port>/?code=<code>`.
   The app shows there that the person can close the page, and stops listening.
6. The app sends `{"code":"<code>","code_verifier":"<verifier>"}` to `POST /login/token`.
   The code works once, and for one minute.
   It is used up even if the verifier is wrong.
7. The answer is `{"token":"<token>","app":{…}}`, with the same fields for the app as in `GET /api/apps`.

Any page in the browser can call the app's port.
If the exchange of a code fails with `bad_code`, the app goes on listening until the person ends the sign-in.

## Control connection

The address `GET /api/app/control` opens a WebSocket.
The refusals above come as an HTTP answer in its place.
Each message holds one record in JSON, with its kind in `t`.
Both sides ignore a record whose kind they do not know.

The server sends the first record:

```jsonc
{ "t": "welcome", "v": 1, "version": "…" }
```

- The `v` is the version of this protocol, `ProtocolVersion` in `server/internal/server/control.go`.
  Raise it with a change that breaks existing apps.
- The `version` is the server's build.

An app does not send any records yet.

**Pings:** both ends send a ping every five seconds, and give up if it has no answer after 15 seconds.

**The end:** if the server ends a connection by itself, the close has one of these codes.

| Code | Why                                                                                                                                 |
| ---- | ----------------------------------------------------------------------------------------------------------------------------------- |
| 4001 | The token does not work any more, mostly since the person removed the app. The reason is the code of the refusal, such as `removed` |
| 1012 | The server is stopping, such as for an update. The app connects again                                                               |

After any other end, the app connects again too.

## What the server keeps

The server keeps its data in PostgreSQL, and brings the tables up to date when it starts.
It does not start with the database of a newer server.
Each token, code and secret has 32 random bytes, and the database holds only its SHA-256.
The row of a removed app stays, so that the server can say why it refuses the token.

Run one server for each database.
An app that is removed on one server would stay connected to another for up to 30 seconds.
