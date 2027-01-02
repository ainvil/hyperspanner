# Move a project to Hyperspanner

You have a project on a machine that you have set up in another way, such as by hand, with a script or with a template of [Coder](https://coder.com).
This guide moves it to a machine of Hyperspanner.
The old machine stays as it is until the last step, so you can go back at any time.

## 1. List what the project needs

Look at the old machine and at what has set it up.
A new machine has Docker, Node, Git, `gh` and pi.
Everything else has to come from you:

| What         | How to find it on the old machine                                                                                 | Where it goes                                                                                                     |
| ------------ | ----------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| The repos    | `git remote --verbose` in each clone                                                                              | `repos` in `project.json`                                                                                         |
| The tools    | Your old script or template, `apt-mark showmanual`, and files such as `.tool-versions`                            | The project's `setup`                                                                                             |
| The services | `systemctl list-units --type=service`, `systemctl --user list-units --type=service`, `docker ps` and `crontab -l` | The project's `setup`, so that they also start with the machine                                                   |
| The secrets  | `.env` files, `~/.config/`, and the variables in your shell's start files                                         | OpenBao or Vault, from where `setup` [reads them](../../server/docs/identity.md#in-the-script-setup-of-a-project) |
| Other files  | `git status --ignored` in each clone, the data of the databases, and files outside of the clones                  | By hand, in [step 4](#4-copy-the-files-that-are-not-in-git)                                                       |
| Your own     | Your Git login, your settings and your agents                                                                     | `personal/setup`, which runs on each of your machines                                                             |

Leave out what the project does not use any more.

**From a template of Coder,** most of this is in the `startup_script` of its agent, in its scripts and modules, and in the image that it starts.
Take the commands from there, but not the Terraform around them.
Two things are different:

- Coder runs these scripts at each start of a workspace. Here, `setup` runs [only when something is due](projects.md#when-a-script-runs-again).
  So a service has to start with the machine by itself, as in [the examples](projects.md#examples).
- A template often keeps only the home folder. Here, the whole disk stays until you delete the machine.

## 2. Write the scripts

1. Take the [example](projects.md#examples) that is closest to what you have.
   If you have a playbook for Ansible already, `setup` can call it.
2. Write `project.json` and `setup`, and check them against the [rules for a script](projects.md#rules-for-a-script).
   Above all, `setup` has to work on a machine that it has set up before.
3. Write a `teardown` if `setup` makes something outside of the project's folder.
4. Push the files in a branch of [your repo on the server](../../app/docs/plugins.md#keep-your-plugins-in-the-repo), and say yes to it.

Do not put a secret into this repo, since it is on all your machines.

## 3. Set up the new machine

1. Put the project on a [machine](../../server/docs/protocol.md#projects), at best on a new one.
   The old machine has things that your script may have forgotten, and a new one shows that.
2. If the setup fails, read the end of its output, change the script and say yes to the change.
   The setup then runs again.
3. Ask for an update once the setup has worked. Without a script `update`, this runs `setup` a second time, which has to work too.

## 4. Copy the files that are not in Git

1. Push each branch and each stash of the old clones that you still need. A stash needs a branch first: `git stash branch <name>`.
2. Stop what writes to the old data, and make a dump of each database, such as with `pg_dump`.
   Do not copy the files of a database that runs.
3. Copy the dumps and the other files to the new machine, such as with `scp` or over a storage that both reach.
   Files that the project always needs are better in `setup`, which can fetch them for the next machine too.

## 5. Check before the old machine goes

Work on the new machine for some days, and then check this:

- **The tests of the project pass** in a new session.
- **The services are still there** after the machine has stopped and started again.
- **Each clone on the old machine has nothing that is only there.** These commands print nothing then:

  ```sh
  git status --short
  git stash list
  git log --branches --not --remotes --oneline
  ```

  The first one does not show the files that Git ignores. With the option `--ignored`, it does.
- **The data is complete,** such as the number of rows in the largest tables.
- **No other machine or person uses the old one,** such as for a web page, a scheduled job or a webhook.
- **The old secrets are not needed any more.** Revoke those that only the old machine had.
- **Your script can do it again.** If you have changed something on the new machine by hand, put it into `setup`.

Then delete the old machine.
If you are not sure, stop it first, and delete it a few weeks later.
