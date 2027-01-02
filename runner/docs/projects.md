# Setting up projects

The server knows [which projects are on a machine](../../server/docs/protocol.md#projects).
The runner gets the machine ready for them with the scripts in your [Git repo on the server](../../server/docs/protocol.md#the-git-repo):

```
personal/
  setup          what you want on every machine, such as your login for Git
projects/
  shop/
    project.json
    setup        what this project needs, such as its languages and packages
```

Both scripts are optional, and can be in any language.
Git has to know that they are programs, so make them executable with `chmod +x` before you commit them.

## What happens on a machine

1. The runner fetches the repo, at the commit of `main`.
2. It runs `personal/setup`, also on a machine without a project.
3. It clones the repos of the first project into `~/projects/<name>/`, each into a folder with the name of the repo.
4. It runs the `setup` of this project, and goes on with the next project, in the order of their names.

One script runs at a time.
Meanwhile, you can use the machine and start sessions.

**If a step fails,** the later ones wait.
Without the repo or `personal/setup`, no project is set up.
If a project fails, the others go on.

**When a script runs again:** the runner looks for changes when it connects to the server, and after each change of `main` or of the projects on the machine.

- It runs a `setup` only if something in the script's folder has changed since this `setup` last worked.
  A change elsewhere in the repo, such as in a folder that several projects share, does not count.
- If a `setup` was cut off, as by a restart, the runner runs it again.
- If a step has failed, the runner tries again only after a change in the folder or in `personal/`.
  It also tries a clone again when the runner starts, and fetches your repo again until that works.
- If a project leaves the machine, the runner ends its setup. If it comes back later, it is set up as a new one.

## What a script gets

It runs in its own folder in the runner's clone of your repo, with the environment of your login shell.
So it can use the other folders of the repo, as in `../../ansible/`.

| Variable                   | What it holds                                                             |
| -------------------------- | ------------------------------------------------------------------------- |
| `HYPERSPANNER_PROJECT`     | The name of the project. It is missing for `personal/setup`               |
| `HYPERSPANNER_PROJECT_DIR` | The full path of `~/projects/<name>/`. It is missing for `personal/setup` |

The clone belongs to the runner, which puts back the files that Git knows before each run and can delete the whole clone.
To change a script, work in [a clone of your own](../../app/docs/plugins.md#keep-your-plugins-in-the-repo), push a branch, and say yes to it.

## The clones of a project's repos

- **The runner clones a repo only if its folder is missing.**
  It never changes or deletes what is there.
  If you change a repo's address in `project.json` and the folder keeps its name, the old clone stays.
  Move it away to get a new one with the next setup.
- **A private repo** needs a login for Git on the machine, which `personal/setup` has to bring.
  Git cannot ask for a password here.
- **If `~/projects/<name>/` is a repo itself,** the runner does not clone into it, and the setup fails.

## Rules for a script

- **It can run again on the same machine,** also after it was cut off in the middle.
  So it must cope with what an earlier run has left.
- **It has an hour,** or the `timeout` in `project.json`, which also holds for each clone.
  After that, the runner ends it, and it has failed.
- **Do not print a secret.**
  The output of each script's last run is in a file on the machine.
  If the script fails, the server keeps the end of the output, and your apps can read it.
- **All that it starts ends with it, and it shares its memory with the sessions.**
  The [scripts of a session](scripts.md#rules-for-a-script) have the same two rules.
- **The machine stays awake** until the setup has ended.
  If your repo cannot be fetched, only the first try keeps it awake.
  The setup does not keep you from deleting the machine, which ends the script.
