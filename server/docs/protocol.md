# Protocol of the server (version 1)

The contract between the server, the apps and the runners.
The server speaks plain HTTP, and whatever stands in front of it, such as an ingress, adds TLS.
An app and a runner accept only an `https://` address, except for one of their own computer.

## Addresses

| Address                                                 | Needs                   | What it does                                                                                                                                |
| ------------------------------------------------------- | ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /health`                                           | nothing                 | Answers 200 if the server reaches its database, and else 503                                                                                |
| `GET /install.sh`                                       | nothing                 | Gives out the app's installer                                                                                                               |
| `GET /install-runner.sh`                                | nothing                 | Gives out the runner's installer                                                                                                            |
| `GET /release/<archive>`                                | nothing                 | Gives out an [archive of the release](#the-release)                                                                                         |
| `GET /.well-known/openid-configuration`                 | nothing                 | Says where the public key for [identities](#identities) is                                                                                  |
| `GET /.well-known/jwks.json`                            | nothing                 | Gives out this public key                                                                                                                   |
| `GET /login`                                            | nothing                 | Starts the [sign-in](#sign-in) in the browser                                                                                               |
| `GET /login/browser`                                    | nothing                 | Starts the sign-in to the server's own [pages](#pages)                                                                                      |
| `GET /login/web`                                        | the browser's cookie    | Sends the browser back to a [web address](#web-addresses) with a code, or starts the sign-in                                                |
| `GET /login/callback`                                   | the browser's cookie    | Takes the person back from the login provider                                                                                               |
| `POST /login/confirm`                                   | the cookie and a secret | Takes the person's yes                                                                                                                      |
| `POST /login/token`                                     | a code                  | Gives the app its token                                                                                                                     |
| The addresses of the [pages](#pages)                    | a signed-in browser     | Show the person their machines and apps, and take changes                                                                                   |
| `GET /api/apps`                                         | an app's token          | Lists the person's signed-in apps and browsers                                                                                              |
| `DELETE /api/apps/<id>`                                 | an app's token          | Removes one of them, and ends its connections. It answers 204                                                                               |
| `GET /api/app/control`                                  | an app's token          | Opens the app's [control connection](#control-connection-of-an-app)                                                                         |
| `GET /api/settings`                                     | an app's token          | Gives out the person's settings: when machines go to [sleep](#sleep), and how often projects [update](#updating-a-project)                  |
| `PATCH /api/settings`                                   | an app's token          | Changes them                                                                                                                                |
| `GET /api/machines`                                     | an app's token          | Lists the person's [machines](#machines)                                                                                                    |
| `POST /api/machines`                                    | an app's token          | Adds a machine and answers with a token, or [creates one](#machines-that-the-server-creates)                                                |
| `PATCH /api/machines/<id>`                              | an app's token          | Renames a machine, or changes whether it [reaches the others](#connection-from-a-machine-to-another-one) or when it goes to [sleep](#sleep) |
| `DELETE /api/machines/<id>`                             | an app's token          | Removes a machine from the list, and ends its connections. It answers 204                                                                   |
| `POST /api/machines/<id>/deletion`                      | an app's token          | [Deletes](#deleting-a-machine) a machine that the server has created                                                                        |
| `DELETE /api/machines/<id>/deletion`                    | an app's token          | Gives up the [deletion](#deleting-a-machine) of a machine                                                                                   |
| `POST /api/machines/<id>/token`                         | an app's token          | Answers with a new token for the machine's runner                                                                                           |
| `POST /api/machines/<id>/start`                         | an app's token          | Starts a machine that the server has created                                                                                                |
| `POST /api/machines/<id>/stop`                          | an app's token          | Shuts down a machine that the server has created                                                                                            |
| `POST /api/machines/<id>/update`                        | an app's token          | Has the runner try a failed [update](#updates-of-a-runner) again. It answers 204                                                            |
| `GET /api/machines/<id>/personal/output`                | an app's token          | Gives out what the last script of `personal/` on the machine has [printed](#the-output-of-a-script)                                         |
| `POST /api/machines/<id>/personal/update`               | an app's token          | Runs the scripts of `personal/` on a machine [now](#updating-a-project). It answers 204                                                     |
| `GET /api/machines/<id>/connect`                        | an app's token          | Opens a [connection to the machine's runner](#connection-from-an-app-to-a-runner)                                                           |
| `GET /api/machines/<id>/ssh?key=…`                      | an app's token          | Opens an [SSH connection to the machine](#ssh-connection-to-a-machine)                                                                      |
| `GET /api/machines/<id>/sessions`                       | an app's token          | Gives out the last [list of the machine's sessions](#lists-of-sessions)                                                                     |
| `GET /api/archived`                                     | an app's token          | Lists the archived sessions of [deleted machines](#deleting-a-machine)                                                                      |
| `POST /api/plugins`                                     | an app's token          | Links a folder, which installs its [plugin](#plugins)                                                                                       |
| `PATCH /api/plugins/<id>`                               | an app's token          | Links a plugin to another folder                                                                                                            |
| `DELETE /api/plugins/<id>/link`                         | an app's token          | Ends the [link](#plugins) of a plugin. It answers 204                                                                                       |
| `DELETE /api/plugins/<id>`                              | an app's token          | Removes a plugin, also from the [repo](#the-git-repo). It answers 204                                                                       |
| `GET /api/plugins/<id>/<hash>`                          | an app's token          | Gives out the code of a plugin's build                                                                                                      |
| `GET /api/plugins/<id>/history`                         | an app's token          | Lists the [states](#publishing-and-going-back) that a plugin has had on `main`                                                              |
| `GET /api/plugins/<id>/changes`                         | an app's token          | Compares a plugin on `main` with its linked folder or with an [earlier state](#publishing-and-going-back)                                   |
| `POST /api/plugins/<id>/publish`                        | an app's token          | [Publishes](#publishing-and-going-back) the linked folder. It answers 204                                                                   |
| `POST /api/plugins/<id>/back`                           | an app's token          | Takes a plugin back to an [earlier state](#publishing-and-going-back). It answers 204                                                       |
| `POST /api/plugins/<id>/off`                            | an app's token          | Turns a plugin [off](#plugins). It answers 204                                                                                              |
| `POST /api/plugins/<id>/on`                             | an app's token          | Turns it on again. It answers 204                                                                                                           |
| `POST /api/plugins/<id>/server`                         | an app's token          | Takes the person's yes to the [server part](#server-parts) of a plugin. It answers 204                                                      |
| `GET /api/plugins/<id>/server/log`                      | an app's token          | Gives out the end of what the server part has printed, as `{"log":"…"}`                                                                     |
| `POST /api/plugins/<id>/server/call`                    | an app's token          | [Calls a function](#calls-and-updates) of the server part, and answers with what it returns                                                 |
| `POST /api/plugins/<id>/machine`                        | an app's token          | Takes the person's yes to the [machine part](#machine-parts) of a plugin. It answers 204                                                    |
| `GET /api/plugins/<id>/machines/<id>/log`               | an app's token          | Gives out the end of what the machine part has printed on this machine, as `{"log":"…"}`                                                    |
| `POST /api/plugins/<id>/machines/<id>/call`             | an app's token          | [Calls a function](#calls-of-machine-parts) of the machine part on this machine                                                             |
| `POST /api/plugins/<id>/agent`                          | an app's token          | Takes the person's yes to the [part for the agent](#parts-for-the-agent) of a plugin. It answers 204                                        |
| `POST /api/repo/main`                                   | an app's token          | Takes the person's [yes](#the-yes) to a branch of their repo                                                                                |
| `GET /api/repo/changes`                                 | an app's token          | Says what the [yes](#the-yes) to the branch in `?branch=` would change                                                                      |
| `POST /api/repo/refuse`                                 | an app's token          | Takes the person's [no](#the-yes) to a branch. It answers 204                                                                               |
| `GET /api/repo/remote`                                  | an app's token          | Says how the [remote](#the-remote) of the person's repo is                                                                                  |
| `PUT /api/repo/remote`                                  | an app's token          | Sets the remote, which has the server push the repo there                                                                                   |
| `DELETE /api/repo/remote`                               | an app's token          | Removes the remote. It answers 204                                                                                                          |
| `POST /api/repo/remote/sync`                            | an app's token          | Fetches from the remote and pushes to it, and answers once that is done                                                                     |
| `POST /api/link-requests/answer`                        | an app's token          | Takes the person's answer to a [request for a link](#requests-for-plugins). It answers 204                                                  |
| `POST /api/projects`                                    | an app's token          | Adds a [project](#a-new-project) to `main`. It answers 204                                                                                  |
| `PUT /api/projects/<name>/machine`                      | an app's token          | Puts a [project](#projects) on a machine. It answers 204                                                                                    |
| `PATCH /api/projects/<name>`                            | an app's token          | Changes how often a project [updates](#updating-a-project) itself. It answers 204                                                           |
| `POST /api/projects/<name>/update`                      | an app's token          | [Updates](#updating-a-project) a project now. It answers 204                                                                                |
| `GET /api/projects/<name>/output`                       | an app's token          | Gives out what the project's [last script](#the-output-of-a-script) has printed                                                             |
| `POST /api/projects/<name>/leaving`                     | an app's token          | Takes a project [off its machine](#taking-a-project-off-its-machine). It answers 204                                                        |
| `DELETE /api/projects/<name>/leaving`                   | an app's token          | Has it stay there after all. It answers 204                                                                                                 |
| `POST /api/project-requests/answer`                     | an app's token          | Takes the person's answer to an [agent's request for a project](#projects-for-agents). It answers 204                                       |
| `GET /repo.git/info/refs`                               | a runner's key          | Lists the branches of the person's [Git repo](#the-git-repo) for git                                                                        |
| `POST /repo.git/git-upload-pack`                        | a runner's key          | Answers a clone or a fetch                                                                                                                  |
| `POST /repo.git/git-receive-pack`                       | a runner's key          | Takes a push of branches other than `main`                                                                                                  |
| `POST /api/runner/join`                                 | a machine's token       | Gives the runner its key                                                                                                                    |
| `GET /api/runner/control`                               | a runner's key          | Opens the runner's [control connection](#control-connection-of-a-runner)                                                                    |
| `GET /api/runner/connect/<id>`                          | a runner's key          | Opens the runner's side of a connection that an app or another machine waits for                                                            |
| `GET /api/runner/machines`                              | a runner's key          | Lists the [person's machines](#connection-from-a-machine-to-another-one) for the runner                                                     |
| `POST /api/runner/machines`                             | a runner's key          | Creates a machine for an [agent](#requests-of-agents)                                                                                       |
| `GET /api/runner/machines/<id>`                         | a runner's key          | Says how a machine is, for an [agent](#requests-of-agents)                                                                                  |
| `POST /api/runner/machines/<id>/start`                  | a runner's key          | Starts a machine for an [agent](#requests-of-agents)                                                                                        |
| `POST /api/runner/machines/<id>/stop`                   | a runner's key          | Stops a machine that nothing needs, for an [agent](#requests-of-agents)                                                                     |
| `POST /api/runner/machines/<id>/deletion`               | a runner's key          | Asks the person for an [agent](#requests-of-agents) whether to delete a machine                                                             |
| `GET /api/runner/projects`                              | a runner's key          | Lists the [projects](#setting-up-a-project) on the machine                                                                                  |
| `GET /api/runner/all-projects`                          | a runner's key          | Lists the projects, what waits for the person and their last answers, for an [agent](#projects-for-agents)                                  |
| `POST /api/runner/project-requests`                     | a runner's key          | Asks the person for an [agent](#projects-for-agents) to put a project on a machine                                                          |
| `POST /api/runner/projects/<name>/update`               | a runner's key          | Updates a project for an [agent](#projects-for-agents)                                                                                      |
| `GET /api/runner/projects/<name>/output`                | a runner's key          | Gives an [agent](#projects-for-agents) what the last script has printed, and how the setup is                                               |
| `POST /api/runner/machines/<id>/personal/update`        | a runner's key          | Does the same as for a project, for the folder `personal/` on a machine                                                                     |
| `GET /api/runner/machines/<id>/personal/output`         | a runner's key          | The same                                                                                                                                    |
| `PUT /api/runner/setups`                                | a runner's key          | Takes how far the [setup](#setting-up-a-project) of the machine and its projects is. It answers 204                                         |
| `GET /api/runner/parts`                                 | a runner's key          | Lists the [machine parts](#machine-parts) that can run, as `{"parts":[{"id":"…","hash":"…"}]}`                                              |
| `GET /api/runner/parts/<id>/<hash>`                     | a runner's key          | Gives out the code of such a build                                                                                                          |
| `GET /api/runner/agent-parts`                           | a runner's key          | Lists the [parts for the agent](#parts-for-the-agent), as `{"parts":[{"id":"…","hash":"…"}]}`                                               |
| `GET /api/runner/agent-parts/<id>/<hash>`               | a runner's key          | Gives out the files of such a part, as a tar file                                                                                           |
| `GET /api/runner/tools`                                 | a runner's key          | Lists the [tools of plugins](#tools-of-plugins) that the agents on the machine can use                                                      |
| `POST /api/runner/tools/<id>/<tool>`                    | a runner's key          | Has a plugin answer the [call of a tool](#tools-of-plugins)                                                                                 |
| `PUT /api/runner/logs/<id>`                             | a runner's key          | Takes the log that the server has asked for with this ID. It answers 204                                                                    |
| `GET /api/runner/calls/<id>`                            | a runner's key          | Gives out the [call](#calls-of-machine-parts) with this ID                                                                                  |
| `PUT /api/runner/calls/<id>`                            | a runner's key          | Takes the answer to this call. It answers 204                                                                                               |
| `GET /api/runner/machines/<id>/connect`                 | a runner's key          | Opens a [connection to another machine](#connection-from-a-machine-to-another-one) of the person                                            |
| `PUT /api/runner/sessions`                              | a runner's key          | Takes the [list of the machine's sessions](#lists-of-sessions). It answers 204                                                              |
| `GET /api/runner/sessions`                              | a runner's key          | Lists [sessions for a machine part](#sessions-for-the-programs-of-plugins)                                                                  |
| `GET /api/runner/plugins`                               | a runner's key          | Lists the folders that are [linked](#linked-folders) on the machine                                                                         |
| `GET /api/runner/all-plugins`                           | a runner's key          | Lists the plugins, what waits for the person and their last answers, for an [agent](#requests-for-plugins)                                  |
| `POST /api/runner/link-requests`                        | a runner's key          | Asks the person for an [agent](#requests-for-plugins) to link a folder                                                                      |
| `PUT /api/runner/plugins/<id>/source`                   | a runner's key          | Takes the [source of a plugin](#linked-folders), and builds it. It answers 204                                                              |
| `PUT /api/runner/plugins/<id>/error`                    | a runner's key          | Takes the reason for which a plugin could not be built. It answers 204                                                                      |
| `POST /api/runner/identity`                             | a runner's key          | Signs a token with the [identity](#identities) of this machine                                                                              |
| `POST /api/plugin-host/join`                            | a token for it          | Gives the [plugin host](#the-plugin-host) its key, as `POST /api/runner/join` does for a runner                                             |
| `GET /api/plugin-host/control`                          | the plugin host's key   | Its [control connection](#control-connection-of-the-plugin-host)                                                                            |
| `GET /api/plugin-host/plugins`                          | the plugin host's key   | Lists the server parts to run, as `{"plugins":[{"id":"…","hash":"…"}]}`                                                                     |
| `GET /api/plugin-host/plugins/<id>/<hash>`              | the plugin host's key   | Gives out the code of such a build                                                                                                          |
| `PUT /api/plugin-host/logs/<id>`                        | the plugin host's key   | Takes the log that the server has asked for with this ID. It answers 204                                                                    |
| `GET /api/plugin-host/calls/<id>`                       | the plugin host's key   | Gives out the [call](#calls-and-updates) with this ID                                                                                       |
| `PUT /api/plugin-host/calls/<id>`                       | the plugin host's key   | Takes the answer to this call. It answers 204                                                                                               |
| `… /api/plugin-host/plugins/<id>/store…`                | the plugin host's key   | Four addresses for the [store](#the-store) of a plugin                                                                                      |
| `POST /api/plugin-host/plugins/<id>/machines/<id>/call` | the plugin host's key   | [Calls a function](#calls-of-machine-parts) of the machine part on this machine                                                             |
| `GET /api/plugin-host/machines`                         | the plugin host's key   | Lists the person's machines, for a [server part](#sessions-for-the-programs-of-plugins)                                                     |
| `GET /api/plugin-host/sessions`                         | the plugin host's key   | Lists the sessions of all machines, [in the same way](#sessions-for-the-programs-of-plugins)                                                |
| `GET /api/plugin-host/machines/<id>/connect`            | the plugin host's key   | Opens a [connection to a machine](#sessions-for-the-programs-of-plugins)                                                                    |
| `POST /api/plugin-host/identity`                        | the plugin host's key   | Signs a token with the [identity](#identities) of the person's server parts                                                                 |

An app sends its token in a header, as in `Authorization: Bearer <token>`, and a runner and the plugin host their keys in the same way.
Each of the three works only at its own addresses.
The server does not look for them in an address, since logs often contain addresses.
None of them follows a redirect.

The server checks the token or key on each request and each new connection, and also whether the person is still on its list.
It repeats the check every 30 seconds while a connection is open.
An app's token ends after 90 days without use, or when the person removes the app.
An open connection counts as use.
A browser that is signed in to the [pages](#pages) ends after 30 days without use, and its secret does not work as an app's token.

The address `GET /api/apps` answers with the apps in the order in which they were added.
The browsers that are signed in to the [pages](#pages) are in the list too, with names such as `Firefox on Android`, and an app can remove them in the same way.
The `self` is the ID of the app that asks:

```jsonc
{
  "apps": [{ "id": "…", "name": "Ada's Mac", "created": "2027-01-01T12:00:00Z", "used": "2027-01-02T12:00:00Z" }],
  "self": "…"
}
```

### Refusals

A refusal is JSON with a code for the program and a text for the person, as in `{"code":"removed","error":"This app was removed on the server. Sign in again."}`.

| Status | Code                 | Why                                                                                                                   |
| ------ | -------------------- | --------------------------------------------------------------------------------------------------------------------- |
| 401    | `no_token`           | The header has no token                                                                                               |
| 401    | `unknown_token`      | The server never gave out this token                                                                                  |
| 401    | `removed`            | The person removed this app or this machine                                                                           |
| 401    | `expired`            | The app was not used for 90 days                                                                                      |
| 403    | `not_allowed`        | The person is not on the server's list                                                                                |
| 401    | `no_key`             | The header has no key                                                                                                 |
| 401    | `unknown_key`        | No machine or plugin host has this key, or another one has joined with a newer token                                  |
| 403    | `bad_code`           | The code was used already, is older than a minute, or has another verifier                                            |
| 404    | `no_release`         | This server does not have a release, as one from the source                                                           |
| 404    | `no_app`             | The person has no app with this ID                                                                                    |
| 403    | `bad_token`          | The token of the machine or the plugin host was used already, is too old, or was replaced by a newer one              |
| 404    | `no_machine`         | The person has no machine with this ID                                                                                |
| 404    | `no_sessions`        | The machine's runner has not sent a list of its sessions yet                                                          |
| 503    | `not_connected`      | The machine's runner is not connected                                                                                 |
| 503    | `no_plugin_host`     | The person's plugin host is not connected                                                                             |
| 503    | `updating`           | The machine's runner restarts, since it [updates itself](#updates-of-a-runner)                                        |
| 503    | `asleep`             | The machine [sleeps](#sleep), and the connection was not one that wakes it                                            |
| 503    | `waking`             | The machine starts. The same request works once it has                                                                |
| 504    | `no_answer`          | The machine's runner or the plugin host did not answer within ten seconds                                             |
| 409    | `same_key`           | Another runner with the same key is connected                                                                         |
| 404    | `no_call`            | Nobody waits for a connection with this ID to this machine, for a log with this ID, or for the answer to this call    |
| 403    | `no_permission`      | The person does not allow this machine to reach their others, or to use this tool                                     |
| 400    | `own_machine`        | A machine asked for a connection to itself                                                                            |
| 503    | `old_runner`         | The machine's runner is too old for what the request needs from it                                                    |
| 502    | `no_port`            | Nothing listens on this port of the machine. Only a page of a [web address](#web-addresses) says so                   |
| 502    | `no_connection`      | The machine could not connect to the port, or could not start an `sshd`. The text says why                            |
| 400    | `bad_key`            | This is not the public part of a key for [SSH](#ssh-connection-to-a-machine)                                          |
| 502    | `port_no_http`       | The web server there ended the connection, or does not speak HTTP. Only such a page says so                           |
| 409    | `no_backend`         | The server has no backend that could create, start or stop this machine                                               |
| 400    | `bad_size`           | A machine cannot have this size                                                                                       |
| 409    | `too_many`           | The server has created as many machines as its setting allows                                                         |
| 409    | `creating`           | The machine gets its token from the backend, so there is none for the person                                          |
| 409    | `gone`               | The backend does not have this machine any more                                                                       |
| 409    | `exists`             | The server has created this machine, so it has to be [deleted](#deleting-a-machine), and not removed                  |
| 409    | `deleting`           | The server is [deleting](#deleting-a-machine) this machine                                                            |
| 409    | `needed`             | Something needs the machine, so an [agent](#requests-of-agents) cannot stop it. The text names it                     |
| 409    | `other_loss`         | The person has confirmed another loss than the one that this deletion, or the project on its way off, names now       |
| 400    | `bad_sleep_time`     | A machine cannot go to sleep after this time                                                                          |
| 400    | `bad_update_time`    | A project cannot update itself after this time                                                                        |
| 400    | `bad_name`           | The name of a machine is empty, too long or has invisible characters                                                  |
| 404    | `no_plugin`          | The person has no plugin with this ID, or it has another build. For a runner: the folder is not linked on its machine |
| 400    | `bad_folder`         | The folder does not exist on the machine, or its path is not valid. The text says why                                 |
| 400    | `bad_plugin`         | The folder's name cannot be the ID of a plugin                                                                        |
| 409    | `linked`             | The plugin with this folder's name is linked to another folder                                                        |
| 409    | `folder_taken`       | The folder is the one of another plugin                                                                               |
| 409    | `plugin_changed`     | The yes was for another link, other files or another commit of `main` than now, or the plugin lacks that part         |
| 409    | `no_source`          | The plugin has no linked folder, or the server has not got its files yet                                              |
| 409    | `no_change`          | The branch `main` has the plugin like this, or all of the branch, already                                             |
| 404    | `no_state`           | The branch `main` has no such commit with this plugin                                                                 |
| 409    | `no_server_part`     | The plugin has no server part, the person has not said yes to it, or the plugin is off                                |
| 409    | `no_machine_part`    | The same for the machine part                                                                                         |
| 404    | `no_tool`            | No plugin that runs has this tool, such as after a new version                                                        |
| 400    | `bad_arguments`      | The arguments do not fit the tool. The text says why                                                                  |
| 503    | `part_failed`        | The server part has ended, and starts again after a pause                                                             |
| 504    | `call_timeout`       | The server part or the machine part did not answer the call within a minute                                           |
| 429    | `too_many_calls`     | A hundred calls of this plugin wait for their answers                                                                 |
| 413    | `too_long`           | The arguments of a call have more than 1 MiB                                                                          |
| 409    | `store_full`         | The store of the plugin would have more than 1 MiB                                                                    |
| 400    | `bad_source`         | The server cannot build a plugin from this source. The text says why                                                  |
| 404    | `no_identity`        | The server has no key for [identities](#identities)                                                                   |
| 400    | `bad_audience`       | The receiver of a token is empty, longer than 1000 characters, or has invisible ones                                  |
| 404    | `no_branch`          | The person's repo has no branch with this name                                                                        |
| 409    | `other_commit`       | The branch has another commit than the one in the request                                                             |
| 409    | `behind_main`        | The branch `main` has commits that this branch lacks                                                                  |
| 409    | `other_main`         | The branch `main` has another commit than the one in the person's yes                                                 |
| 400    | `bad_remote`         | The address of a remote is not valid                                                                                  |
| 409    | `no_login`           | The server has no login of this person for the host of the remote. The text says what to do                           |
| 404    | `no_request`         | No request for a link of this folder waits for the person                                                             |
| 409    | `many_requests`      | The person has not answered the last 20 requests for links of this machine                                            |
| 409    | `repo_changed`       | The repo has changed while the server worked on the request. The same request can work now                            |
| 502    | `no_registry`        | The server could not reach the npm registry. The text says why                                                        |
| 400    | `bad_project`        | A project on the branch, or the new one, is not valid. The text says why                                              |
| 409    | `project_exists`     | There is already a project with this name                                                                             |
| 404    | `no_project`         | The branch `main` has no project with this name                                                                       |
| 409    | `on_machine`         | The project is on another machine                                                                                     |
| 409    | `on_no_machine`      | The project is on no machine                                                                                          |
| 409    | `leaving`            | The project is about to leave its machine, or a part of it is gone already                                            |
| 409    | `project_on_machine` | The branch lacks a project that is still on a machine                                                                 |
| 400    | `bad_request`        | The body of the request is not valid                                                                                  |
| 503    | `stopping`           | The server is stopping                                                                                                |
| 500    | `failed`             | The server has a problem, such as a database that does not answer                                                     |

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

Anybody can open the login page with a PKCE pair of their own, such as a plugin or a link in an answer, and the person cannot tell it from the app's.
So the code only goes to the app on the person's computer, which does not have the verifier of such a pair.
The server does not offer a port on 127.0.0.1 in its place, since an editor can forward one from another machine.
It refuses a `port` in the address of the login page, which an app from before this rule sends.

Any page in the browser can open the app's address.
If the exchange of a code fails, such as with `bad_code`, the app goes on waiting until the person ends the sign-in.
An app that does not wait for a code sends it to the server too, which uses it up.

## Pages

The server has pages of its own, on which the person manages their machines and signed-in apps in a browser, such as on a phone.
They offer what the app's panel “Machines and apps” offers, and use the same functions of the server as the addresses for the apps.
They do not show a session.
The page “Plugins” lists the person's plugins, and can only turn one [off](#plugins), in case it keeps the app from working.
The page “Plugin host” is there only: it says whether the [plugin host](#the-plugin-host) is connected, and gives out a token for it.

**The sign-in:**

1. The page at `/` has a link to `/login/browser`, which sends the browser on to the login provider, as in the [sign-in](#sign-in) of an app.
2. The provider sends the browser back to `/login/callback`.
   If the person is on the server's list, the browser gets a cookie with a random secret.
   Nobody is asked first, since only this browser gets the cookie.
3. The server sends the browser on to `/`, or back to the [web address](#web-addresses) that it came from.

**The cookie:** the database holds only the SHA-256 of its secret, in the same table as the tokens of the apps.
The secret works for the pages only, and the token of an app does not work for them.
The cookie ends after 30 days without use, or when the person removes the browser from the list of apps.
Each page checks it, and also whether the person is still on the server's list.
Without a cookie that works, each page only shows the link to the sign-in.

**Changes:** each one is a `POST` of a form.
The server refuses one that does not come from its own pages, by the headers `Sec-Fetch-Site` and `Origin`.
After a change, the server sends the browser on to a page that can be loaded again.
Only the page with the command for a machine and the one with the token for the plugin host come as the answer itself, since the server does not keep the tokens.

**Without a script:** while something goes on with a machine, its page, the list and the page of its deletion load again every three seconds.
A page with a form to fill in or with a command does not do that, since it would take away what the person types or has yet to copy.

**Deleting a machine:** the page asks for the machine's name before the first request, since the server [deletes the machine](#deleting-a-machine) at once if nothing would be lost.
If the deletion is `asking`, the page shows the whole `loss` and asks for the name again.
If an agent has asked for it, the list and the page of the machine say so, and the page of the deletion names the agent's session.
Its form has the ID of the deletion that it shows, so the person cannot confirm a loss that they have not seen.

## Web addresses

A web server on a port of a machine has an address of its own, such as `https://5173--dev-box.apps.example.com`.
The variable `HYPERSPANNER_WEB_URL` names the second domain, as in `https://*.apps.example.com`.
Without it, there are no such addresses, and the server answers at every name in the same way.

