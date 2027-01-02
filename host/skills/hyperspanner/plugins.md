# Write a plugin

The [guide](../../../app/docs/plugins.md) has all that a plugin can do, with an example for each part.
It is long, so list its sections with `grep -n '^#' <file>`, and read “A first plugin”, “What a plugin can use” and the sections that the table below names.

## 1. Choose the parts

Build what the person has asked for, and nothing beside it.
If their words can mean several things, such as “the sessions that wait for me”, build the likeliest one, and say which one you took.

Take the fewest parts that do the job. Each part but the one for the app asks the person for one more yes.
A part for the server also needs the plugin host, which not every server has. You cannot see that, but the panel “Plugins” says so.

| The plugin has to                                                                 | Part                | Sections of the guide                              |
| --------------------------------------------------------------------------------- | ------------------- | -------------------------------------------------- |
| Show something in the app, or add a button, a command, a theme or a card          | `app`               | “What a plugin can add”, “Read and change the app” |
| Use the network, run while the app is closed, keep data, or hear what sessions do | `server`            | “A part for the server”, “Hear what happens”       |
| Read files or run commands on a machine                                           | `machine`           | “A part for your machines”                         |
| Start, read, message or archive sessions                                          | any of these three  | “Manage sessions”                                  |
| Give the agent a tool                                                             | `server`, `machine` | “Tools for the agent”                              |
| Give the agent a skill, a prompt or an extension of pi                            | `agent`             | “A part for the agent”                             |

The part for the app has the sessions of all machines already, with the hook `useSessions()`. A panel about sessions needs no other part.

The types say what each field means. Look up each one that you use, and do not guess its name:

- **The module `hyperspanner`,** for the app: [api.ts](../../../app/src/renderer/plugins/api.ts), and [shared/api.ts](../../../app/src/shared/api.ts) with `Session`, `Machine` and `Item`.
- **The module `hyperspanner/program`,** for the server and the machines: [program.ts](../../../runner/internal/runner/program/program.ts).

Start from a sample in [samples/](../../../app/docs/samples/) if one is close to what the person wants. The section “Larger samples” of the guide says how to set up these four:

- [github-issues](../../../app/docs/samples/github-issues/): a panel with data from a web service, settings that the person enters, and a button that starts a session.
- [old-worktrees](../../../app/docs/samples/old-worktrees/): a panel that runs commands on each machine, and deletes only what is safe to delete.
- [phone](../../../app/docs/samples/phone/): a part for the server alone, which reacts to sessions and misses nothing after a restart.
- [openbao](../../../app/docs/samples/openbao/): a secret from OpenBao or Vault, with a file that other plugins can copy.

The others are small: [dusk](../../../app/docs/samples/dusk/) is a theme, [commit](../../../app/docs/samples/commit/) a command, [answer-length](../../../app/docs/samples/answer-length/) an item in the timeline, and [plan-first](../../../app/docs/samples/plan-first/) a button at the text box. The app's own [cards](../../../app/src/renderer/cards/) and [panels](../../../app/src/renderer/machines/) use the same API.

## 2. Write it

1. Call the tool `list_plugins`. It shows the plugins that there are, what waits for the person, and what they have answered.
2. Make the folder `~/plugins/<id>`, outside of any Git repo. Its name is the plugin's ID, with only `a` to `z`, `0` to `9`, `-` and `_`.
   To change a plugin that `list_plugins` shows with a `folder`, work in that folder: each file that you save runs at once.
   If a plugin has no folder, clone the person's repo with the command `clone` of `list_plugins`, and copy the plugin from there to `~/plugins/<id>`.
3. Check the types, and repair what the script prints: `bash <the folder of this page>/scripts/check-types.sh ~/plugins/<id>`.
   It needs npm's registry. If it cannot reach that, go on without it, and tell the person.

**A secret** stays out of the plugin's files and out of its store.
A part for the server can [log in without a stored secret](../../../server/docs/identity.md#use-it-in-a-plugin), or read a variable that whoever runs the server [sets for the plugin host](../../../server/docs/deploy/README.md#the-plugin-host).
A part for the machines can read a file outside of the plugin's folder, and a part for the server can call it for that, which needs no change of the server. Have the person write the secret there, and do not ask for it in the chat.
If they have written one in the chat already, do not write it anywhere, also not into that file, and tell them to replace it, since the session keeps it.

## 3. Try it

1. Call the tool `link_plugin` with the folder. It returns at once, and the app then asks the person.
2. Tell the person in a few sentences what the plugin does, and which parts ask for a yes of their own. Then end your turn, since only the person can go on. Do not wait for their answer in a loop.
3. Once they write again, call `list_plugins`. A plugin that could not be built has an `error` there. After their yes, the server builds each change that you save, without another question. That takes a few seconds, so wait for five before you look for an `error`.
4. The tool shows only errors of the build. An error of the running plugin shows in the app, and that of a part for the server or a machine in its log, which the panel “Plugins” shows with “Show the log”. So ask the person what they see, and do not say that the plugin works before they have said so.

After a no, `list_plugins` has an answer with `"yes": false`.
Ask the person what to change. You can then change the files, but a wish for a change is not a yes to another request.
So say what is different now, ask in the chat whether you may ask for the link again, and end your turn. Call `link_plugin` only after they have said so.

## 4. Keep it

A linked folder runs for as long as it is linked. To keep the plugin, it has to be in the person's repo.
Once they like it, tell them to choose “Publish” at the plugin in the panel “Plugins”.
If they want you to do it, or if several plugins change together, push a branch, as the section “Push a branch” of the guide says. They then say yes to the branch in the app.

Before that, have a `package-lock.json` in the folder if the plugin uses packages from npm.
