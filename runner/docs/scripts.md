# Scripts for the worktrees of a session

If a session changes code, the runner makes a Git [worktree](protocol.md#worktrees) for it.
A worktree is often not enough: an R package also needs a library of its own, and a Python project a virtual environment.
Your script `setup` makes these.

## Add a script

Put a program with the name `setup` into a folder `.hyperspanner/`, and make it executable with `chmod +x`.
The runner looks for `.hyperspanner/setup` in the repo's main checkout first, then in each folder above, and takes the first one.
So one script can be for a single repo, for all repos in a folder, or for all in your home folder.
Without a script, the worktree is ready as Git made it.

The runner does not look in the worktree.
An agent's change to a script in its branch therefore has no effect before it is in the main checkout.
The runner also passes over a script that belongs to another user.

These examples run in our tests. Copy one and change it:

- [R](examples/r/setup): a library with links to the packages of your own one
- [Python](examples/python/setup): a virtual environment with the packages of `requirements.txt`
- [Node](examples/node/setup): the packages of `package.json`

## What the script gets

It runs in the worktree, with the environment of your login shell and these variables:

| Variable                   | What it holds                                                                  |
| -------------------------- | ------------------------------------------------------------------------------ |
| `HYPERSPANNER_SESSION_ID`  | The session's ID                                                               |
| `HYPERSPANNER_SESSION_DIR` | The folder `.sessions/<session>/`, which all worktrees of the session share    |
| `HYPERSPANNER_CHECKOUT`    | The repo's main checkout                                                       |
| `HYPERSPANNER_WORKTREE`    | The worktree                                                                   |
| `HYPERSPANNER_BRANCH`      | The worktree's branch                                                          |
| `HYPERSPANNER_ENV_FILE`    | An empty file, in which the script writes variables for the session's commands |

Put a library or a virtual environment into `HYPERSPANNER_SESSION_DIR`, so that the session's repos share it and no other session sees it.

## Variables for the session

The script writes one `NAME=value` per line into the file that `HYPERSPANNER_ENV_FILE` names.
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
- **It has ten minutes.**
  After that, the runner ends it, and the setup has failed.
- **All that it starts ends with it.**
  To start a database that stays, use a service, such as one of `systemd-run --user` or Docker.
- **It fails with an exit code other than 0.**
  The agent then gets the end of the output, and can try again.