**The address:** the first part of its name has the port and the short name of the machine, with `--` in between.

- The server makes the short name from the name of a new machine: `dev-box` for “Dev box”.
  It has lower-case letters, digits and single hyphens, and at most 56 characters.
  A name without any letter from a to z and any digit gives `machine`.
- If another machine has the short name already, also one of another person, the new one gets a number, as in `dev-box-2`.
- The short name stays if the person renames the machine. It is free again once the machine is removed.
- The page of a machine shows its address.
- The apps and the machine's runner get the form of its addresses, with `{port}` in place of the port, as in `https://{port}--dev-box.apps.example.com`.
  It is the `web` of the machine, in the lists of the [control connection of an app](#control-connection-of-an-app) and in the runner's [`welcome`](#control-connection-of-a-runner).
  The app opens links to `localhost` with it, and the runner gives it to the agents.

**The login:** each address has a cookie of its own, so a login at one does not count at another one or at the server's own pages.

1. The browser opens the address without the cookie.
   The server gives it a random secret in a second cookie, and sends it to `/login/web` at the server's own address, with the `address`, the `path` and the SHA-256 of that secret as the `state`.
   It does so for every short name, so nobody learns which machines there are.
2. The page `/login/web` checks the browser's cookie for the [pages](#pages). Without one that works, it first starts the sign-in there.
   If the machine is not the person's, the page says that there is no such machine.
3. The page sends the browser to `/.hyperspanner/login` at the address, with a code.
   The code works once, for a minute, and only at this address and in a browser with the secret of the `state`.
4. The browser gets the cookie, and goes on to the path that it came for.
   A path with its query of more than 2000 characters is lost, and the browser goes to `/`.

The cookie ends after 30 days, and the browser then gets a new one in the same way.
With HTTPS, its name starts with `__Host-`, so no other address can set it.

**Each request** is checked: the cookie is for this address, the browser is still in the person's list of apps, the machine is still the person's, and the person is still on the server's list.
It counts as use of the browser.
An open answer or WebSocket is checked again every 30 seconds, and ends at once if the person removes the browser.
A request without a cookie that works gets 401, unless it is for a page in a tab of its own.

**From elsewhere:** the server refuses a request with 403 if a page of another address sends it.
For this, the other web addresses and the server itself are elsewhere too, although a browser takes them for the same site.
It decides by the header `Sec-Fetch-Site`, and for a WebSocket always by the `Origin`.
A browser from before 2023 may not send `Sec-Fetch-Site`. The server then decides by the `Origin`, which such a browser leaves out of a `GET` for an image or a script.
A link still works: a `GET` with `Sec-Fetch-Mode: navigate` and `Sec-Fetch-Dest: document` may come from anywhere.
So a page of another address cannot show this one in a frame.

**To the web server:** the server passes the request on over a [connection to the port](#connection-to-a-port-of-a-machine), as HTTP/1.1 and without TLS.

- The `Host` is the web address, and `X-Forwarded-Proto` is its scheme.
  Some web servers refuse a name that they do not know, which the [README](../../README.md#open-a-web-server-on-a-machine) is about.
- The server takes its own two cookies out, and leaves the others as they are.
- The path `/.hyperspanner/login` is the only one that does not get there.
- A request and its answer have no limit for their size or their time. If one side reads slowly, the server stops reading from the other one.
- The server keeps a connection for the next request, but only for three seconds.

**If the web server does not answer,** the server's own page says why.
A request that is not for a page in a tab gets a title and a text, on two lines, with the same status: 502 if nothing listens or the answer is not HTTP, and the status of the [refusal](#refusals) if the machine cannot be reached.
Both have the header `Hyperspanner-Answer: server`, and each answer of the web server gets `Hyperspanner-Answer: machine`.
The script of the page asks for the address again every three seconds, and shows the new title and text.
Once the web server answers, the script loads the page again.
An answer without the header is from a proxy in front of the server, and the script goes on.

**Sleep:** whether a request wakes a machine that the server has created, or keeps it [awake](#sleep), depends on its headers and its method:

| Request                                                                        | Wakes the machine | Keeps it awake |
| ------------------------------------------------------------------------------ | ----------------- | -------------- |
| For a page, also in a frame, or a sent form: it has `Sec-Fetch-Mode: navigate` | yes               | yes            |
| Any other one whose method is not `GET`, `HEAD` or `OPTIONS`                   | no                | yes            |
| All others, such as a script that asks for news, and a WebSocket               | no                | no             |

- Without `Sec-Fetch-Site`, a request is for a page if its `Accept` has `text/html`.
- While the machine starts, a page in a tab says so and then loads by itself, as above.
  If the machine does not start, the page says why.
- A form that wakes the machine does not get to the web server.
  The page says that the person has to send it again.
- A request that does not wake a sleeping machine gets 503.
- The server's own page looks again with requests of the last kind.
  So a forgotten tab with it neither wakes a machine nor keeps it awake.
- A script that asks for news with `POST` keeps the machine awake, since the server cannot tell that from a change.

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
  "reachesOthers": false,
  "update": null, // or { "version": "…", "error": "…" }
  // These eight are null for a machine that joined with a command.
  "backend": "hyperspanner-proxmox", // the program that created it
  "size": { "cpus": 4, "memoryMiB": 8192, "diskGiB": 40 },
  "wanted": "running", // or "stopped"
  "state": "running", // or "creating", "joining", "stopped" or "gone"
  "error": null, // or why the last action failed, as a text for the person
  "sleepAfter": null, // the machine's own time in minutes, or "never", or null for the person's setting
  "needs": [Need, …], // what keeps it awake, or null if its runner has not said it
  "deletion": null, // or how far its deletion is
  // This one is for every machine.
  "setup": null // or how far its setup is
}
```

- The `sameKey` is true if the server has refused a second runner with the machine's key in the last 90 seconds.
  It ends at once if a runner joins with a new token.
- The `unusedToken` is true while a runner can still join with the machine's last token.
- The `reachesOthers` is true if the machine can open [connections to the person's other machines](#connection-from-a-machine-to-another-one).
- The `update` is there while the runner updates itself to this version of the server, and if that failed.
  Only a failed one has an `error`, which is a text for the person.
- The `sleepAfter` and the `needs` are about [sleep](#sleep), and the `deletion` is about [deleting the machine](#deleting-a-machine).
- The `setup` is a [`Setup`](#setting-up-a-project) for what comes before all projects: the person's repo and `personal/setup`.

- Adding and renaming take `{"name":"<name>"}`, with the same rules as for the name of an app.
- The address for renaming also takes `{"reachesOthers":true}` or `false`, alone or beside the name.
  The app asks the person before it sends true.
  It also takes a `sleepAfter`, for a machine that the server has created.
- All three, and the request for a new token, answer with `{"machine":{…}}`.
  Adding and the request for a token have a `token` beside it, which works once and for ten minutes.
- A new token replaces one that was not used yet.
- Removing an app does not end the tokens and keys that it got for machines.
  If somebody else had the app, also renew or remove the machines.
- The machine keeps its ID and its name if a runner joins with a new token.
  The last key then stops working, and its connections end.
  Its `reachesOthers` becomes false, since the runner can be on another computer now.
  Only the first runner of a machine that the server has created leaves it as it is.

A runner joins in these steps:

1. The person runs the command from the app on the machine.
   The runner's installer then starts `hyperspanner-runner join <address>`, and gives it the token on its input.
2. The command passes both to the running runner, over its Unix socket.
3. The runner sends `{"token":"<token>"}` to `POST /api/runner/join`.
   The answer is `{"key":"<key>","machine":{"id":"…","name":"…"}}`.
4. The runner saves the address and the key in its state folder, and opens its control connection.

### Machines that the server creates

If the server has a [backend](backend.md), it can create machines, and start, stop and delete those.

- **Creating:** `POST /api/machines` takes a `size` beside the name, as in `{"name":"devbox","size":{"cpus":8}}`.
  What the size leaves out is 4 processors, 8192 MiB of memory and 40 GiB of disk, so `{}` is a size too.
  The answer comes at once, as `{"machine":{…}}` without a token.
  Without a `size`, the server adds a machine that joins with a command.
- **Starting and stopping** change what is `wanted`, and answer at once with `{"machine":{…}}`.
  Both also forget the last `error`, and have the server try at once what has failed.
  A machine that is not ready yet stops once it has joined.
- **Deleting** has [steps of its own](#deleting-a-machine). Removing works only once the machine is `gone`.

| `state`    | What it means                                           | What the server does                                                       |
| ---------- | ------------------------------------------------------- | -------------------------------------------------------------------------- |
| `creating` | The backend's `create` has not worked yet               | It calls `create`, each time with a new token, which works for an hour     |
| `joining`  | The machine has a token                                 | It waits. If the token ends, it notes that as the error, and creates again |
| `running`  | The machine has joined, and runs                        | It calls `stop` if the machine is to be stopped                            |
| `stopped`  | The machine has joined, and is off                      | It calls `start` if the machine is to run                                  |
| `gone`     | The backend's `list` does not have the machine any more | Nothing, until the list has the machine again or the person removes it     |

After a machine has joined, the server never calls `create` for it again.
It repeats an action that has failed about once a minute, and goes on after a restart.
The `error` stays until the machine is as wanted, so a machine that is `joining` can have one from an earlier try.

About once a minute, the server calls `list` and takes over the states.
So if somebody stops a machine in another way, and it is wanted as `running`, the server starts it again.
If somebody starts one that was stopped, the server lets it run, since that person may work on it.
It then goes to [sleep](#sleep) like any other machine.
It leaves alone what it does not know in the list, and the machines of another backend than its own.

The server makes ten machines at most, of all people together, and a [setting](../../README.md#run-the-server-from-the-source) changes that number.
One that is gone counts until the person removes it.

### Sleep

A machine that the server has created shuts down once nothing has needed it for a while, and starts again once something does.
One that joined with a command never does.

**The time:** `GET /api/settings` answers with a `sleepAfter` such as `30`, and `PATCH /api/settings` takes a new one.
The value is a whole number of minutes, from 1 up to a year, or `"never"`.
It is for all machines of the person, and 30 at first.
A machine can have a `sleepAfter` of its own, which `PATCH /api/machines/<id>` sets.
With `null`, the machine follows the person's setting again.

**What needs a machine:** its runner sends the [list](../../runner/docs/protocol.md#what-needs-the-machine) after each change, and an app finds it in `needs`.
The server starts to count the time when the list becomes empty, and starts over when the runner connects again.
A machine whose runner is not connected does not go to sleep, since nobody knows what it does.

**A page at a [web address](#web-addresses):** if the person uses one, the time starts over too.
Until it is over, the server adds `{"kind":"web","text":"5173--dev-box"}` to the `needs`, and an [agent](#requests-of-agents) cannot stop the machine.
Neither holds for a machine that never goes to sleep.

**Going to sleep:**

1. The server sends the runner the record `sleep`.
2. The runner looks once more at what needs the machine.
   If nothing does, it starts nothing new from now on.
   It answers with the list, and an empty one is its yes.
3. After a yes, the server sets `wanted` to `stopped`, and the backend stops the machine.
   If something has woken the machine since step 1, or if the runner does not answer within 30 seconds, the server sends the record `wake` instead, and the runner goes on.

**Waking:** these set `wanted` to `running`:

- The person's `POST /api/machines/<id>/start`.
- A [connection](#connections) to the machine with `wake=true` in the query of its address, from an app, also for SSH, or from another machine.
- A request for a page at a [web address](#web-addresses) of the machine, or a form that the person sends there.
- A new list of sessions of another machine, if it has news for a session that waits for a report: a `reports` that has changed, or a session that is gone.
  The machine to wake is the one whose own list names that session in `waitsFor`.

Without `wake=true`, the server refuses a connection to a sleeping machine with `asleep`.
So an app can look at its machines, and connect again after a cut, without waking any.

**Nothing gets lost:** the server does not hold messages.
From the moment at which the runner could miss something, the server refuses a connection with `waking`.
It does so until the machine is there again.
Whoever has a message, an answer or a report keeps it, and sends the same request every second or so until it gets an answer.
If the backend could not start the machine, or if the runner has not connected three minutes after the start, the refusal is `not_connected`, and its text says why.
A message has an ID, so a repeat does not arrive twice.

For an app, this means:

- It connects with `wake=true` if the person opens a session or a [terminal](../../runner/docs/protocol.md#terminals) or answers a question, or while it has a message that no host has answered yet.
- While the person uses a session, it sends the runner the operation [`use`](../../runner/docs/protocol.md#what-needs-the-machine) once a minute.

A terminal ends when its machine sleeps.
If a machine sleeps with an open question, the question stays in its last list, and its next host asks it again.

### Deleting a machine

The request `POST /api/machines/<id>/deletion` with the body `{}` deletes a machine that the server has created, with its disk.
Nobody can bring that back, so the server first archives the sessions, and asks the person before something gets lost.

The request `DELETE /api/machines/<id>` does not do that, and is refused with `exists`: an app from before this version uses it, and tells the person that the sessions go on.

The answer comes at once, as `{"machine":{…}}`.
The app then finds in `GET /api/machines` how far the deletion is:

```ts
type Deletion = {
  id: string;
  step: "checking" | "looking" | "asking" | "archiving" | "deleting";
  loss: Loss | null; // what the person has to confirm in the step `asking`, and what they have confirmed in the others
  confirms?: string; // the ID of the deletion that asked for it, if the person has confirmed a loss
  by?: Asker; // the agent that asked for the deletion, if one did
};

type Asker = {
  machine: string; // the ID of the agent's machine
  machineName: string; // its name and the session's title are as they were when the agent asked
  session: string;
  title: string; // empty if the session had none
};

type Loss = {
  unchecked: string; // why nobody could look at the machine, as a text for the person, or empty
  forgets: boolean; // the server cannot delete the machine, and only takes it from the list
  sessions: LostSession[];
  repos: LostRepo[];
};
```

The protocol of the runner says what a [`LostSession` and a `LostRepo`](../../runner/docs/protocol.md#what-the-end-of-the-machine-would-lose) have.

The steps are these:

1. **`looking`:** the server wakes the machine, and has its runner start nothing new for anybody else.
   The runner then looks for what would be lost: work that is not committed or not pushed, and transcripts that no script `archive` has taken elsewhere.
   The agents go on meanwhile.
2. **`asking`:** something would be lost that the person has not confirmed, so the deletion has stopped.
   The machine goes on as before, until the person confirms the loss or gives up the deletion.
3. **`archiving`:** nothing else would be lost.
   The server has the runner end all agents, terminals and SSH connections and look again, and then archives each session.
   If the runner now finds something new or cannot archive a session, the next step is `asking`.
   The transcript of a session that could not be archived counts as lost.
4. **`deleting`:** the server calls the backend's `delete`, until that has worked.
   It then takes the machine from the list.

- **Confirming:** the app shows the person the whole `loss` of a deletion that is `asking`.
  If they accept it, the app sends the same request with `{"confirm":"<the ID of that deletion>"}`.
  The server then looks again, and asks again if it finds anything that this loss does not name.
  With the ID of another deletion, it refuses with `other_loss`.
- **If nobody can look,** the `loss` has the reason in `unchecked`: the machine does not start, its runner does not connect within three minutes, or its runner cannot look.
  If the person confirms that and still nobody can look, the server deletes the machine without archiving its sessions.
  If somebody can look by then, the person gets another question about what there is.
- **A machine that has never joined** has no sessions, so its first step is `deleting`.
  The server cuts off a `create` that still runs.
- **A machine whose backend the server does not have any more:** the server asks at once, with `forgets`.
  After the confirmation, it only takes the machine from the list, and answers 204.
  The machine itself can still exist.
- **Giving up:** `DELETE /api/machines/<id>/deletion` ends a deletion, and answers with `{"machine":{…}}`.
  Sessions that are archived by then stay archived, and the person can restore them.
  In the step `deleting`, it is too late, and the server refuses with `deleting`.
- **While the server deletes the machine,** in each step but `asking` and `checking`, it refuses with `deleting` what would use the machine: a connection, a start, a stop and a new token.
  The machine does not go to sleep either.
- **If something fails or the server restarts,** the server goes on with the step.
  The machine and its data stay until the backend's `delete`, and a repeated request changes nothing.
  The machine's `error` says why a `delete` has failed.
- **Not named:** files that Git ignores, files outside of a repo, the files in `.sessions/<session>/` outside the worktrees, and sessions of the agent that are not in the runner's list.
  The app should say that the disk goes with all its files.

**If an agent asks for the deletion,** the server never starts with one of the steps above:

1. **`checking`:** the server wakes the machine, and has its runner look for what would be lost.
   Unlike in `looking`, the machine goes on as before, and everybody can use it.
   It only does not go to sleep.
   If nobody can look, the `loss` has the reason in `unchecked`.
2. **`asking`:** the person decides, also if the `loss` is empty.
   If they confirm it, the deletion goes on with `looking`, as above.
   So it asks again if something was added meanwhile.
   If they give it up, the machine stays, and the agent can learn that they have said no.

A machine that has never joined has nothing to look for, so its first step is `asking`.
If the person themself deletes the machine while it is `checking`, their deletion takes the place of the agent's request.
It keeps the `by`, so that the agent can learn the answer.

After the deletion, `GET /api/archived` still lists the archived sessions, without their conversations:

```jsonc
{
  "machines": [
    // the one that was deleted last first, and only those with archived sessions
    { "id": "…", "name": "devbox", "removed": "2027-01-01T12:00:00Z", "sessions": [Archived, …] }
  ]
}
```

An [`Archived`](../../runner/docs/protocol.md#archiving) has the session's title, its dates, and the repo, branch and commit of each worktree.

## Lists of sessions

The server keeps the last list of each machine's sessions, so that an app can show them while the machine is not connected.
The conversations stay on the machine.

The runner sends the whole list with `PUT /api/runner/sessions`, after it has connected and after each change, and the server replaces what it had:

```jsonc
{
  "sessions": [Session, …], // those of the runner's record `sessions`
  "archived": [Archived, …] // the archived ones, the one that was archived last first
}
```

The protocol of the runner says what a [`Session`](../../runner/docs/protocol.md#records-of-the-runner) and an [archived one](../../runner/docs/protocol.md#archiving) have.
In both, an empty `machine` in `startedBy` is the machine that the list is of.

- **For the app:** `GET /api/machines/<id>/sessions` answers with the list as the runner sent it.
  The [control connection](#control-connection-of-an-app) tells the app when to fetch it.
- **For the programs of plugins:** they get the lists [in a way of their own](#sessions-for-the-programs-of-plugins).
- **For events:** the server compares each new list with the last one, and [tells the plugin host](#events-for-server-parts) what has happened.
- **It can be out of date:** the list stays when the machine is not connected, and says how the sessions stood when the runner sent it.
  After a power cut, a session in it can still be `running`.
  While the machine is connected, the app gets its sessions from the runner.
- **Size:** a list can have 8 MiB.
  The server refuses a longer one, and one without both fields, with `bad_request`.
  It looks only at what it needs for [waking a machine](#sleep) and for the events, so a newer runner can send more about each session.
- **A new runner:** after a runner has joined with a new token, the last list stays until that runner has sent its own.
  The server no longer takes one that comes with the old key.
- **Older runners** never send a list.
  The app then gets `no_sessions`, and everything else works.
- **Removing the machine** deletes its list.
  For a machine that the server has created, the [archived sessions](#deleting-a-machine) stay.

## Plugins

The server builds the person's plugins, and each of their apps loads all of them.
What runs comes from the branch `main` of the person's [Git repo](#the-git-repo) on the server.
A folder that the person links runs in place of what `main` has for that plugin, until the link ends.
A plugin can also have a part that runs [beside the server](#server-parts), one that runs [on the machines](#machine-parts), and one that [the agent](#parts-for-the-agent) loads.
The [guide for the author of a plugin](../../app/docs/plugins.md) says what a plugin is.

```ts
type Plugin = {
  id: string; // the name of its folder, such as "clock"
  name: string; // from plugin.json, or the ID before the first build
  api: number; // the version of the plugin API that the build is for, which is 1 for a mod
  hash: string | null; // names the app part of the build that runs, or null if there is none or the plugin is off
  changed: string | null; // when that build came
  created: string; // when the plugin was installed
  machine: string | null; // the ID of the linked folder's machine, or null without a link
  folder: string | null; // the full path of the linked folder
  error: string | null; // why the files in the linked folder as they are now cannot be built, for the person
  stays: boolean; // whether the plugin goes on once the link ends
  off: boolean; // whether the person has turned the plugin off
  // Null also if the plugin is off.
  server: null | {
    state: "asks" | "no_host" | "not_connected" | "starting" | "running" | "failed";
    error: string; // why its program has ended, if it has failed
  };
  // Whether its machine part can run. Null if it has none, or if the plugin is off.
  machinePart: null | "asks" | "allowed";
  agentPart: null | "asks" | "allowed"; // the same for its part for the agent
};
```

- **The ID** is the name of the plugin's folder, which is a folder below `plugins/` in the repo.
  It has 1 to 64 characters: `a` to `z`, `0` to `9`, `-` and `_`, and does not begin with `-` or `_`.
- **Linking:** `POST /api/plugins` takes `{"machine":"<id>","folder":"<path>"}`, and links the plugin that has the folder's name.
  If that plugin is linked to another folder, the server refuses with `linked`.
  The address `PATCH /api/plugins/<id>` takes the same, and links an installed plugin to a folder with any name.
  Both answer with `{"plugin":Plugin}`.
  The machine has to be connected, since its runner checks that the folder exists and answers with its full path.
  The app asks the person before it sends one of these requests, since the plugin's code then runs in all of their apps.
- **Before the folder has a build,** what ran before goes on.
- **The end of a link:** the plugin goes on as `main` has it, or else with the last build of an old [mod](#mods). If there is neither, it stops.
  The field `stays` says which, so that the app can tell the person before.
  Removing the machine also ends the links of its folders.
- **Removing** a plugin ends its link too. If `main` has the plugin, the server adds a commit there that removes its folder.
- **Turning a plugin off** stops all of its parts at once, in each app, in the plugin host and on each machine.
  The plugin stays in the list without a `hash`, a `server`, a `machinePart` and an `agentPart`, so an app that does not know the field `off` stops it too.
  The server does not give out its code either.
  A linked folder still sends its source, and the person can still publish it or go back.
  The plugin stays off until the person turns it on, also if it goes with its link and comes back later. Only removing it ends that.
  The app asks the person before it turns a plugin on, but not before it turns one off.
- **Order:** the list begins with the plugin that was installed first.
  Where only one of two plugins can win, the later one does.

### Linked folders

1. The server tells the runner after the welcome, and after each change, to read the list of the folders that are linked on its machine.
   The answer of `GET /api/runner/plugins` is `{"plugins":[{"id":"…","folder":"/home/ada/plugins/clock","source":"…","error":""}]}`.
   The `source` is the hash of the source that the server has, and the `error` is what the runner said last. Both are empty if there is none.
2. While the runner is connected to the server, it looks at the files in these folders four times a second.
   Once a changed file stays the same for a quarter of a second, the runner packs the source.
   It also packs a plugin whose files keep changing for two seconds.
   If the code is still the same then, as when a program writes a log there, the runner sends nothing until the files rest.
   To learn which files of `node_modules` the plugin uses, it builds the plugin with esbuild, and it keeps only the hash of that build.
3. If the list has another source or another error for the plugin, the runner sends what it has.
   It repeats a request that fails, until the server has taken it.
   If the server does not take a source twice in a row, the runner also sends that as an error, so that the person sees it.
   After `bad_source`, it does so at once, and does not send the same source again.
4. The server builds the plugin with esbuild, from nothing but the source, into one ES module for each part. The [part for the agent](#parts-for-the-agent) is a folder instead.
   The one for the app imports `react`, `react/jsx-runtime` and `hyperspanner`, and the one for the server `hyperspanner/program` and the modules of Node.
   It keeps the builds and the source, which the person can [publish](#publishing-and-going-back), and sends each of the person's apps the new list.
5. Each app gets the code from `GET /api/plugins/<id>/<hash>`.
   This hash has 16 hexadecimal digits, and changes with the code, the name and the API's version.

**The source** is the body of `PUT /api/runner/plugins/<id>/source?folder=…`: a tar file without compression, with at most 16 MiB.
It can take five minutes to arrive, as a list of sessions can, while every other request has 30 seconds.
It holds files only, by their paths in the folder:

- All files of the folder, without names that begin with a dot, links and `node_modules`.
- The files of `node_modules` that the build uses, and each `package.json` in the packages that these files belong to or that the code imports.

The hash of a source is the SHA-256 of its paths and contents, so it is the same for two archives with the same files.

**What the server refuses** with `bad_source`:

- An archive with something other than a file, with a path that leads out of the folder or has more than 1000 bytes, or with the same path twice.
- A `plugin.json` that is not valid, has an `api` other than 2, or has a field or names a part that this server does not know.
- An import that leads out of the source, a pattern of imports for more than the files below the folder of the code, native code, and any other error of the build.

Esbuild runs no code of the plugin, and reads no `tsconfig.json`.
For such a pattern, esbuild would list the folders of the server itself, so the server looks for patterns before.
The server builds one plugin at a time, in a folder that it makes for this in the folder for temporary files.

**An error** goes to `PUT /api/runner/plugins/<id>/error`, as `{"folder":"…","name":"…","error":"…"}` with at most 8 KiB of text.
The last build that worked stays.

The server takes both only if this folder is linked to this plugin on the machine that the key belongs to, and otherwise refuses them with `no_plugin`.

### The Git repo

The server holds one Git repo for each person, in its database.
Each folder below `plugins/` is a plugin, and its name is the ID.
Each folder below `projects/` is a [project](#projects).
The repo can have other folders, such as `personal/`, which mean nothing to the server. The [runner uses them](../../runner/docs/projects.md).

- **The address** is `<the server>/repo.git`, for all of the person's machines.
  Git sends the key of the machine's runner as the password, and the server does not look at the user name.
  The command `hyperspanner-runner credential` is a [credential helper](https://git-scm.com/docs/gitcredentials) that gives git the key, and only for the address of the machine's server.
  So the key is neither in the address nor in the clone.
- **The protocol** is version 0 of [Git's protocol over HTTP](https://git-scm.com/docs/http-protocol), without shallow clones.
  Errors are texts, which git prints.
- **The branch `main`** is what runs. Nobody can push it. The server moves it only when [the person says yes](#the-yes), [publishes a folder, goes back](#publishing-and-going-back) or removes a plugin.
  A new repo is empty, and the first yes makes `main`.
- **Other branches** are open to each machine of the person, which can push, move and delete them.
  The branch `remote/main` is the exception: the server keeps what the [remote](#the-remote) has there, and refuses a push of it.
  A branch's name has at most 100 characters. The server takes no tags.
  It keeps which machine pushed each branch last.
  Each commit that comes to a branch [asks the person for their yes](#requests-for-plugins), and git prints that after the push.
- **A push** counts as a whole: the server takes all of its branches, at most 100, or none.
  Before that, it builds each plugin that differs from the one on `main`.
  If one cannot be built or a project is not valid, the server refuses the push, and git prints the reason.
- **Limits:** the repo has at most 64 MiB as Git packs it, 256 MiB unpacked, and 200,000 objects.
  The server drops what no branch needs any more.
- **Secrets** do not belong in the repo: each machine of the person can read all of it, and the history keeps what a later commit removes.

One request at a time changes a person's repo.
A push or a yes fetches packages and builds before its turn, for three minutes at most, so that it does not hold up the others.

### The yes

1. The address `GET /api/repo/changes?branch=<name>` says what the yes would change:

   ```ts
   type FileChange = {
     path: string;
     change: "added" | "removed" | "changed";
     diff: string; // unified, or empty
     hidden: boolean; // the content differs without a diff here, since it is no text or too long
     kind: string; // empty for a plain file, and otherwise "program", "link" or "module", or what it was and is, as in "file → program"
   };
   type Changes = {
     branch: string;
     commit: string; // that the branch has now
     main: string; // the commit that `main` has now, or empty before the first one
     author: string; // of the commit, as whoever made it wrote it, like the text
     text: string;
     machineName: string; // the machine that pushed the branch, or the host of the remote for `remote/main`
     files: FileChange[]; // all that differ in the repo, also those that no build reads, such as `.env`
     plugins: { id: string; change: FileChange["change"]; parts: ("app" | "server" | "machine" | "agent")[]; packages: PackageChange[] }[]; // the packages are as for publishing
     projects: { name: string; change: FileChange["change"]; repos: string[] | null; scripts: { name: string; change: FileChange["change"] }[] }[]; // the repos after the change, or null if they stay, and the scripts that differ
     problem: string; // why the person cannot say yes, or empty
   };
   ```

   All diffs together have at most 4 MiB. The app names the files that come without one.
2. The app shows this to the person, and asks for their yes in a dialog of the system.
3. It sends the yes to `POST /api/repo/main`, as `{"branch":"<name>","commit":"…","main":"…"}` with both commits from these changes.

The server builds the plugins that differ, moves `main` to the commit, lets their [server parts](#server-parts), [machine parts](#machine-parts) and [parts for the agent](#parts-for-the-agent) run, deletes the branch, and sends each of the person's apps the new lists of plugins and projects.
It answers with `{"main":"<commit>"}`.
This can take some minutes, since the server fetches the packages of the plugins again.

The server refuses in these cases, and then changes nothing:

- The branch has another commit by now (`other_commit`), such as after another push.
- The branch `main` has another commit by now (`other_main`), so the yes would change something else than the person has seen.
- The branch lacks a commit of `main` (`behind_main`), since `main` only goes forward.
  Then merge `main` into the branch and push it again. The person has to look at the result.
  For the branch `remote/main`, which nobody can push, merge both into a new branch.
  A branch that began before the first yes shares no commit with `main`, so `git merge` needs `--allow-unrelated-histories`.
- The branch `main` has all of the branch already (`no_change`).
- A project is not valid (`bad_project`).
- The branch lacks a project that is on a machine (`project_on_machine`). The person first has to take the project [off its machine](#taking-a-project-off-its-machine).
- A plugin cannot be built (`bad_source`), or the npm registry does not answer (`no_registry`).

**A no** goes to `POST /api/repo/refuse`, as `{"branch":"<name>","commit":"<the commit that the person has seen>"}`.
Nothing that runs changes, and the branch stays, so that an agent can go on with it.

Only an app's token can answer, and never a machine's key.

### The remote

The person can name a second home for their repo, such as a private repo on GitHub.
The server pushes `main` there, and takes what others push to `main` there as a request.
It works with no other branch of the remote.

- **The address** begins with `https://`. Only a remote on the server's own computer can have `http://`.
  The server speaks version 0 of [Git's protocol over HTTP](https://git-scm.com/docs/http-protocol), and does not follow a redirect.
- **The login** comes from the file that the server's variable `HYPERSPANNER_REMOTE_LOGINS_FILE` names, and is not in the database, in the log or in an answer.
  The file is a JSON list with one login for each host and person:

  ```json
  [{ "sub": "<the person's sub>", "address": "https://github.com", "user": "<name>", "password": "<password or token>" }]
  ```

  The server sends a login only to its host, and only for the remote of the person with this `sub`.
  It does not start with a file that it cannot read, and reads the file again for each try, so a new password counts at once.
- **Setting it** takes `{"address":"https://github.com/example/plugins.git"}`, and answers as `GET` does.
  Another address takes the place of the last one. The old remote keeps what it has.
  Without a login for the host, the server refuses with `no_login`.
- **When:** the server looks at the remote after each change of `main`, every five minutes, and at each `POST /api/repo/remote/sync`.
  While the remote does not answer, it tries again every half minute.

What it does depends on the `main` of both:

1. **Both have the same commit:** nothing.
2. **The remote's `main` lacks commits of ours, or does not exist:** the server pushes, and never with force.
3. **The remote's `main` has all of ours and more:** the server fetches these commits into the branch `remote/main`, which [asks the person](#requests-for-plugins) for the [yes](#the-yes) as each branch does.
   Nothing of it runs before that. An existing repo comes into an empty one in the same way.
4. **Each has commits that the other lacks:** the server fetches them too, but pushes nothing, and `problem` says what to do.
   Merge `remote/main` and `main` into a new branch, and push that one. After the yes to it, the server can push again.

All addresses of the remote but `DELETE` answer with `{"remote":null}` or with this:

```ts
type Remote = {
  address: string;
  looked: string | null; // when the server last saw what the remote has
  pushed: string | null; // when it last pushed there
  current: boolean; // the remote had the same `main` at the last look
  problem: string; // why the last try failed, or what the person has to do, or empty
  request: "asks" | "refused" | ""; // the branch `remote/main` waits for the person, or has got a no, or does not exist
};
```

The server does not build what it fetches, so a commit with a plugin that cannot be built asks too, and the `problem` of its [changes](#the-yes) says why the person cannot say yes.

### Requests for plugins

Each machine can ask the person for a change of their plugins, also one that may not reach the others.
Nothing of what it asks for runs before the person's yes.

- **A branch:** a push asks for the [yes](#the-yes) to the branch's commit.
  The request ends with the person's answer or with the branch, and a later push replaces it.
- **A link:** `POST /api/runner/link-requests` asks the person to [link a folder](#linked-folders) of the machine.
  It takes `{"by":{"session":"<id>","title":"<title>"},"folder":"<its full path>"}`, with the `by` of [every request of an agent](#requests-of-agents).
  The runner finds the full path, without symbolic links, since the person decides by that path.
  The answer is `{"linked":false}`, or `{"linked":true}` if the folder is linked already, so that there is nothing to ask.
  The same folder does not ask twice at the same time, and a machine can have 20 such requests.
- **The answer to a link** goes to `POST /api/link-requests/answer`, as `{"machine":"<id>","folder":"…","yes":true}`.
  A yes links the folder at once, also while the machine is not connected.
  Linking the folder in another way counts as a yes too.
  If the plugin has a [part for the server](#server-parts), that part asks on its own, as in every linked folder.

The [control connection](#control-connection-of-an-app) brings each app the requests that wait, the oldest one first:

```ts
// For the branch `remote/main`, `machine` is empty, and `machineName` is the host of the remote.
type Request = { machine: string; machineName: string; asked: string } & (
  | { branch: string; commit: string }
  | { folder: string; session: string; title?: string } // the agent's session on that machine
);
```

An agent learns the rest from `GET /api/runner/all-plugins`:

```ts
type ForAgents = {
  plugins: {
    id: string;
    name: string;
    main: boolean; // the branch `main` has it
    linked: boolean; // a folder runs in place of what `main` has
    folder?: string; // only if it is on the agent's machine, like the error
    error?: string;
    off?: boolean;
  }[];
  requests: {
    asked: string;
    branch?: string;
    commit?: string;
    state?: "ahead" | "behind" | "on_main"; // the person can say yes, the branch lacks commits of `main`, or `main` has all of it
    folder?: string; // only of the agent's machine
  }[];
  answers: { branch?: string; commit?: string; folder?: string; yes: boolean; answered: string }[]; // the newest one first
};
```

The server keeps the person's last 50 answers, also those about [projects](#projects-for-agents), and shows a folder only to the machine that it is on.

### Publishing and going back

The person can commit the files of a linked folder to `main`, and can take a plugin back to an earlier state.
Each is a new commit on `main` that changes the folder of this plugin only. The history stays.

1. The address `GET /api/plugins/<id>/changes` says what would change if the person published the folder.
   With `?commit=<commit>`, it says so for going back to the state in that commit:

   ```ts
   type Changes = {
     main: string; // the commit that `main` has now, or empty before the first one
     to: string; // the hash of the linked folder's source, or the commit of the earlier state
     state: null | State; // the earlier state
     files: { path: string; change: "added" | "removed" | "changed"; diff: string; hidden: boolean }[]; // as for a branch
     packages: { name: string; before: string; after: string }[]; // those from npm that differ in the lock file, with an empty version on the side that lacks it
     parts: ("app" | "server" | "machine" | "agent")[]; // that the plugin has after the change
     problem: string; // why this cannot be done, or empty
   };
   ```

2. The app shows this to the person, and asks for their yes in a dialog of the system.
3. It sends `{"main":"…","to":"…"}` with both values from these changes, to `POST /api/plugins/<id>/publish` or `POST /api/plugins/<id>/back`.
   If `main` or the folder has changed since, the server refuses with `plugin_changed`, so the yes counts only for what the person has seen.
4. The server builds the plugin, as for [a yes to a branch](#the-yes), and refuses in the same cases if it cannot.
   Then it adds the commit and sends each app the new list.
   The yes also counts for the plugin's [server part](#server-parts), its [machine part](#machine-parts) and its [part for the agent](#parts-for-the-agent).

- **What it publishes** is the source of the last build, so what the folder runs. If the files cannot be built as they are now, it is the last version that could.
  After the person has linked another folder, the server refuses with `no_source` until that one has a build.
  It leaves `node_modules` out. If the plugin uses packages and has no `package-lock.json`, `problem` says so, and the server refuses with `bad_source`.
- **What the folder cannot show stays on `main`:** files whose names begin with a dot, links, and which files are programs.
- **After publishing,** the folder stays linked, and goes on running in place of `main`.
- **Going back ends the link,** since the folder would otherwise run in place of the earlier state. The folder itself stays as it is.
  The commit has to be one of `main`, and the plugin gets exactly the folder that it had there.

The address `GET /api/plugins/<id>/history` answers with `{"states":[State, …]}`: the last 100 commits of `main` that changed the plugin, the newest one first.

```ts
type State = {
  commit: string;
  time: string;
  author: string; // as whoever made the commit wrote it, like the text
  text: string; // the first line of the message
  current: boolean; // whether `main` has the plugin like this now
};
```

The server makes its own commits as `Hyperspanner`.

### Packages from npm

A linked folder brings the files of its packages from `node_modules`.
In the repo, that folder does not count, and the server fetches the packages that the plugin's code imports:

1. It reads which package counts, its version and its hash from the `package-lock.json` in the plugin's folder, as npm 7 or newer writes it.
2. It fetches the archive from the npm registry, whose address the variable `HYPERSPANNER_NPM_REGISTRY` can change.
   It never uses an address from the lock file, and follows no redirect.
3. It refuses an archive whose content does not fit the hash.
4. It unpacks the files for esbuild, and runs no script of a package.

An archive has at most 32 MiB, and the packages of one plugin have at most 100 MiB unpacked.
A package from elsewhere, such as from a Git repo, does not work.

### Server parts

The server part of a plugin runs in the [plugin host](#the-plugin-host), and never in the server itself.
Its build has a hash of its own, so a change to the app part alone does not start it again.

**The person's yes:** a server part runs only after the person has said yes to it.

- **On the branch `main`,** the [yes](#the-yes) that moves `main` to a commit counts for the server parts in it, since the person has seen the whole difference.
- **From a linked folder,** it needs a yes of its own.
  Until then, the plugin's `server` has the state `asks`, also if the person has linked the folder before the plugin had this part.
  The one on `main` does not run then either, since the folder runs in place of it.
  The yes counts for all that this folder brings until the link ends, also if the plugin has no server part for a while.
  If the person links the plugin to another folder, it counts only for the last build of the folder before, which runs until the new one has a build.
- **For the build of an [old plugin](#mods),** which has neither, an earlier yes still counts. Without one, the plugin asks while no folder is linked.

The app asks in a dialog of the system, and then sends `POST /api/plugins/<id>/server` with the link that it has asked about: `{"machine":"<id>","folder":"<path>"}`.
Both are null if the plugin has no link.
If the plugin has another link by now, or no server part, the server refuses it with `plugin_changed`.

**The states** after the yes:

| State           | What it means                                                                             |
| --------------- | ----------------------------------------------------------------------------------------- |
| `no_host`       | No plugin host has joined the server yet                                                  |
| `not_connected` | The plugin host is not connected, so the server does not know how the program is          |
| `starting`      | The program has not started yet, or its entry function has not returned                   |
| `running`       | The entry function has returned                                                           |
| `failed`        | The program has ended, for the reason in `error`, and the plugin host will start it again |

**The log** stays with the plugin host, since it can hold the person's text.
The server passes on the last 64 KiB when an app asks for them, and keeps nothing.

### Calls and updates

The app part of a plugin calls a function of its server part:

1. The app sends `POST /api/plugins/<id>/server/call` with `{"function":"status","args":[1,"two"]}`.
   The ID comes from the app, and not from the plugin's code.
2. The server waits until the plugin host runs the newest build of the server part, since an app can have loaded the app part of a new build before that.
   If the server part has failed or the plugin host is away, it refuses the call at once.
3. It sends the record `call` with a random ID to the plugin host, which fetches the call from `GET /api/plugin-host/calls/<that ID>`.
   The record does not have the call itself, which can be longer than a record.
4. The plugin host has the program run the function, and sends the answer to `PUT /api/plugin-host/calls/<that ID>`.
5. The server passes the answer on to the app, with the status 200.
   It is `{"value":…}`, or `{}` if the function has returned nothing, or `{"error":"…"}` if it has failed.

The arguments have at most 1 MiB, and so does the value of the answer.
A minute after the app has asked, the server answers with `call_timeout`. The function goes on, but nobody takes its answer.

**An update** goes the other way: the plugin host sends the record `update`, and the server sends it on to all apps of the person that are connected, as the record [`plugin_update`](#control-connection-of-an-app).
Its value has at most 16 KiB.
The server keeps no update for an app that is away.
It ends the connection of an app that reads so slowly that a thousand updates wait for it, and the app connects again.
An app that reaches a server part again tells the app part that it can have missed updates.
It takes this from the `server` of the [plugin](#plugins), whose state has to be `running`.

### Machine parts

The machine part of a plugin runs on the person's machines, as a program of their user beside the runner.
Its build has a hash of its own too.

**The person's yes** follows the rules for a [server part](#server-parts), but one does not count for the other.
The app sends it to `POST /api/plugins/<id>/machine`, with the same fields.
It counts for all machines of the person, also for those that join later.

**How it gets to a machine:** after the welcome, and after each change, the server sends the runner the record `parts`.
The runner then reads `GET /api/runner/parts`, and ends each program that is not in the list any more, or has another hash there.
It fetches the code of a build with the first call of it.

**The programs:**

- A program starts with the first call, and ends after ten minutes without one.
- If a program has ended by itself, the calls that wait fail, and the next call starts it again.
- It can use 512 MiB of memory, together with what it starts.
  It also counts for the limit of all sessions on the machine. If that one is reached, it ends before pi and the chat hosts do.
  A machine whose systemd cannot limit memory has neither limit.
- What a program has started ends with it.
- Its working directory is `plugins/<id>/` in the runner's state folder.
  No version of the plugin loses it, and the runner never deletes it, also not after the plugin was removed.
- It has the variables of the person's login shell, and gets no key of its own.
  As every program of this user, it can read the runner's key.
- It gets the [identity](#identities) of its machine, and has no [store](#the-store).

**The log** stays with the runner until that one ends. The server passes on the last 64 KiB, but does not wake a machine for it.

### Calls of machine parts

The app part and the server part of a plugin call a function of its machine part on one machine:

1. The app sends `POST /api/plugins/<id>/machines/<id>/call`, and the plugin host `POST /api/plugin-host/plugins/<id>/machines/<id>/call`.
   Both take and answer what a [call of a server part](#calls-and-updates) does, with the same limits.
2. The server refuses it with `asleep` if the machine sleeps.
   With `?wake=true`, it starts the machine and refuses with `waking`. The app or the plugin host then asks again each second, for up to five minutes.
3. The server sends the runner the record `call`, with a random ID and the hash of the newest build.
4. The runner fetches the call from `GET /api/runner/calls/<that ID>`.
   If that build does not run, the runner ends the one before and starts it.
5. The runner has the program run the function, and sends the answer to `PUT /api/runner/calls/<that ID>`.

As with the [store](#the-store), the server cannot check which server part calls.
So each server part can call the machine parts of all plugins of the person, and the question for the yes to a server part says so.

The machine stays awake until the call has its answer, or for a minute. A program that nobody calls does not keep it awake.

**An update** of a machine part goes to the apps as one of a server part does.
The update names the machine, since the same part can run on several machines.

### Parts for the agent

The part of a plugin for the agent is a folder with skills, extensions and prompts for pi.
Its build has a hash of its own, and is a tar file, in which each extension is one ES module.
An extension imports the packages that pi itself brings, and the modules of Node.

**The person's yes** follows the rules for a [server part](#server-parts), and does not count for another part.
The app sends it to `POST /api/plugins/<id>/agent`, with the same fields.
It counts for all machines of the person, also for those that join later.

**How it gets to a session:** each time before pi starts, the runner reads `GET /api/runner/agent-parts`, and fetches each part in the list.
So a new version, or the end of a plugin, reaches a session once pi starts again there.
The server does not tell the runner about a change.

### Tools of plugins

The file `plugin.json` can list tools for the agents, which a function of the server part or of the machine part answers.

1. When pi starts, the runner reads `GET /api/runner/tools`.
   The answer is `{"tools":[{"plugin":"tickets","name":"search","description":"…","arguments":{…}}]}`, where `arguments` is a JSON schema.
2. If the agent calls one, the runner sends `{"session":"<id>","arguments":{…}}` to `POST /api/runner/tools/tickets/search`.
3. The server looks the tool up again, and checks the arguments against its schema.
4. It passes the call on as one [of a server part](#calls-and-updates), or [of the machine part](#calls-of-machine-parts) on this same machine.
   The call has the field `by` in addition, `{"machine":"<id>","session":"<id>"}`, which makes the program run the tool with this name, and not the function.
   An app and the plugin host cannot send this field: the server refuses it with `bad_request`.
5. It answers with what the program answers, as for other calls and with the same limits.

- **Which tools there are:** those of a part that the person has said yes to.
- **Permission:** a tool of a server part can reach more than the machine can.
  So a machine gets it only if the person lets it [reach the others](#connection-from-a-machine-to-another-one), or if the plugin calls the tool `harmless`.
  The server leaves any other one out of the list, and refuses its call with `no_permission`.
- **The session** is what the runner says. The server checks only the machine.
- **A change of the tools** changes the hash of their part, so the program starts anew.

### Sessions for the programs of plugins

The server part and the machine part of a plugin can list, start, read, message, stop and archive sessions.

**The lists** come from the server alone, so they wake no machine and work while a machine is not connected.
The plugin host reads `GET /api/plugin-host/sessions`, and a runner `GET /api/runner/sessions`:

```jsonc
{ "machines": [{ "id": "…", "sessions": [Session, …] }] } // the last list of each machine, without what is archived
```

- With `?machine=<id>`, the answer has that machine only.
- A plugin gets the `runs` and the `worktrees` of each session too. Each is null if the runner or the chat host is too old to send it.
- A runner gets the sessions of its own machine, and those of the others only if the person lets it [reach them](#connection-from-a-machine-to-another-one).
  Without that, it is refused with `no_permission` if it names another machine.
- The address `GET /api/plugin-host/machines` answers as `GET /api/runner/machines` does, without `self` and `allowed`.

**All else** is for the runner of the session's machine, whose protocol says [what it does for a plugin](../../runner/docs/protocol.md#sessions-and-plugins):

- The plugin host opens `GET /api/plugin-host/machines/<id>/connect`, which goes on as for an [app](#connection-from-an-app-to-a-runner).
  The record `connect` says `"plugins": true`, and the runner then does only what a plugin may do.
- A runner takes the [connection to another machine](#connection-from-a-machine-to-another-one), with the permission that this needs.
- With `?wake=true`, a machine that sleeps starts. The plugin host asks for that for everything but reading, for which the plugin decides.

The plugin host and the runner take the plugin's ID from the program that asks.
The server cannot check this ID, as with the [store](#the-store).
So each server part can manage the sessions on all machines of the person, and the question for the yes to a server part says so.

### Events for server parts

The server tells the plugin host what happens on all machines of the person, and the plugin host tells each program that runs.
Machine parts do not get these events.

```jsonc
{ "t": "event", "event": { "type": "session_finished", "on": "<the machine's ID>", "session": { "id": "…", "title": "…", … } } }
{ "t": "event", "event": { "type": "machine_created", "machine": { "id": "…", "name": "…", "connected": false, "asleep": false } } }
```

| `type`              | When the server sends it                                                                                             |
| ------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `session_started`   | A list has a session that the last one did not have                                                                  |
| `session_finished`  | The session's count `finished` has grown. There is one event for each run                                            |
| `session_failed`    | The same for `failed`                                                                                                |
| `session_asks`      | The same for `questions`. The text of the question is not in the event                                               |
| `session_archived`  | A session is now among the archived ones, or the server has archived it to [delete its machine](#deleting-a-machine) |
| `machine_created`   | The person has added a machine, or it is to be created                                                               |
| `machine_connected` | The runner has connected, and the server did not take the machine for connected                                      |
| `machine_sleeps`    | The machine is to [sleep](#sleep)                                                                                    |
| `machine_deleted`   | The machine was deleted or removed                                                                                   |

- **The counts** are the `runs` of a [`Session`](../../runner/docs/protocol.md#records-of-the-runner), which its chat host keeps.
  So the server learns of a run or a question that began and ended between two lists.
  If one of the two lists has no `runs` for a session that is in both, the server sends none of these three events for it.
- **Nothing is sent twice:** the server replaces a list and finds out what is new in one step, so a restart repeats nothing.
  The first list of a machine brings no events.
- **A list that the server cannot read** for the events brings `{"type":"events_missed"}` in their place.
- **Nobody keeps an event.** One that comes while the plugin host is not connected is lost.
  After a lost connection, the plugin host tells the programs that went on with the event `{"type":"events_missed"}`.
  A program gets that too once 1000 events wait for it and it has missed the next ones.
- **Nobody waits:** the server does not wait for the plugin host, and the plugin host does not wait for a program.
- **A restart of the server** is no new connection of the machines.
  The column `connected` of a machine stays as it was, and if its runner comes back within two minutes, there is no `machine_connected`.

### The store

The server keeps a JSON value for each key of a plugin that has a server part.
Values and keys have at most 1 MiB together for each plugin, and a key has 1 to 1000 bytes.
The store goes once neither `main` nor a linked folder has the plugin, since another plugin can get the same ID later.
It stays while the plugin is off, and after the person goes back to an earlier state.
Every other change leaves it as it is, such as the end of a link while `main` has the plugin.

| Address below `/api/plugin-host/plugins/<id>` | What it does                                                         |
| --------------------------------------------- | -------------------------------------------------------------------- |
| `GET /store`                                  | Lists the keys, as `{"value":["a","b"]}`                             |
| `GET /store/value?key=…`                      | Gives out a value, as `{"value":…}`, or `{}` if there is no such key |
| `PUT /store/value?key=…`                      | Keeps the value in the body. It answers 204                          |
| `DELETE /store/value?key=…`                   | Deletes the key, also if there is none. It answers 204               |

The plugin host takes the plugin's ID from the program that asks, so a program cannot name another plugin by mistake.
The server cannot check this, since every server part can read the key of the plugin host, and so the store is not for secrets.
What the server checks is that the plugin belongs to the person of this plugin host, and that its server part may run.

### The plugin host

The plugin host is the runner's program in a mode of its own, `hyperspanner-runner plugins`, in a container beside the server.
It runs the server parts of one person, each in a Node process of its own.
It reaches the server at its public address, as a runner does, so its network needs neither the database nor the server's port.

1. The person gets a token on the server's page “Plugin host”.
   It works once, and for an hour.
2. They set it as the variable `HYPERSPANNER_PLUGIN_HOST_TOKEN` of the container.
3. The plugin host exchanges it for its key with `POST /api/plugin-host/join`, which takes `{"token":"…"}` and answers with `{"key":"…"}`.
   It keeps the key in its state folder, and a token that it has used already does not matter.
4. It opens its [control connection](#control-connection-of-the-plugin-host), and runs what the server lists.

A person has one plugin host.
If another one joins, the key of the one before stops working, and it ends its programs.
While the plugin host cannot reach the server, its programs go on.

**The programs:**

- The next build starts once the one before has ended. A program has five seconds to end after the signal `SIGTERM`.
- A program that has ended by itself starts again, after one second at first, and after twice the pause each time, up to five minutes. After a minute without an end, the pauses begin anew.
- The plugin host adds up the memory of a program and of those that it has started, four times a second, and ends them all at more than 256 MiB.
  It knows them by their process group. One that leaves this group, such as with `detached` in Node, counts only for the limit of the container, and ends only with that.
- A program cannot be kept from reading what the container holds, such as the key of the plugin host. This key only opens the addresses for the plugin host, which give out the server parts, their [stores](#the-store) and their [identity](#identities), and the calls that wait for an answer, and which let a plugin [manage sessions](#sessions-for-the-programs-of-plugins).
- A program asks the plugin host for its store, for an identity or for sessions over a file of its own, and gets the answer over another one. The module `hyperspanner/program` does that.

### Mods

Plugins used to be called mods, which the runners built.
The server has kept their builds, without a source, and ended their links.
It did the same with the plugins from before it had the Git repo.
Such a build runs until a folder is linked for the plugin, or `main` has it.
Its ID is the name of its last folder in small letters, or a made-up one if two had the same name.
An app loads such a build, whose `api` is 1, as it loads a plugin.

An app or a runner from that time works with a newer server, apart from plugins, until it is updated:

- It asks at addresses with `mods` in place of `plugins`, which do not exist any more, and ignores the record `plugins`.
- So the old app shows no plugins, and the old runner sends none.

## Projects

A project is a folder below `projects/` on the branch `main` of the person's [Git repo](#the-git-repo).
The server reads the projects when `main` moves, and knows on which machine each one is.
The runner of that machine [sets it up](#setting-up-a-project).

The folder's name is the name of the project, with the same rules as the [ID of a plugin](#plugins).
Its file `project.json` has at most 16 KiB, and says what the project needs:

```jsonc
{
  "description": "The web shop and its API",
  "repos": ["https://github.com/example/shop.git", "git@github.com:example/shop-api.git"], // at least one
  "size": { "cpus": 4, "memoryMiB": 8192, "diskGiB": 60 }, // of a new machine for the project
  "timeout": 90 // how many minutes each script of the project has, from 1 to 1440
}
```

Only `repos` is required, and other fields are refused.
What the `size` leaves out is as in `POST /api/machines`.

- **The address of a repo** begins with `https://`, `http://` or `ssh://`, or is the short form for SSH, such as `git@github.com:example/shop.git`.
- **A login in an address** is refused, since every machine of the person can read the file.
  For `https://` and `http://`, this also holds for a name without a password, since a token can stand there.
- **The folder of a repo** has the last part of the address as its name, without `.git`.
  Two repos of a project cannot have the same one.
- **A branch with an invalid project** is refused, at the push and at [the yes](#the-yes). It can have at most 500 projects.

The apps get the list with their [control connection](#control-connection-of-an-app), in the order of the names:

```ts
type Project = {
  name: string;
  description: string; // empty if project.json has none
  repos: string[];
  folders: string[]; // the name of each repo's folder in the project's folder, in the order of the repos
  size: null | { cpus: number; memoryMiB: number; diskGiB: number };
  timeout: number | null;
  machine: string | null; // the ID of the machine that the project is on
  machines: string[]; // the IDs of all machines that have or had it, without those that are removed
  setup: Setup | null; // how far it is set up there, or null if the machine's runner has not said it
  updateEvery: number | "never" | null; // days, or null for the person's setting
  leaving: Leaving | null; // how far it is on its way off the machine
};
```

- **On a machine:** `PUT /api/projects/<name>/machine` takes `{"machine":"<id>"}`.
  A machine can have several projects, and need not be connected.
  A project is on one machine at a time, so the server refuses with `on_machine` if it is on another one.
- **Off it:** a project [leaves its machine](#taking-a-project-off-its-machine) in a few steps, since its `teardown` runs first.
- **If the machine is deleted** or removed from the list, its projects are on no machine.
- **A project on a machine has to stay on `main`.**
  The server refuses a branch without it with `project_on_machine`, since its `teardown` would be gone.
- **If `main` loses the project,** the server forgets its machines.
  A later project with the same name is on no machine.

On its machine, a project has the folder `~/projects/<name>/`, with a folder for each repo in it.
A [session](../../runner/docs/protocol.md#records-of-the-runner) belongs to a project if it is on one of the project's `machines`, and its `project` is the project's name.
So the sessions of a project stay together if it moves to another machine.

### A new project

An app can add a project without a clone of the repo. The request `POST /api/projects` has what the person has filled in:

```jsonc
{
  "name": "shop",
  "repos": ["https://github.com/example/shop.git"],
  "size": { "cpus": 4, "memoryMiB": 8192, "diskGiB": 40 }, // of a new machine for it. It can be missing
  "setup": "#!/bin/bash\nset -eu\nnpm ci\n" // the script setup, or empty for a project without one
}
```

The server makes a commit on `main` that adds `project.json` and the script, which Git then knows as a program.
Nobody gives a yes to this commit at the server, so an app has to ask the person before it sends the request.

- The server refuses a name that `main` has already (`project_exists`), and a project that is not valid (`bad_project`).
- The script has at most 256 KiB, and begins with `#!`. Its lines end as on Linux, whatever the request has.
- The project is on no machine at first.

### Setting up a project

The [docs of the runner](../../runner/docs/projects.md) say how it sets up a machine and its projects with the scripts in the person's repo.

1. The server sends the runner of each of the person's machines the record `projects`: after the welcome, and after each change of `main` and of the machine of a project.
2. The runner reads its list with `GET /api/runner/projects`:

   ```jsonc
   {
     "main": "…", // the commit that the projects are of, or empty if there is none yet
     "shared": "…", // changes with the folders outside of projects/, personal/ and plugins/
     "personal": { "folder": "…", "every": 7, "asked": "" },
     "projects": [
       // in the order of the names
       {
         "name": "shop",
         "repos": ["https://github.com/example/shop.git"],
         "timeout": 0, // in minutes, and 0 is an hour
         "folder": "…", // the hash in Git of the project's folder, or empty if there is no such folder
         "every": 7, // the days between two automatic updates, or 0 for none
         "asked": "…", // a new one each time the person asks for an update
         "leaving": { "id": "…", "step": "looking", "skip": true } // only if the project is to leave the machine
       }
     ]
   }
   ```

3. It runs what is due, one step at a time.
4. After each change, and after it has connected, it sends how far everything is with `PUT /api/runner/setups`, as `{"machine":Setup,"projects":{"shop":Setup, …}}`.
   The server keeps the last one, and sends the apps the new lists.

```ts
type Setup = {
  state: "waiting" | "running" | "failed" | "done";
  step?: "fetch" | "clone" | "setup" | "update" | "teardown" | "looking" | "deleting"; // the one that runs or has failed
  error?: string; // why it has failed, with the end of its output, for the person
  ran?: string; // when a setup or an update has worked last
  waitsSince?: string; // since when an automatic run waits for the agents on the machine

  outOfDate: boolean; // only for the apps

  // Only from the runner:
  folder?: string; // the hashes with which setup has worked last
  shared?: string;
  asked?: string; // the last request for an update that is done, or empty
  left?: { id: string; step: string; loss?: Loss; error?: string }; // how a step of leaving has ended
};
```

- **The steps:** a machine has `fetch`, for the person's repo, and then `setup` or `update`, for the script in `personal/`.
  A project has `clone`, for its repos, and then `setup`. An update of a project has the step `update` only.
  The steps `looking`, `teardown` and `deleting` are of a project that [leaves](#taking-a-project-off-its-machine).
- **Waiting:** a project waits until the `setup` of its machine has worked, and then until the projects before it have ended.
- **The server's copy can be old,** like the [list of sessions](#lists-of-sessions): a machine that is not connected has not seen what has changed since.
  A project that is new on a machine does not wake it, and is set up once the machine runs.
- **An older runner** ignores the record, and the `setup` stays null.

#### The output of a script

The server has only the end of what a failed script has printed, as part of the `error`.
An app gets more with `GET /api/projects/<name>/output`, and with `GET /api/machines/<id>/personal/output` for `personal/`:

```jsonc
{ "step": "setup", "output": "…" } // the step is empty if none has run
```

It is for the step that has begun last, also while that step runs: `clone`, `setup`, `update` or `teardown`.
The server asks the runner each time, which sends at most the last 64 KiB. The server neither keeps the output nor logs it.
The request does not wake a machine: without its runner, the server refuses with `not_connected`.

### Updating a project

The runner decides when a script runs, by [these rules](../../runner/docs/projects.md#when-a-script-runs-again).
The server gives it the person's settings and requests, and tells the apps how each project stands:

| The project is                | In its `setup`                                            |
| ----------------------------- | --------------------------------------------------------- |
| up to date                    | the `state` is `done`, and `outOfDate` is false           |
| out of date                   | `outOfDate` is true                                       |
| being updated                 | the `state` is `running`                                  |
| failed                        | the `state` is `failed`                                   |
| waiting for the agents to end | `waitsSince` is there, with the state from before the run |

Most of these waits are short, so an app need not show one that is younger than a day.

- **Out of date:** the server compares the hashes of the runner's last report with those of `main`, so it also knows this of a machine that sleeps.
  The project's own folder counts, and so does each folder outside of `projects/`, `personal/` and `plugins/`, since a script can use it.
  The `setup` of a machine says the same about `personal/`.
- **The setting** is in `GET /api/settings`, as `{"sleepAfter":30,"updateEvery":7,"personalUpdateEvery":null}`, and `PATCH /api/settings` takes each of them.
  The `updateEvery` is a whole number of days, from 1 up to a year, or `"never"`. It is 7 at first.
  The `personalUpdateEvery` is for `personal/`. With `null`, `personal/` follows the other one.
  The request `PATCH /api/projects/<name>` with `{"updateEvery":1}` gives a project a time of its own, and `null` takes that back.
- **Now:** `POST /api/projects/<name>/update` runs the scripts at once, also if the person has turned automatic updates off or if an agent works.
  It wakes a machine that sleeps. If nothing can wake the machine, the server refuses with `not_connected`.
  The request `POST /api/machines/<id>/personal/update` does the same for `personal/`.
- **An automatic run never wakes a machine.** A machine that is awake does not go to sleep before a run that is due.

### Taking a project off its machine

The request `POST /api/projects/<name>/leaving` with the body `{}` takes a project off its machine, and wakes the machine for that.
It also works if the project is on no machine.
The answer comes at once, and the app then finds in the list of projects how far it is:

```ts
type Leaving = {
  id: string; // a new one for each request
  step: "looking" | "asking" | "teardown" | "deleting" | "failed";
  skip?: boolean; // without teardown
  loss: Loss | null; // what would be lost, or what the person has confirmed
  confirms?: string; // the ID that the person has confirmed
  error?: string; // why the last step has failed
};
```

1. **`looking`:** the runner looks for what would be lost with the project's folder, as it does [before a machine is deleted](#deleting-a-machine).
   It also names files that are in the folder beside the repos.
   It looks only at the project's folder, and at the sessions that work there or have a worktree of a repo there.
2. **`asking`:** if something would be lost, the server asks. The `loss` has the same form as that of a machine.
   The project stays in use until the person sends `{"confirm":"<id>"}` with the `id` that the app has shown.
3. **`teardown`:** the runner closes the project's sessions and ends its [terminals](../../runner/docs/protocol.md#terminals), runs the project's script `teardown`, and looks again.
   If something would be lost that the person has not confirmed, the server asks again.
   No session and no terminal can start in the project's folder from now on.
4. **`deleting`:** the runner deletes the folder, with the worktrees of the project's sessions. These sessions stay in the list, closed.
   Then the project is on no machine.

- **If `teardown` fails,** or another step does, the step is `failed`, and the project stays.
  A new request tries it again.
  With `{"skip":true}`, also together with `confirm`, the project leaves without its `teardown`, and without those of the sessions' worktrees. This also ends a `teardown` that runs.
- **To have the project stay,** the person sends `DELETE /api/projects/<name>/leaving`.
  After a `teardown`, the runner then sets the project up again. In the step `deleting`, the server refuses this with `leaving`.
- **If nobody can reach the machine,** the `loss` has an `unchecked` that says why.
  After the person's yes, the server takes the project off without the runner, and its folder stays there.
- **If a machine is deleted,** the `teardown` of its projects does not run.

### Projects for agents

An agent changes projects as it changes plugins: it pushes a branch, which asks for the [yes](#the-yes).
For the rest, the runner of its machine has these requests.
Those with `POST` have the `by` of [every request of an agent](#requests-of-agents).

- **The list:** `GET /api/runner/all-projects` works on every machine. It does not have the error of a setup, since that can have a part of the output:

  ```ts
  type ProjectsForAgents = {
    projects: {
      name: string;
      description?: string;
      repos: string[];
      machine: string | null;
      setup?: Setup;
      leaving?: string; // the step, if the project is to leave its machine
    }[];
    machines: { machine: string; name: string; setup?: Setup }[]; // how the folder `personal/` is on each
    requests: ( // that wait for the person
      | { branch: string; commit: string; state: string; asked: string } // as for the plugins
      | { project: string; machine: string; asked: string }
    )[];
    answers: { branch?: string; commit?: string; project?: string; machine?: string; yes: boolean; answered: string }[]; // the newest one first
  };
  ```

- **On a machine:** `POST /api/runner/project-requests` asks the person to put a project on a machine.
  It takes `{"by":{…},"project":"shop","machine":"<id>"}`. Without a `machine`, it is the agent's own.
  The person always has to say yes, also if the agent's machine may reach the others, since the machine can then read the project's secrets.
  The answer is `{"placed":false,"machineName":"…"}`. The field `placed` is true if the project is there already, so that there is nothing to ask.
  The same request does not ask twice at the same time, and the agents of a machine can have 20 that wait.
- **The person's answer** goes to `POST /api/project-requests/answer`, as `{"project":"shop","machine":"<id>","yes":true}`.
  If the person puts the project on this machine in another way, that counts as a yes too.
  All requests for a project end once it is on a machine. They also end with the project, and with the machine that asks or that is asked for.
- **An update** does not need a yes, since it runs only what is on `main`. Otherwise, it works as [for an app](#updating-a-project).
- **The output** comes as `{"setup":Setup,"pending":false,"step":"setup","output":"…"}`, with the error in the `setup`.
  The field `pending` is true if somebody has asked for an update that has not begun. The rest is then about the run before it.

An agent can update a project on its own machine, and read its output there.
For another machine, the server refuses both with `no_permission`, unless the person lets the agent's machine reach the others.

The [control connection](#control-connection-of-an-app) brings each app the requests that wait, the oldest one first:

```ts
type ProjectRequest = {
  project: string;
  machine: string; // where the project is to go
  machineName: string;
  asked: string;
  by: { machine: string; machineName: string; session: string; title: string };
};
```

## Identities

The server signs tokens with which a machine or a server part logs in to another service, such as OpenBao.
[identity.md](identity.md) has the setup, the claims, and what such a token is worth.

- A runner or the plugin host sends `{"audience":"<receiver>"}`, and the answer is `{"token":"<JWT>"}`.
  The token is valid for five minutes.
- The request does not name a machine, a person or a project: the key that comes with it decides the subject.
  For a machine, the token also names its owner and the projects that are on it at this moment.
  So a runner can only get a token for its own machine, and a removed one gets none.
- The private key is in the file that `HYPERSPANNER_IDENTITY_KEY_FILE` names, and never in the database.
  The server reads it when it starts, and does not start if it cannot use it.
- The log has the subject and the audience of each token, and never the token.
- Without the variable, all four addresses answer with `no_identity`.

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
- The size of a record to a runner, which is at most 32 KiB.
  A longer one ends the connection of an old runner, and with it the download of its update.
  So the server only tells a runner that its list of plugins or projects has changed, and the runner reads the list with a request.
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

| Code | Why                                                                                                                                              |
| ---- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| 4001 | The token or key does not work any more, or not for this connection. The reason is the code of the refusal, such as `removed` or `no_permission` |
| 4004 | The person removed the machine at the other end                                                                                                  |
| 1001 | The other side of a connection to a runner has ended                                                                                             |
| 1008 | The runner did not say hello within ten seconds                                                                                                  |
| 1012 | The server is stopping, such as for an update                                                                                                    |

With 1001, the reason is `updating` if the runner restarts since it [updates itself](#updates-of-a-runner).

After any end but 4001 and 4004, the app and the runner connect again.
The runner does so to another machine only if it [needs to](../../runner/docs/protocol.md#sessions-on-other-machines).
After 4001, the app asks the server once more, since the refusal has the text for the person.
After 4004, the app tries again until the list of machines comes without this one.
The server ends a connection within half a second.
A side that has not read everything by then does not get the code.

### Control connection of an app

Each message of a control connection holds one record in JSON, with its kind in `t`.
One to a runner or to the server has at most 32 KiB.
Both sides ignore a record whose kind they do not know.

The server sends the first record:

```jsonc
{ "t": "welcome", "v": 1, "version": "…" }
```

- The `v` is the version of this protocol, `ProtocolVersion` in `server/internal/server/control.go`.
  Raise it with a change that breaks existing apps or runners.
- The `version` is the server's build.
  If the app is of another one, it shows the command that installs the server's.

Then it sends the lists of the person's [machines](#machines), [plugins](#plugins), [projects](#projects) and [requests for plugins](#requests-for-plugins) and [for projects](#projects-for-agents), now and after each change:

```jsonc
{ "t": "machines", "machines": [{ "id": "…", "name": "devbox", "asks": true, "shortName": "devbox", "setup": Setup, "web": "https://{port}--devbox.apps.example.com" }, …] } // in the order in which they were added
{ "t": "plugins", "plugins": [Plugin, …] }
{ "t": "projects", "projects": [Project, …] }
{ "t": "requests", "requests": [Request, …] } // what the agents ask the person for
{ "t": "project_requests", "project_requests": [ProjectRequest, …] }
```

After the first lists, it names each machine that has a [list of sessions](#lists-of-sessions), and later each machine whose list is new:

```jsonc
{ "t": "sessions_changed", "machine": "…" } // the ID of the machine: fetch its list
```

It also passes on each [update](#calls-and-updates) of a server part or a machine part:

```jsonc
{ "t": "plugin_update", "plugin": "…", "value": … } // the value is any JSON
{ "t": "plugin_update", "plugin": "…", "machine": "…", "value": … } // from the machine part on this machine
```

An app that connects again fetches these lists again, since they can have changed meanwhile.
If a list changes several times before the app has read the record, the app can get one record for all of these changes.

The app opens a [connection to the runner](#connection-from-an-app-to-a-runner) of each machine in the list, and ends the one to a machine that is not in it any more.
The list does not say whether a machine is connected, which `GET /api/machines` does.
The `shortName` is the one in its [web addresses](#web-addresses), and is there without the second domain too.
The app makes its name for [SSH](#ssh-connection-to-a-machine) from it.
If a machine has `asks`, its [deletion](#deleting-a-machine) waits for the person's answer, so the app should show that wherever the person is.

An app does not send any records yet.

### Control connection of a runner

The runner sends the first record, its hello, and the server answers with its `welcome`:

```jsonc
{ "t": "hello", "v": 7, "version": "…" }   // from the runner: its version of these records, and its build
{ "t": "welcome", "v": 1, "version": "…", "sha256": "…", "machine": { "id": "…", "name": "devbox", "web": "https://{port}--devbox.apps.example.com" }, "asleep": false } // from the server: its build, the archive with its runner, which machine this is, the form of its web addresses, and whether it is about to be stopped
{ "t": "connect", "id": "…", "app": "Ada's Mac" } // from the server: this app wants to reach the runner
{ "t": "connect", "id": "…", "machine": { "id": "…", "name": "laptop" } } // the same for another machine of the person
{ "t": "connect", "id": "…", "server": true } // the same for the server itself, which deletes the machine
{ "t": "connect", "id": "…", "plugins": true } // the same for the plugin host, since a server part manages sessions
{ "t": "connect", "id": "…", "for": "port", "port": 5173 } // from the server: open a connection to this port of the machine
{ "t": "connect", "id": "…", "for": "ssh", "key": "ssh-ed25519 …" } // from the server: open a connection to an sshd that lets in this key
{ "t": "connect", "id": "…" } // the runner's answer if nothing listens at the port, or with an "error" if it could not connect for another reason
{ "t": "connect", "id": "…", "asleep": true, "error": "…" } // the runner's answer for SSH if the machine is about to be stopped, so that the app asks again
{ "t": "plugins" } // from the server, after the welcome and after each change: read the list of linked folders
{ "t": "projects" } // from the server, at the same times: read the list of projects
{ "t": "folder", "id": "…", "folder": "~/plugins/clock" } // from the server: does this folder exist?
{ "t": "folder", "id": "…", "folder": "/home/ada/plugins/clock" } // the runner's answer, with the same ID
{ "t": "folder", "id": "…", "error": "the folder /home/ada/plugins/clock does not exist" } // or this one
{ "t": "update", "version": "…" } // from the runner: it updates itself to this build
{ "t": "update", "version": "…", "error": "…" } // from the runner: it could not, and does not try again by itself
{ "t": "update" } // from the server: the person wants the runner to try again
{ "t": "needs", "needs": [Need, …] } // from the runner, after the welcome and after each change: what needs the machine
{ "t": "sleep", "id": "…" } // from the server: does something need the machine? If not, start nothing new
{ "t": "sleep", "id": "…", "needs": [] } // the runner's answer, with the same ID
{ "t": "wake" } // from the server: the machine goes on after all
{ "t": "parts" } // from the server, after the welcome and after each change: read the list of the machine parts
{ "t": "call", "id": "…", "plugin": "…", "hash": "…" } // from the server: fetch this call, and have this build of the machine part answer it
{ "t": "log", "id": "…", "plugin": "…" } // from the server: send the log of this machine part to PUT /api/runner/logs/<id>
{ "t": "plugin_update", "plugin": "…", "value": … } // from the runner: send this on to the apps
{ "t": "output", "id": "…", "project": "shop" } // from the server: send the output of this project's last script to PUT /api/runner/logs/<id>?step=<step>. An empty name is for personal/
```

A runner whose `v` is 1 does not know the `machine` of a `connect`, and would take the other machine for an app.
So the server does not ask it, and refuses the other machine with `old_runner`.
One whose `v` is below 3 does not know `parts`, `call`, `log` and `plugin_update`. The server sends it none of them, and refuses a call with `old_runner`.
One whose `v` is below 4 does not look at the `for` of a `connect`, and would take the connection for one of an app.
So the server does not ask it for a port, and the page of a web address says that the runner is too old.
One whose `v` is below 5 does not know the `plugins` of a `connect`, so the server refuses the plugin host with `old_runner`.
One whose `v` is below 6 does not know the `for` with the value `ssh`. The server refuses the app with `old_runner`.
One whose `v` is below 7 does not know `output`, and the server refuses a request for an output with `old_runner`.

The `for` of a `connect` says what the connection is for. Without it, the connection is one to the runner itself.
A runner does not answer a `for` that it does not know.

The path in the runner's answer does not contain a symbolic link, so that two ways to one folder give the same plugin.

**Two runners with one key,** as after a virtual machine was cloned: the server pings the one that is connected.
If it answers within two seconds, the server refuses the new one with `same_key`.
Otherwise the new one takes its place, as after a network cut.

### Control connection of the plugin host

The records are like those of a runner:

```jsonc
{ "t": "hello", "v": 7, "version": "…" }   // from the plugin host
{ "t": "welcome", "v": 1, "version": "…" } // from the server, with the same fields as for an app
{ "t": "plugins" } // from the server, after the welcome and after each change: read the list of the server parts
{ "t": "program", "plugin": "…", "hash": "…", "state": "failed", "error": "…" } // from the plugin host, for each program after the welcome, and after each change
{ "t": "log", "id": "…", "plugin": "…" } // from the server: send the log of this plugin to PUT /api/plugin-host/logs/<id>
{ "t": "call", "id": "…", "plugin": "…" } // from the server: fetch this call, and have the plugin answer it
{ "t": "update", "plugin": "…", "value": … } // from the plugin host: send this on to the apps
{ "t": "event", "event": { "type": "…", … } } // from the server: tell this to each program that runs
```

An `error` has at most 4 KiB.
The [events](#events-for-server-parts) begin after the welcome.
A plugin host from before them ignores the record.
For two plugin hosts with one key, the same holds as for two runners.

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

### Connection to a port of a machine

The server opens these for the requests to a [web address](#web-addresses), and no app or machine can ask for one.

1. The server sends the record `connect` with `"for": "port"` to the machine's runner, with a random ID that works once.
2. The runner connects to the port at `127.0.0.1`, and at `::1` if that does not work, never at another computer.
   If neither works within three seconds, it says so with the record `connect`.
3. The runner opens `GET /api/runner/connect/<that ID>`, and passes everything on between the two, unread.

The messages are as for an [app](#connection-from-an-app-to-a-runner), with one difference.
If the program at the port ends its connection, the runner sends a binary message without anything in it.
The server can then read the rest at its own pace, and ends the connection.
If that connection breaks off instead, the runner ends this one with 1011.
If the server ends the connection, the runner ends the one to the port.

### SSH connection to a machine

An app opens one for each connection of a program such as `ssh`, `scp` or an editor.
It needs no open port on the machine.

1. The app opens `GET /api/machines/<id>/ssh?key=<key>`, with `&wake=true` if a sleeping machine has to start.
   The key is the public part of the app's own key, as in `ssh-ed25519 AAAA…`, without a comment.
   It has to be encoded for an address, since it has a space and can have a `+`.
2. The server sends the record `connect` with `"for": "ssh"` and the key to the machine's runner, with a random ID that works once.
3. The runner starts an `sshd` for this connection alone, as its own user.
   If that does not work, it says so with the record `connect`, and the server refuses the app.
   On a machine without `sshd`, the text says what to install.
4. The runner opens `GET /api/runner/connect/<that ID>`.
   It first sends one line of JSON, and after that passes everything on between the two, unread:

   ```jsonc
   { "user": "ubuntu", "hostKey": "ssh-ed25519 AAAA…" }
   ```

   The `user` is the only one who can log in.
   The `hostKey` is the key by which `ssh` knows this machine. It stays the same as long as the runner keeps its state folder.
   The app gets it over the connection to the server, so nobody has to confirm it.

The rest is as for a [connection from an app to a runner](#connection-from-an-app-to-a-runner).

On the person's computer, `ssh` needs the `user` before it connects, but only this connection tells it.
So before the first login to a machine, the settings of the app have `ssh` run a command, which opens a connection for that line alone.
The app keeps the `user` and the `hostKey` in files that `ssh` reads, and renews them with each connection.
If the `user` has changed, this one connection fails, and the next one works.

The [runner's protocol](../../runner/docs/protocol.md#ssh) says what the `sshd` allows, and what ends with the connection.

### Connection from a machine to another one

The person can allow a machine to reach their other machines, which nobody else can change.
The permission goes one way: the others do not reach this machine by it.
It gives every program of the user on that machine the full use of all the others, since such a program can read the runner's key.
Such a program can also send the [requests of agents](#requests-of-agents).

1. The runner opens `GET /api/runner/machines/<id>/connect` with its key.
   Without the permission, the server refuses it with `no_permission`, whatever the ID is.
   A machine of another person is `no_machine`, as one that does not exist.
2. The server and the other runner go on as for an [app](#connection-from-an-app-to-a-runner).
   The record `connect` names the machine that asks, and not an app.
   So the other runner knows it from the server, and does not need to believe what the connection says.

If the person takes the permission back, the server ends the connections that the machine has opened to others, with 4001 and the reason `no_permission`.
Its control connection, those of the apps to it and those of other machines to it go on.
The server also looks at the permission each time it repeats the check of the key.

The address `GET /api/runner/machines` works without the permission:

```jsonc
{
  "machines": [{ "id": "…", "name": "devbox", "connected": true, "asleep": false }], // all of the person's, in the order in which they were added
  "self": "…", // the ID of the machine that asks
  "allowed": false // it can connect to the others
}
```

### Requests of agents

With the same permission, the agents of a machine can manage the person's machines.
Without it, the server refuses each of these requests with `no_permission`, also one about the agent's own machine.
A machine that an agent creates does not get the permission itself.

The requests with `POST` have a body with `by`, which names the agent's session: `{"by":{"session":"<id>","title":"<title>"}}`.
The title is null if the session has none.
The server knows the machine from the key, and cuts a title after 100 characters.
It writes the machine and the session into its log beside each action, and keeps them only with a request to delete.
Each answer comes as `{"machine":{…},"kept":false}`.
The `machine` is as for [an app](#machines), and `kept` is true if the person has said no to the last request to delete it.

- **Creating:** `POST /api/runner/machines` also takes a `name`, a `size` and an `attempt`, a text of up to 100 characters that the runner makes up.
  The answer comes at once, and `GET /api/runner/machines/<id>` then says how far the machine is.
  A repeat with the same `attempt` answers with the machine that the first one created.
- **Starting:** `POST /api/runner/machines/<id>/start` does what it does for the person.
- **Stopping:** `POST /api/runner/machines/<id>/stop` stops a machine only if nothing needs it.
  The server asks the machine's runner, as before the machine [goes to sleep](#sleep), so the answer can take 30 seconds.
  If something needs the machine, the server refuses with `needed`.
  If nobody can say that, it refuses too, such as with `not_connected`, `no_answer` or `creating`, and the machine goes on.
- **Deleting:** `POST /api/runner/machines/<id>/deletion` only asks the person, as [above](#deleting-a-machine).
  The request stays with the server until they answer it in an app or on a page.
  A second request changes nothing while the machine has a deletion.
  After a yes, the machine is `no_machine` once it is deleted.

Only a machine that the server has created can be started, stopped and deleted.
Any other is `no_backend`.

## What the server keeps

The server keeps its data in PostgreSQL, and brings the tables up to date when it starts.
It does not start with the database of a newer server.
Each token, code and secret has 32 random bytes, and the database holds only its SHA-256.
The titles of sessions are the person's text, so the server writes them only to its database, and never to its log.
The same holds for the title beside a request of an agent, which a [request for a link](#requests-for-plugins) or [for a project](#projects-for-agents) keeps until it ends, and for the paths, files and commits that a [deletion](#deleting-a-machine) or a project on its [way off a machine](#taking-a-project-off-its-machine) would lose, which the database has until that ends.
The output of a [setup](#setting-up-a-project) that has failed is in the database until the next one, and not in the log.
The [Git repos](#the-git-repo) are in the database too, and so in its backup.
Of a [remote](#the-remote), the database has the address, but not the login.
The row of a removed app or machine stays, so that the server can say why it refuses the token or key.

Run one server for each database.
An app or a machine that is removed on one server would stay connected to another for up to 30 seconds.
An app also reaches only the runners that are connected to the same server.
