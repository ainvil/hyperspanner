# Scripts for a session

If a session changes code, the runner makes a Git [worktree](protocol.md#worktrees) for it.
A worktree is often not enough: an R package also needs a library of its own, and a Python project a virtual environment.
Your script `setup` makes these.
Three more scripts run when you [archive](protocol.md#archiving) a session or restore it.
The script `start` runs each time before pi starts, and can give the session a token that is not saved:

| Script     | When it runs                                                          | What it is for                                                                   |
| ---------- | --------------------------------------------------------------------- | -------------------------------------------------------------------------------- |
| `setup`    | After the runner has made a worktree, also when a session is restored | Make a package library or a virtual environment, install packages                |
| `archive`  | When a session is archived, before anything is deleted                | Take the session's files somewhere, such as to S3                                |
| `teardown` | When a session is archived, after `archive`, for each worktree        | Undo what `setup` has made outside the session's folder, such as a test database |
| `restore`  | When a session is restored, before anything else                      | Bring back the files that `archive` has taken                                    |
| `start`    | Each time before pi starts in a session, also after `/reload`         | Set variables that are not saved, such as a token from Vault                     |

You need none of them.
The scripts that set up a machine and its projects are [others](projects.md).
Without `archive`, the files of an archived session stay on the machine.

## Add a script

Put a program with the script's name into a folder `.hyperspanner/`, and make it executable with `chmod +x`.
The runner looks for `.hyperspanner/setup` in the repo's main checkout first, then in each folder above, and takes the first one.
So one script can be for a single repo, for all repos in a folder, or for all in your home folder.
Without a script `setup`, the worktree is ready as Git made it.

It finds `teardown` in the same way.
The scripts `archive` and `restore` run once for the whole session, so the runner looks from the main checkout of the session's oldest worktree.
For a session without a worktree, it looks from the folder in which the session was started.
For `start`, it always looks from that folder, since pi runs there.
So a repo's own `start` runs only for a session that was started in that repo.

The runner does not look in the worktrees that it has made.
An agent's change to a script in its branch therefore has no effect before it is in the main checkout.
The runner also passes over a script that belongs to another user.

These examples run in our tests. Copy one and change it:

- [R](examples/r/setup): a library with links to the packages of your own one
- [Python](examples/python/setup): a virtual environment with the packages of `requirements.txt`
- [Node](examples/node/setup): the packages of `package.json`
- OpenBao: [`start`](examples/openbao/start) gets a token without a stored secret
- S3: [`archive`](examples/s3/archive) moves the files of an archived session to a bucket, and [`restore`](examples/s3/restore) brings them back

## What the scripts setup and teardown get

They run in the worktree, with the environment of your login shell and these variables:

| Variable                   | What it holds                                                                                    |
| -------------------------- | ------------------------------------------------------------------------------------------------ |
| `HYPERSPANNER_SESSION_ID`  | The session's ID                                                                                 |
| `HYPERSPANNER_SESSION_DIR` | The folder `.sessions/<session>/`, which all worktrees of the session share                      |
| `HYPERSPANNER_CHECKOUT`    | The repo's main checkout                                                                         |
| `HYPERSPANNER_WORKTREE`    | The worktree                                                                                     |
| `HYPERSPANNER_BRANCH`      | The worktree's branch                                                                            |
| `HYPERSPANNER_ENV_FILE`    | Only for `setup`: an empty file, in which the script writes variables for the session's commands |

Put a library or a virtual environment into `HYPERSPANNER_SESSION_DIR`, so that the session's repos share it and no other session sees it.
The runner deletes this folder when it archives the session, so `teardown` does not have to.
If somebody has deleted the worktree, `teardown` runs in `HYPERSPANNER_SESSION_DIR`.

## What the scripts archive and restore get

They run in the folder that `HYPERSPANNER_ARCHIVE_DIR` names, with the environment of your login shell.
They also get `HYPERSPANNER_SESSION_ID`, and `HYPERSPANNER_SESSION_DIR` if the session has had a worktree.

The folder holds these files when `archive` runs:

| File               | What it holds                                                                                                                                                                   |
| ------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `session.json`     | The session's `id`, `title`, `folder` and `machine`, the times `created` and `archived`, and in `worktrees` the `checkout`, the `remote`, the `branch` and the `commit` of each |
| `transcript.jsonl` | The transcript, which is pi's own file. It is missing if pi has not written one yet                                                                                             |
| `messages.jsonl`   | What became of the session's messages. It can be missing                                                                                                                        |
| `queue.json`       | What waited in the session's queue, and texts that went back to the text box. It can be missing                                                                                 |
| `attachments/`     | The images that you gave the agent. It can be missing                                                                                                                           |

- The script may delete these files once they are elsewhere.
  The script `restore` then has to bring all of them back under the same names and unchanged, except `session.json`.
  If one is missing or different after `restore`, the session stays archived.
- The folder `HYPERSPANNER_SESSION_DIR` with its worktrees and `scratch/` is still there when `archive` runs.
  The runner deletes it afterwards, so `archive` is the last chance to take files from `scratch/`.
  Restoring does not bring those back.
- If `archive` fails, nothing has been deleted, and the session can go on.

## What the script start gets

It runs in the folder in which the session was started, with the environment of your login shell and these variables:

| Variable                   | What it holds                                                               |
| -------------------------- | --------------------------------------------------------------------------- |
| `HYPERSPANNER_SESSION_ID`  | The session's ID                                                            |
| `HYPERSPANNER_SESSION_DIR` | The folder `.sessions/<session>/`. It is missing before the first worktree  |
| `HYPERSPANNER_ENV_FILE`    | An empty file, in which the script writes variables for pi and its commands |

The example [`start`](examples/openbao/start) logs in to OpenBao with the [identity of the machine](../../server/docs/identity.md), and sets `BAO_TOKEN`.
The machine does not have to store a secret for that.

The file has the same form as [the one of `setup`](#variables-for-the-session).
A variable of `start` replaces one of `setup` with the same name.

- **The variables are not saved.**
  The file is in `$XDG_RUNTIME_DIR`, which is in memory, and the runner deletes it once the script has ended.
  The next start of pi gets only what the script sets then.
- **Do not print a secret.**
  The runner keeps the output of the script in a file, as for the other scripts, and the app shows its end if the script fails.
- **Pi waits for the script, for a minute at most.**
  If the script fails or takes longer, pi starts without its variables, and the chat shows why.
  The agent does not get to know that.
- **The script does not run again while pi runs.**
  If a token expires before pi ends, the program that uses it has to renew it.
  You can also get a new one with `/reload`.
- **It can run at the same time as `setup`** of the same session.

## Variables for the session

The script `setup` writes one `NAME=value` per line into the file that `HYPERSPANNER_ENV_FILE` names.
The value goes to the end of the line, without quotes around it.
The runner keeps the variables with the session once the script has succeeded.
If the script runs again for the session, its variables are added to the kept ones, or replace them.
The script itself does not get the kept ones.

A name that starts with `HYPERSPANNER_` is an error, and so are `HERDR_CHAT_HOST`, `PI_CHAT_ID` and `PI_CHAT_STATE_DIR`, which Hyperspanner sets itself.

## Work without worktrees

An agent may not edit the files of a main checkout, and has to call the tool `create_worktree` first.
To turn that off for a repo, or for all repos in a folder, put a file `settings.json` into a folder `.hyperspanner/` there:

```json
{ "worktrees": false }
```

As with a script, the nearest file counts, and one that belongs to another user does not.
The agent still has the tool.

## Rules for a script

- **It can run again in the same folder:** for a second repo of the session, when a session is restored, after it has failed, and after the runner ended meanwhile.
  So it must cope with what an earlier run has left.
  A session can also be archived several times.
- **It has ten minutes,** and `start` has one.
  After that, the runner ends it, and it has failed.
- **All that it starts ends with it.**
  To start a database that stays, use a service, such as one of `systemd-run --user` or Docker.
- **It shares its memory with the sessions.**
  All sessions and scripts of a machine together can use its memory except for 1 GB. If they need more, Linux ends the largest program that an agent or a script has started.
  If that is a program of the script, the whole script ends, and has failed.
- **It fails with an exit code other than 0.**
  Whoever asked for it then gets the end of the output, and can try again.
  After a `start` that failed, `/reload` tries again.
