# Backends (version 1)

A backend is a program that creates and controls machines on one infrastructure.
The server starts it once for each action, and can use any program that keeps to this page.
The variable `HYPERSPANNER_BACKEND` of the server names the program.
Hyperspanner ships one, `hyperspanner-proxmox`, for [Proxmox VE](deploy/proxmox.md).

The program reads one JSON object from its input, and writes one to its output.
It takes its settings from its environment, and writes its log to the error output.
It ends with the code 0 if the action has worked, and else with another one.

Of the server's environment, the program gets only `PATH`, `HOME`, and the variables that begin with its own name in capitals, with `_` for each other character.
So `hyperspanner-proxmox` gets those that begin with `HYPERSPANNER_PROXMOX_`.
The server keeps the name of the program with each machine, and leaves the machines of a program with another name alone.

## Requests

```json
{
  "version": 1,
  "action": "create",
  "id": "3f0c5a52-7d0e-4c0a-9a43-0a4b6f0f1c11",
  "size": { "cpus": 4, "memoryMiB": 8192, "diskGiB": 40 },
  "server": "https://hyperspanner.example.com",
  "token": "<the machine's one-time token>"
}
```

The disk cannot be smaller than the one that the program copies for a new machine.
The `id` is the one that the machine has on the server.
It holds up to 48 lower-case letters, digits and dashes.
Each request has the `version`. A program refuses a version that it does not know.

| Action   | Needs                           | What it does                                                                                                         |
| -------- | ------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| `create` | `id`, `size`, `server`, `token` | Makes the machine, starts it, and gives it the address and the token. The machine then installs the runner and joins |
| `start`  | `id`                            | Starts the machine                                                                                                   |
| `stop`   | `id`                            | Shuts the machine down, and cuts its power if that takes longer than two minutes                                     |
| `delete` | `id`                            | Cuts the machine's power, and deletes it with its disk                                                               |
| `list`   | nothing                         | Lists the machines that the program has made                                                                         |

The server also uses `stop` and `start` to put a machine to [sleep](protocol.md#sleep) and to wake it.

It uses `delete` once the person has confirmed what would be lost with a machine, as the [server's protocol](protocol.md#deleting-a-machine) says.

The program ends only when the action is done. For a `create`, this can take many minutes.
A `create` does not wait until the machine has joined, since only the server sees that.

## Answers

```json
{ "version": 1, "machines": [{ "id": "3f0c5a52-7d0e-4c0a-9a43-0a4b6f0f1c11", "state": "running" }] }
```

Only the answer to `list` has `machines`. The `state` is `running` or `stopped`.
A machine that is not in the list does not exist. If the program cannot be sure that the list is complete, the action fails.

If an action fails, the server writes the last 4 KiB of the program's log to its own log, and the answer has the reason as a text for the person:

```json
{ "version": 1, "error": "could not start the machine: …" }
```

If the program ends without an answer, the person gets the last line of its log.
Neither an answer nor the log contains a token.

## Time limits

A `create` has an hour, a `list` two minutes, and every other action ten minutes.
After that, if the server stops, and if the person deletes a machine while another action for it runs, the program gets the signal `SIGTERM`, and five seconds later `SIGKILL`.
On Linux, it gets `SIGKILL` at once if the server is killed.

## Repeating an action

An action can fail or be cut off at any point, and the server then sends the same request again:

- A `create` goes on with the machine of that ID if there is one, and never makes a second one.
  It gives the new token to the machine, also if that runs already.
  If the machine runs with other processors, other memory or a smaller disk than the request names, the program shuts it down, sets the size and starts it again.
- These succeed: a `start` of a machine that runs, a `stop` of one that does not, and a `delete` of one that is gone.
- A `start` or a `stop` of a machine that does not exist fails.

If a `create` has failed, only another `create` or a `delete` brings the machine to a known state: a `start` does not finish the `create`.
The server runs at most one action for the same machine at a time. Actions for different machines can run side by side.

The program marks each machine that it makes, and leaves every other machine alone.
