# Setting up projects

The server knows [which projects are on a machine](../../server/docs/protocol.md#projects).
The runner gets the machine ready for them with the scripts in your [Git repo on the server](../../server/docs/protocol.md#the-git-repo):

```
personal/
  setup          what you want on every machine, such as your login for Git
  update         brings that up to date
projects/
  shop/
    project.json
    setup        what this project needs, such as its languages and packages
    update       brings that up to date, without the work of a whole setup
    teardown     takes back what the setup has made outside of the project's folder
```

The app's panel “Projects” adds a project for you, with its repos and a `setup`. For the rest, push a branch to your repo.

An agent can do this for you. It has tools to list your projects, run their scripts and read the output.
The agent's changes run only after your yes. If it asks to put a project on a machine, that waits for your yes too.

All scripts are optional, and can be in any language.
Git has to know that they are programs, so make them executable with `chmod +x` before you commit them.

If you have a project on another machine, [the guide for moving one](moving.md) says what to take along.

## Examples

These examples run in our tests.
Each one is a part of your repo: copy its folders to the same place there, and change them.

- [Ansible](examples/ansible): the projects [`shop`](examples/ansible/projects/shop) and [`blog`](examples/ansible/projects/blog) share the [role](examples/ansible/ansible/roles/database/tasks/main.yml) that gives each of them a database.
  The setup of `shop` also gets a secret from OpenBao with the [identity of the machine](../../server/docs/identity.md#in-the-script-setup-of-a-project), so the machine does not have to store a login for that.
  It needs the program `bao`, which your `personal/setup` has to install.
- [mise](examples/mise): [`mise.toml`](examples/mise/projects/site/mise.toml) names the tools, the packages and the service of a project, which [`mise bootstrap`](https://mise.jdx.dev/bootstrap.html) installs and starts.
- [Plain shell](examples/shell): [`setup`](examples/shell/projects/api/setup) installs a package, and starts a database with Docker.

In the first two, `personal/setup` installs the tool itself, so that each project finds it.
You can have only one `personal/setup`, so put the lines of both into it if you use both.

## What happens on a machine

1. The runner fetches the repo, at the commit of `main`.
2. It runs `personal/setup`, also on a machine without a project.
3. It clones the repos of the first project into `~/projects/<name>/`, each into a folder with the name of the repo.
4. It runs the `setup` of this project, and goes on with the next project, in the order of their names.

One script runs at a time.
Meanwhile, you can use the machine and start sessions.
The folder `~/projects/<name>/` of each project is there from the start, so a session can also work in it after a step has failed, and repair the script.

**If a step fails,** the later ones wait.
Without the repo or `personal/setup`, no project is set up.
If a project fails, the others go on.

## When a script runs again

The runner works out when something is due, also while it has no connection to the server.
You choose for each project whether it updates itself, and after how many days. The same goes for `personal/`.
The app's panel “Projects” has these settings, and shows how far each setup is and what its script prints.
Without a choice, it is a week.

| What happens                                                  | What runs                                            |
| ------------------------------------------------------------- | ---------------------------------------------------- |
| Something in the script's folder changes on `main`            | `setup`                                              |
| The time since the last `setup` or `update` that worked is up | `update`                                             |
| You ask for an update                                         | `update`, or `setup` if something has changed        |
| A shared folder changes                                       | Nothing. The next run of any kind is a `setup`       |
| A `setup` was cut off, as by a restart                        | `setup`                                              |
| A script has failed                                           | The same again, a day later or after the next change |

- **Without a script `update`,** `setup` runs in its place. So a tool that does both needs only one script.
- **A shared folder** is each one outside of `projects/`, `personal/` and `plugins/`, since a script of each project can use it.
- **If a project does not update itself,** only its first `setup`, one that was cut off, and what you ask for runs.
- **After a failure,** a change in `personal/` counts as well. It can have brought what the project lacked.
  A clone is also tried again when the runner starts, and the fetch of your repo until it works.
- **If an agent on the machine works,** an automatic run waits until all of them pause. What you ask for does not wait, and neither does a first `setup`.
- **If the machine sleeps,** no automatic run wakes it. What is due runs once something else has woken the machine, before it sleeps again.

## When a project leaves the machine

The [docs of the server](../../server/docs/protocol.md#taking-a-project-off-its-machine) have the steps.

1. The runner looks for work in `~/projects/<name>/` that is nowhere else, and you decide about it.
2. It closes the project's sessions, ends the [terminals](protocol.md#terminals) in its folder and in the worktrees of its repos, and runs the script `teardown` in the same way as `setup`. The clones are still there.
3. It looks for such work again.
4. It deletes `~/projects/<name>/`, and before that the worktrees of these sessions. Their own script [`teardown`](scripts.md) runs then.
   The closed sessions stay in your list.

The script does not run if nothing has ever run for the project on this machine, or if the machine itself is deleted.
If the script fails, the project stays. You can then take it off without the script.
If you keep a project after its `teardown`, its `setup` runs again.

## What a script gets

It runs in its own folder in the runner's clone of your repo, with the environment of your login shell.
So it can use the other folders of the repo, as in `../../ansible/`.

| Variable                   | What it holds                                                         |
| -------------------------- | --------------------------------------------------------------------- |
| `HYPERSPANNER_PROJECT`     | The name of the project. It is missing for the scripts of `personal/` |
| `HYPERSPANNER_PROJECT_DIR` | The full path of `~/projects/<name>/`. It is missing for those        |

The clone belongs to the runner, which puts back the files that Git knows before each run and can delete the whole clone.
To change a script, work in [a clone of your own](../../app/docs/plugins.md#keep-your-plugins-in-the-repo), push a branch, and say yes to it.

## The clones of a project's repos

- **The runner clones a repo only if its folder is missing.**
  It never changes what is there, and deletes it only when the project [leaves](#when-a-project-leaves-the-machine).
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
- **Do not store a login for your secrets in the repo.**
  A script can [log in with the identity of the machine](../../server/docs/identity.md#in-the-script-setup-of-a-project).
- **Do not print a secret.**
  The output of each script's last run is in a file on the machine, and your apps can read its end.
  If the script fails, the server also keeps some of the output.
- **All that it starts ends with it, and it shares its memory with the sessions.**
  The [scripts of a session](scripts.md#rules-for-a-script) have the same two rules.
  So start a service with systemd or Docker, in such a way that it also starts with the machine: no script runs then.
- **The machine stays awake** until the script has ended.
  If your repo cannot be fetched, only the first try keeps it awake.
  A script does not keep you from deleting the machine, which ends the script.
