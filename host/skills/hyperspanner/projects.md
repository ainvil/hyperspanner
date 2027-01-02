# Set up a project

A project is a folder below `projects/` in the person's Git repo on their server. It names the repos of the project, and has the scripts that get a machine ready for it.
The [guide](../../../runner/docs/projects.md) says when each script runs, and what it gets. Read its sections “When a script runs again”, “What a script gets” and “Rules for a script” before you write one.
If the project already runs on a machine that was set up in another way, read the [guide for moving it](../../../runner/docs/moving.md) too.

## 1. Look at what there is

1. Call the tool `list_projects`. It shows the projects, what waits for the person, and what they have answered.
2. Look at the project's own repo: its README, its lock files and its CI say which tools, packages and services it needs.
   Clone it into a temporary folder for that. If you cannot clone it, the machine cannot do so either: see “A private repo” below.

## 2. Write it

1. Clone the person's repo with the command `clone` of `list_projects`, and make a branch from `origin/main`. If there is no `main` yet, begin with an empty repo.
2. Make the folder `projects/<name>/`. Its name has only `a` to `z`, `0` to `9`, `-` and `_`.
3. Write `project.json`, which needs only the `repos`:

   ```json
   { "description": "The web shop", "repos": ["https://github.com/example/shop.git"] }
   ```

   The [docs of the server](../../../server/docs/protocol.md#projects) have the other fields.
4. Write the script `setup` if the project needs something that the machine lacks. Without such a need, leave it out.

   ```bash
   #!/bin/bash
   set -euo pipefail
   if ! command -v psql >/dev/null; then
     sudo apt-get update
     sudo apt-get install -y postgresql-client
   fi
   cd "$HYPERSPANNER_PROJECT_DIR/shop"
   npm ci
   ```

   The machine clones the repos itself, before this script runs. Each one is in a folder with its name.
5. Make each script a program, since Git has to know that: `chmod +x projects/<name>/setup`.

The [examples](../../../runner/docs/examples/) show more, and our tests run them: `shell`, with a database in Docker, `mise` and `ansible`.

Write only what the person has asked for and what the project needs to work in its clone. Offer anything else in the chat, such as a script for worktrees or a service that always runs, and do not put it into the branch. These rules hold for each script:

- **It can run again on the same machine,** also after it was cut off in the middle. So look first whether something is there already, as in the example.
- **It asks nothing,** since nobody can answer.
- **A service outlives the script** only if systemd or Docker starts the service. Have it start with the machine too, since no script runs then.
- **A secret does not belong in the repo,** and a script does not print one. It can [log in with the identity of the machine](../../../server/docs/identity.md#in-the-script-setup-of-a-project) and read the secret from there.
  If the person has written a secret in the chat, do not write it into any file, and tell them to replace it, since the session keeps it.
- **If it makes something outside of the project's folder,** such as a database or a service, write a script `teardown` that takes that back. It runs when the project leaves the machine. Packages can stay, since other projects may use them.

**A private repo** needs a login for Git on the machine. That is for all projects, so it belongs in `personal/setup`, and not in the `setup` of one. Ask the person how they want to log in.

## 3. Have the person say yes

1. Commit, and push the branch: `git push origin HEAD:<branch>`. If git prints why the server has refused it, repair that and push again.
2. Tell the person in a few sentences what the project installs, and that the app shows them the whole difference. Then end your turn, since only they can go on. Do not wait for their answer in a loop.
3. Once they write again, call `list_projects`. After their yes, the project is there.
4. If they want it on a machine, call `place_project`. If you leave out the `machine`, the project goes on yours. This asks them for another yes, so end your turn again.
   If the project is to have a new machine, the person can create that in the panel “Projects”. You can do it with `create_machine` if they let your machine manage the others.

After a no, ask in the chat what they want instead. If they want something changed, that is not yet a yes to another request. So push the branch again or call `place_project` again only after they have told you to.

## 4. See whether it works

1. Wait a few seconds after the yes, and then call `read_project_output` with the project. It gives the state of the setup and the end of what the script has printed.
   If the state is `running`, look again later, and not more than once a minute.
2. If the state is `failed`, read the output before you change a script. Find the line that failed, and its cause.
   If the state stays `waiting`, call the tool without a project: `personal/setup` runs before all projects, and they wait if it has failed.
3. Repair the script in your clone, and push a branch again. The repaired script runs only after the person's yes.
   Do not do by hand on the machine what the script lacks: the next machine would not have it.
4. After the yes, call `update_project`. It runs the script at once, also if the person has turned automatic updates off.
5. Once the state is `done`, call `update_project` once more and read the output again. Without a script `update`, this runs `setup` a second time, which shows that it can run again.

Say that the project works only after you have seen `done`, and say what you have not tried.

For a project on another machine, `update_project` and `read_project_output` work only if the person lets your machine manage the others.
