# Write a plugin

Plugins used to be called mods. If you have some, read [from a mod to a plugin](#from-a-mod-to-a-plugin).

A plugin adds things to the app's window, such as a panel to the right of the chat or a card for one of pi's tools.
It is a folder on one of your machines, so pi can write one for you.
Each session has a skill for that, so just say what you want, such as “make a panel with the sessions that wait for me”.
You link the folder once.
From then on, all your apps have the plugin, and show each saved change about a second later, without a restart.

## A first plugin

Make a folder on a machine, such as `~/plugins/changed-files`, with these two files.

The file `plugin.json` gives the plugin's name, the version of the API that it is for, and the file to start with in the app:

```json
{ "name": "Changed files", "api": 2, "app": "index.tsx" }
```

It can also have a `description`, a [part for the server](#a-part-for-the-server), a [part for your machines](#a-part-for-your-machines), and [skills, extensions and tools for the agent](#skills-extensions-and-tools-for-the-agent). Any other field is an error.

The file `index.tsx` exports a function as its default, which adds the plugin's parts to the app:

```tsx
import { Card, type Hyperspanner, Output, sendMessage, type ToolItem, useSession, useTimeline } from "hyperspanner";

/** Lists the files that pi has changed in this session. */
function ChangedFiles() {
  const session = useSession();
  const files = new Set<string>();
  for (const item of useTimeline())
    if (item.kind === "tool" && item.status === "done" && (item.detail.type === "edit" || item.detail.type === "write"))
      files.add(item.detail.path);
  if (!session || !files.size) return <p style={{ color: "var(--quiet)" }}>Pi has not changed a file yet.</p>;
  return (
    <>
      <ul>
        {[...files].map((file) => (
          <li key={file}>{file}</li>
        ))}
      </ul>
      <button type="button" onClick={() => sendMessage(session.id, `Review your changes to ${[...files].join(", ")}.`)}>
        Ask for a review
      </button>
    </>
  );
}

/** Shows the number of matches next to the title of a search. */
function Grep({ item }: { item: ToolItem }) {
  const matches = item.output.split("\n").filter(Boolean).length;
  return (
    <Card item={item} meta={item.status === "done" && `${matches} matches`}>
      <Output item={item} />
    </Card>
  );
}

export default function changedFiles(app: Hyperspanner) {
  app.addPanel({ id: "files", title: "Changed files", Panel: ChangedFiles });
  app.addToolCard({ tool: "grep", Card: Grep });
}
```

### Link the folder

1. Open the app's panel “Plugins”. An app without plugins has a button for it above the chat. ⌘J shows the panels, or Ctrl+J on Linux, and so does `/panel`.
2. Under “Link a plugin’s folder”, choose the machine, and enter the folder, such as `~/plugins/changed-files`.
   The machine has to be connected.
3. Choose “Link…”. A dialog of the system asks whether to link the folder, since its code then runs in all your apps.

The plugin's own panel opens once the server has built the plugin, and its tab comes before those of the app's own panels.

Your server keeps the last build.
So the plugin also works while its machine is off, and in an app that you start meanwhile.
The panel “Plugins” shows the linked folder of each plugin, when its last change came, and why it could not be built.
There you can also do this:

- **Publish** the folder to [your repo](#keep-your-plugins-in-the-repo). The panel first shows what changes there.
- **Show the history** of the plugin in your repo, and go back to an earlier state.
- **Turn off** the plugin. No part of it runs then, in any app, on your server or on a machine, until you turn it on again.
- **Change the folder** if the plugin has moved, also to another machine.
- **End the link.** The plugin then runs as [your repo](#keep-your-plugins-in-the-repo) has it, and stops if the repo does not have it.
- **Remove the plugin** from all your apps, and from your repo. The linked folder stays.

If a plugin keeps the app from working, turn it off in a browser, on the page “Plugins” of your server.

The name of the folder is the plugin's ID.
It can only have the characters `a` to `z`, `0` to `9`, `-` and `_`.

## Keep your plugins in the repo

Your server has a Git repo for you, and its branch `main` is what runs in all your apps.
A linked folder is for the time in which you write a plugin: it runs in place of what `main` has.
Nobody can push `main`, neither you nor an agent.
It moves after your yes, in one of three ways: you publish a linked folder, a machine pushes another branch, or somebody pushes to the repo's [remote](#have-the-repo-in-another-place-too).

### Publish a linked folder

1. In the panel “Plugins”, choose “Publish” at the plugin, and read what changes.
2. Choose “Publish these changes…”. A dialog of the system asks once more.

If you save the folder between these two steps, the app shows you the changes again.
The folder stays linked, so go on with your work, and end the link once you have published the last change.
What you publish is the last version that your server could build.
It leaves out `node_modules`, links, and files whose names begin with a dot. To change such a file in your repo, [push a branch](#push-a-branch).
If the plugin uses packages from npm, its folder needs the `package-lock.json` that `npm install` writes.

**To go back,** choose “Show the history”, and look at what changes with an earlier state.
Going back makes a new commit, so the history stays and you can also undo it.
It ends the link of the folder, which would otherwise run in place of that state.
Your folder keeps its files: to work on, link it again, or start from a clone.

### Push a branch

Agents change your plugins this way, and so can you.
An agent gets the command for the clone from its tool `list_plugins`, which also says what you have answered.

Clone the repo on a machine with a runner, with the address of your server:

```sh
git clone --config credential.helper= \
  --config credential.helper='!~/.local/bin/hyperspanner-runner credential' \
  https://hyperspanner.example.com/repo.git hyperspanner-plugins
```

The runner gives git its key each time, so the key is not in the clone.
The empty `credential.helper` keeps your other helpers from saving the key.

1. Put each plugin in a folder of its own below `plugins/`, such as `plugins/changed-files/`.
2. Commit it, and push a branch: `git push origin HEAD:changed-files`.
   The server builds each plugin that the branch changes. If one cannot be built, the server does not take the branch, and git prints why.

3. Your apps show the request above the chat and in the panel “Plugins”. Choose “Look at the changes” to read the whole difference.
4. Choose “Accept these changes…” or “Say no”. A dialog of the system names what changes, and asks once more before a yes.

Nothing of the branch runs before your yes, which counts only for the commits that you have seen.
After a no, the branch stays, and the next push asks you again.

If `main` has moved meanwhile, the app says so in place of the button for the yes.
Merge `origin/main` into your branch, or have the agent do it, and push again.
If the branch began before your repo had a `main`, `git merge` needs `--allow-unrelated-histories`.

**While a plugin is linked,** its folder runs in place of what `main` has, also after your yes to a branch.

**An agent can also ask you to link a folder** on its machine, with its tool `link_plugin`.
The dialog then shows the full path of the folder and the session that asks.

**Keep secrets out of the repo.** Each of your machines can read all of it, and its history keeps what you remove later.

**Packages from npm** come from the plugin's `package-lock.json`, so commit that file with the `package.json`.
Leave `node_modules` out: the server ignores it, and fetches the packages itself.

### Have the repo in another place too

Your server can push your repo to a second place, its remote, such as a private repo on GitHub.
There you have a copy, and can read and change the repo without a machine.

1. Whoever runs the server adds a login for the place, as [its docs](../../server/docs/deploy/README.md#a-remote-for-the-repo) say.
2. In the panel “Plugins”, enter the address, and choose “Set…”. A dialog of the system asks once more, since the whole repo with its history goes there.

After that, the server pushes `main` there after each change.
It looks every five minutes whether somebody has pushed to `main` there, and “Fetch and push now” does that at once.
What it finds comes to you as a request, and nothing of it runs before your yes.
If your repo is still empty, this is also the way to bring an existing repo into it.

The panel shows the last push and what goes wrong.

**If both sides have new commits,** the server overwrites nothing. Have an agent do this, or do it in a clone:

```sh
git fetch origin
git switch --create both origin/main
git merge origin/remote/main
git push origin both
```

After your yes to the branch `both`, the server can push again.

## What a plugin can use

- **The module `hyperspanner`:** the hooks `useSession`, `useSessions`, `useSessionState` and `useTimeline`, the functions `sendMessage` and `request`, and the app's components, such as `Card`, `Code`, `Diff`, `Markdown`, `Output` and `TerminalView`.
  [Its functions](#read-and-change-the-app) are below.
- **React:** the app's own, as `react`.
- **Packages:** those that you install in the plugin's folder with `npm install`, if they are ES modules.
  A package with native code does not work, and neither does one that is only a link, as `npm link` and pnpm make them.
- **Styles:** plain elements in a panel or on the page of a machine look like the app.
  The app's colours are CSS variables, such as `var(--quiet)`, whose names are those of `ThemeColor` in the types.
  For a style sheet, `import css from "./style.css"` gives its text, and `<style>{css}</style>` applies it.

A plugin runs in the app's window.
It cannot reach the network or read files, so it has pi do that, or its [part for the server](#a-part-for-the-server).
The functions `alert`, `confirm` and `prompt` of the browser do nothing, since a dialog of the system is for the app's own questions.
A plugin can write text to the clipboard with `navigator.clipboard.writeText()`, but it cannot read the clipboard, since a token can be there.
The app also refuses all else for which a browser asks the person, such as the location or notifications.

## What a plugin can add

The entry function gets an object with one function for each place, and with two for the plugin's [part for the server](#call-the-part-for-the-server).
The [types of the API](../src/renderer/plugins/api.ts) describe each field.
The [app's own cards](../src/renderer/cards/), its [own commands](../src/renderer/commands/), its [sections on the page of a machine](../src/renderer/machines/page.tsx) and its [panels for apps, projects, plugins and terminals](../src/renderer/machines/) are built with the same API.
The four samples below are small plugins in [`samples/`](samples/), beside four [larger ones](#larger-samples): to try one, copy its folder to a machine and link it.

| Function            | What it adds                                        | If several want one place                                                         |
| ------------------- | --------------------------------------------------- | --------------------------------------------------------------------------------- |
| `addPanel`          | A tab to the right of the chat                      | Each has its own tab                                                              |
| `addToolCard`       | The card for the calls of one of pi's tools         | A plugin's card wins over the app's own                                           |
| `addTheme`          | The colours of the window                           | The last theme wins                                                               |
| `addCommand`        | A command in the slash menu, with a key if you like | A plugin's command wins over the app's own and pi's, for its name and for its key |
| `addTimelineItem`   | Something below items of the timeline               | All show                                                                          |
| `addComposerButton` | A button next to the text box                       | All show                                                                          |
| `addMachineSection` | A section on the page of each machine               | All show, below the app's own                                                     |

Where one of two plugins wins, it is the one that you installed last.
The object's function `showPanel(id)` brings a panel of the plugin to the front, such as after a click in the chat.
The [first plugin](#a-first-plugin) above has a panel and a tool card.

### A theme

The window has the colours of a theme as long as its plugin is there.
A colour that the theme leaves out stays the app's own, which differs between light and dark mode.
So give two values with `light-dark(…, …)`, or give all of the colours.

```tsx
import type { Hyperspanner } from "hyperspanner";

export default function dusk(app: Hyperspanner) {
  app.addTheme({
    name: "Dusk",
    colors: {
      canvas: "light-dark(#fdf8f1, #221c26)",
      side: "light-dark(#f1e6d8, #19141d)",
      raised: "light-dark(#f7eee2, #2e2633)",
      line: "light-dark(#dfcfbb, #453a4c)",
      petrol: "light-dark(#a03c1c, #f0a273)",
      "on-petrol": "light-dark(#ffffff, #2b150a)",
    },
  });
}
```

### A command with a key

The person runs it with `/commit`, or with its key.
A key needs `Mod`, `Ctrl` or `Alt`, except for `F1` to `F12`.
`Mod` with A, C, V or X is not possible, since these keys select and copy text.
The text box keeps the keys that it uses itself, such as `Mod+Z`.

```tsx
import { type Hyperspanner, type Session, sendMessage } from "hyperspanner";

async function commit(session: Session | null) {
  if (!session) throw new Error("There is no session on screen.");
  await sendMessage(session.id, "Commit your changes, with a message that says why you made them.");
}

export default function commitCommand(app: Hyperspanner) {
  app.addCommand({ name: "commit", description: "Have pi commit its changes", key: "Mod+Shift+K", run: commit });
}
```

### An item in the timeline

The app asks `after` about each item on screen, and again after each change, so keep it fast.

```tsx
import type { Hyperspanner, Item } from "hyperspanner";

function Length({ item }: { item: Item }) {
  const words = item.kind === "assistant" ? item.text.split(/\s+/).filter(Boolean).length : 0;
  return <p style={{ color: "var(--quiet)" }}>Words: {words}</p>;
}

export default function answerLength(app: Hyperspanner) {
  app.addTimelineItem({
    id: "length",
    after: (item, items) => item === items.findLast(({ kind }) => kind === "assistant"),
    View: Length,
  });
}
```

### A button at the text box

The button has the text of the text box, and can change it.
Its `label` is its tooltip.

```tsx
import type { Hyperspanner } from "hyperspanner";

const Icon = () => (
  <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" aria-hidden="true">
    <path d="M2 4l1.5 1.5L6 3M2 11l1.5 1.5L6 10M8.5 4.5H14M8.5 11.5H14" />
  </svg>
);

export default function planFirst(app: Hyperspanner) {
  app.addComposerButton({
    id: "plan",
    label: "Ask for a plan first",
    Icon,
    run: (composer) => composer.setText(`Make a plan, and wait for my yes before you change a file.\n${composer.text}`),
  });
}
```

### A section on the page of a machine

A click on a machine in the sidebar opens its page, which shows in place of the chat.
The app's own sections there, such as “Overview” and “Settings”, are built with the same function.
The section gets the `machine` as `listMachines()` returns it, and the app draws it again after each change.
If the section throws an error, the error shows in its place, and the rest of the page stays usable.

```tsx
import type { Hyperspanner, Machine } from "hyperspanner";

function Age({ machine }: { machine: Machine }) {
  const days = Math.floor((Date.now() - Date.parse(machine.created)) / 86_400_000);
  return <p>Added {days} days ago</p>;
}

export default function machineAge(app: Hyperspanner) {
  app.addMachineSection({ id: "age", title: "Age", Section: Age });
}
```

The function `showMachine(id)` of the module `hyperspanner` opens the page of a machine, such as after a click in a panel.

## Read and change the app

These come from the module `hyperspanner`.
The hooks work in components only, and the other functions anywhere.

| Function                         | What it does                                                                         |
| -------------------------------- | ------------------------------------------------------------------------------------ |
| `useSession()`                   | The session on screen, or null                                                       |
| `useSessions()`                  | The sessions of all machines that are not archived, or null at first                 |
| `useSessionState()`              | What the chat host says about it, such as its phase and its model                    |
| `useTimeline()`                  | The items of its timeline, oldest first, as far as the app has loaded them           |
| `timelineOf(session)`            | The same items, outside of a component                                               |
| `sendMessage(session, text)`     | Sends a message, as the text box does                                                |
| `request(session, op, args)`     | Any other operation of the [chat host](../../host/docs/protocol.md), such as `abort` |
| `startSession(folder, machine?)` | Starts a session in this folder, and shows it                                        |
| `openSavedSessions()`            | Opens the list of all of pi's sessions on a machine, to search and choose one        |
| `openPicker(picker)`             | Opens the picker `"model"` or `"thinking"`. Returns false if it is not on screen     |
| `togglePanel()`                  | Shows or hides the panels. Returns false if there are none                           |
| `showToast(level, text)`         | Shows a message for a few seconds. The level is `"info"`, `"warning"` or `"error"`   |

A `session` is the `id` of a session, which no session on another machine has.
The app's hosts and runners know the session by another ID, so do not take this one apart.
The field `machine` of a session is the ID of its machine, and `listMachines()` has the machine's name.
The `machine` of `startSession` is such an ID too.
Without it, the session starts on the machine of the session on screen, or else on the one that the person used last.
The field `project` of a session is the name of the folder in `~/projects` that holds the session's folder.
It is missing if the session's folder is somewhere else.

Some fields name another session by its `id`:

- The field `startedBy` of a session is the one whose agent started it, or null if none did.
- The field `fromSession` of a user message in the timeline is the one that sent it.
  It is missing from the person's own messages.
- If a plugin did one of the two, its ID is in `startedByPlugin` of the session, or in `fromPlugin` of the message.
- The field `detail.session` of a tool call is the one that the call is about, if the call is one of Hyperspanner's own tools for sessions.

The person can have removed such a session.
The component `<SessionLink session={id} />` shows its title, which opens it, or says that it was removed.
With a `name`, it shows that in place of the title.
In a `Card`, put it into `aside`, since a click on the rest of the title opens the card.
A `Card` also takes a `title`, which shows in place of the one that the chat host gives the call.

These are for the person's machines, signed-in apps, projects and plugins on the server.
Before most of them change something, the app asks the person in a dialog of the system.
After a no, they return null or false.

| Function                                   | What it does                                                                                 | Asks |
| ------------------------------------------ | -------------------------------------------------------------------------------------------- | ---- |
| `useMachines()`                            | The machines in a component, each with this app's connection to it. Null at first            | no   |
| `showMachine(id)`                          | Shows the page of a machine in place of the chat, to which the person can go back            | no   |
| `machineProblem(machine)`                  | Why the app is not connected to one of them, in a sentence, or the empty text                | no   |
| `listMachines()`                           | The machines, and how each is: connected, asleep, or what keeps it awake                     | no   |
| `addMachine(name)`                         | Adds a machine, and returns the command that installs its runner and joins it                | yes  |
| `renameMachine(id, name)`                  | Renames a machine                                                                            | no   |
| `letReachOthers(id, allowed)`              | Lets the agents of a machine manage the others. Asks only if `allowed` is true               | yes  |
| `newJoinCommand(id)`                       | Returns a new command for a machine, such as one that was set up anew                        | yes  |
| `updateMachine(id)`                        | Has the runner try an update again that has failed                                           | no   |
| `removeMachine(id)`                        | Removes a machine, which loses its connection                                                | yes  |
| `createMachine(name, size)`                | Has the server create a machine, which joins by itself                                       | yes  |
| `startMachine(id)`                         | Starts a machine that the server has created, or has the server try again what has failed    | no   |
| `stopMachine(id)`                          | Shuts it down, whatever runs there                                                           | no   |
| `deleteMachine(id)`                        | Deletes it with its disk. If something would be lost, the next call asks again and names it  | yes  |
| `keepMachine(id)`                          | Gives up the deletion of a machine                                                           | no   |
| `sleepAfter()`                             | After how many minutes without use machines go to sleep, or `"never"`                        | no   |
| `setSleepAfter(after)`                     | Changes that time                                                                            | no   |
| `setMachineSleepAfter(id, after)`          | Gives a machine a time of its own, or the one for all machines with null                     | no   |
| `sshSetup()`                               | Whether programs on this computer reach the machines over SSH, and by which names            | no   |
| `setUpSSH()`                               | Gives the machines these names, with a line in `~/.ssh/config`                               | yes  |
| `undoSSH()`                                | Takes that line out again                                                                    | yes  |
| `listApps()`                               | The signed-in apps. The field `self` marks this one                                          | no   |
| `removeApp(id)`                            | Removes an app, which loses its connection and has to sign in again                          | yes  |
| `usePlugins()`                             | The installed plugins, in a component. Null until the server has sent the list               | no   |
| `linkPlugin(machine, folder)`              | Installs the plugin in this folder, whose name is the plugin's ID                            | yes  |
| `movePlugin(id, machine, folder)`          | Links a plugin to another folder                                                             | yes  |
| `unlinkPlugin(id)`                         | Ends the link. The plugin stops if its field `stays` is false                                | yes  |
| `removePlugin(id)`                         | Removes a plugin from all apps and from your repo                                            | yes  |
| `pluginHistory(id)`                        | The states that a plugin has had in your repo, the newest one first                          | no   |
| `pluginChanges(id, commit)`                | What publishing the folder would change, or with a `commit`, going back to that state        | no   |
| `publishPlugin(id, changes)`               | Commits the linked folder to your repo, if the changes are still the same                    | yes  |
| `goBackWithPlugin(id, changes)`            | Takes a plugin back to an earlier state, and ends its link                                   | yes  |
| `usePluginRequests()`                      | What waits for your answer, in a component: a branch or the link of a folder                 | no   |
| `branchChanges(branch)`                    | What your yes to a branch would change                                                       | no   |
| `acceptBranch(branch, changes)`            | Brings a branch to `main`, if the changes are still the same                                 | yes  |
| `refuseBranch(branch, commit)`             | Says no to this commit of a branch                                                           | no   |
| `answerLinkRequest(id, dir, yes)`          | Answers the request to link a folder of this machine. Asks only if `yes` is true             | yes  |
| `repoRemote()`                             | The remote of your repo, or null                                                             | no   |
| `setRepoRemote(address)`                   | Has the server push your repo to this address after each change                              | yes  |
| `removeRepoRemote()`                       | Ends that. The remote keeps what it has                                                      | yes  |
| `syncRepoRemote()`                         | Has the server fetch and push now, and returns the remote                                    | no   |
| `turnPluginOff(id)`                        | Stops a plugin in all apps, on the server and on all machines                                | no   |
| `turnPluginOn(id)`                         | Lets it run again                                                                            | yes  |
| `allowServerPart(id)`                      | Lets the plugin's part for the server run                                                    | yes  |
| `allowMachinePart(id)`                     | Lets the plugin's part for your machines run                                                 | yes  |
| `allowAgentPart(id)`                       | Gives the agent the plugin's skills, extensions and prompts                                  | yes  |
| `pluginLog(id, machine?)`                  | The end of what its part for the server has printed, or the one on this machine              | no   |
| `useProjects()`                            | The projects in your repo, in a component, with the machine of each and how far its setup is | no   |
| `useMachineSetup(id)`                      | How far a machine is with the scripts in `personal/`, in a component                         | no   |
| `addProject(project, machine)`             | Commits a new project to your repo, and puts it on a machine, or with null on a new one      | yes  |
| `placeProject(name, machine)`              | Puts a project that is on no machine on this one, or with null on a new one                  | yes  |
| `useProjectRequests()`                     | The projects that agents ask you to put on a machine, in a component                         | no   |
| `answerProjectRequest(name, machine, yes)` | Answers such a request. Only a yes opens the dialog                                          | yes  |
| `takeProjectOff(name, skip?)`              | Takes it off. If something would be lost, the next call asks again and names it              | yes  |
| `keepProject(name)`                        | Has a project that leaves its machine stay there                                             | no   |
| `updateProject(name)`                      | Runs the project's scripts now                                                               | no   |
| `updatePersonal(id)`                       | Runs the scripts in `personal/` on a machine now                                             | no   |
| `updateTimes()`                            | After how many days `projects` and `personal` update themselves, or `"never"`                | no   |
| `setUpdateTimes(times)`                    | Changes one or both of them                                                                  | no   |
| `setProjectUpdates(name, days)`            | Gives a project a time of its own, or the one for all projects with null                     | no   |
| `projectOutput(name)`                      | The end of what the project's last script has printed, also while it runs                    | no   |
| `personalOutput(id)`                       | The same for the scripts in `personal/` on a machine                                         | no   |

The components are `Card`, `Code`, `Diff`, `DiffCounts`, `Markdown`, `Output`, `SessionLink` and [`TerminalView`](#show-a-terminal), and the hook `useFullOutput` loads the whole output of a tool call.

### Show a terminal

A terminal runs your login shell on a machine, and goes on while no app shows it.

| Function            | What it does                                                                                                      |
| ------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `useTerminals()`    | The terminals that run, in a component, by the ID of their machine. A machine is missing until the app knows them |
| `openTerminal(at)`  | Starts a terminal, and returns its ID. A machine that sleeps wakes up for it, and the call waits until then       |
| `closeTerminal(id)` | Ends the terminal and all that runs in it                                                                         |

The place for a new terminal is `{ machine, folder }`, or `{ session }` for the newest worktree of a session, or its folder if it has none.

The component `<TerminalView terminal={id} />` shows a terminal, and you can type in it.
It begins with the last part of the output, and fills the element around it, so give that one a height.
With `focus`, it takes the keyboard as it appears.
This panel has a terminal of its own for the session on screen:

```tsx
import { type Hyperspanner, openTerminal, showToast, TerminalView, useSession, useTerminals } from "hyperspanner";

function Shell() {
  const session = useSession();
  const terminals = useTerminals();
  if (!session) return <p>Choose a session.</p>;
  const mine = terminals[session.machine]?.find((terminal) => terminal.session === session.id);
  const open = () => openTerminal({ session: session.id }).catch((error) => showToast("error", error.message));
  if (!mine) return <button onClick={open}>Open a terminal</button>;
  return (
    <div style={{ height: "100%" }}>
      <TerminalView key={mine.id} terminal={mine.id} />
    </div>
  );
}

export default function shell(app: Hyperspanner) {
  app.addPanel({ id: "shell", title: "Shell", Panel: Shell });
}
```

- **The size:** the program in the terminal gets the size that fits into the element. If two apps show one terminal, it has the size of the app in which you typed last.
- **In one window, a terminal shows in one place.** If two components show the same one, the last one has it.
- **The end:** all terminals of a machine end when it goes to sleep. The component then still shows the last output, and what you type goes nowhere.
- **Programs in the terminal** cannot read or set the clipboard. A link or an address that they print opens only with your click, and shows its address while the mouse is on it. One to a port of `localhost` leads to that port of the terminal's machine.

## A part for the server

A plugin can have a part that runs beside your server, all the time: also while your apps are closed and your machines sleep.
It runs once, and not once for each app.
Name its file in `plugin.json`. A plugin can have this part only, without `app`:

```jsonc
{ "name": "Status page", "api": 2, "server": "server.ts" }
```

The file exports a function as its default, which runs once after each start:

```ts
import type { Program } from "hyperspanner/program";

const check = async () => {
  try {
    const res = await fetch("https://status.example.com");
    console.log(new Date().toISOString(), res.status);
  } catch (error) {
    console.log(new Date().toISOString(), error);
  }
};

export default (() => {
  void check();
  setInterval(() => void check(), 60_000);
}) satisfies Program;
```

It is a program in Node 24, with all modules of Node and the network.
Packages work as in the part for the app.
The part for the app can [call it](#call-the-part-for-the-server).

**It asks once more.** The yes to the link of the folder does not count for this part.
The app shows above the chat that the plugin has a part for your server, and “Answer…” opens the dialog of the system.
After your yes, each saved change runs without a question until you end the link.
Until then, every program that runs as your user on the plugin's machine can change what runs on your server.
In [your repo](#keep-your-plugins-in-the-repo), your yes to a commit counts for this part too.

**It needs the plugin host,** a container beside your server.
If there is none, the panel “Plugins” says so. [Deploy the server](../../server/docs/deploy/README.md#the-plugin-host) says how to add it.

**It can log in to another service without a stored secret.**
The function `identity` returns a token with which a service such as OpenBao can check that one of your server parts asks.
It fails if your server has no identity set up.
[This page](../../server/docs/identity.md#use-it-in-a-plugin) has the setup and an example.

**What to know about it:**

- **After a saved change,** the old version gets the signal `SIGTERM`, and has five seconds to end. Then the new version starts.
- **If it ends by itself,** also after an error that nothing has caught, it starts again after a pause, which grows from one second to five minutes. It does not end only because it has nothing to do.
- **It can use 256 MiB of memory,** together with the programs that it starts. With more, it is ended. Do not start a program with `detached`, since nothing ends that one with yours.
- **Its log** is what it prints, of which the last 64 KiB stay. The panel “Plugins” shows it with “Show the log”, and the last error.
- **Its folder is empty after each start,** so it cannot keep files there.
- **It shares its container with all other server parts.** They can read its variables and files, and all have the same identity, so a plugin that you do not trust should not run there.

### Call the part for the server

The part for the app can call functions of the part for the server, and hears its updates.
This `server.ts` checks a page every minute, and keeps the last result:

```ts
import { addFunction, type Program, sendUpdate, store } from "hyperspanner/program";

type Status = { code: number; checked: string };

async function check(): Promise<Status> {
  const res = await fetch("https://status.example.com");
  const status = { code: res.status, checked: new Date().toISOString() };
  await store.set("status", status);
  sendUpdate(status);
  return status;
}

export default (() => {
  addFunction("status", () => store.get<Status>("status"));
  addFunction("check", check);
  setInterval(() => check().catch(console.error), 60_000);
}) satisfies Program;
```

This `index.tsx` shows the result, and can ask for a new one:

```tsx
import type { Hyperspanner } from "hyperspanner";
import { useEffect, useState } from "react";

type Status = { code: number; checked: string };

export default function statusPage(app: Hyperspanner) {
  function StatusPanel() {
    const [status, setStatus] = useState<Status>();
    const [problem, setProblem] = useState("");
    // An answer can arrive after a newer update, so the latest check stays.
    const show = (next?: Status) =>
      setStatus((shown) => (!next || (shown && shown.checked > next.checked) ? shown : next));
    const ask = (name: string) => {
      setProblem("");
      app.callServer<Status | undefined>(name).then(show, (error) => setProblem(error.message));
    };
    useEffect(() => {
      ask("status");
      return app.onUpdate(
        (value) => show(value as Status),
        () => ask("status"),
      );
    }, []);
    return (
      <>
        <p>{status ? `${status.code} at ${status.checked}` : "Not checked yet"}</p>
        {problem && <p role="alert">{problem}</p>}
        <button type="button" onClick={() => ask("check")}>
          Check now
        </button>
      </>
    );
  }
  app.addPanel({ id: "status", title: "Status", Panel: StatusPanel });
}
```

**In the part for the app,** the object of the entry function has these:

- **`callServer(name, …args)`** calls a function, and returns a promise of its answer. The promise fails with the message of the function's error, after a minute, or if the part for the server does not run. While that part is starting, as after a saved change, the call waits. Answers and updates can arrive in another order than they were sent, so check which one is newer, as the example does.
- **`onUpdate(listener, missed?)`** runs `listener` with each update, and returns a function that ends this. An app that is not connected to your server misses the updates, and nobody keeps them. So `missed` runs once the app reaches the part for the server again, also after that part has started again. Ask there for the current state.

**In the part for the server,** the module `hyperspanner/program` has these:

- **`addFunction(name, run)`** adds a function that the part for the app can call. Add all of them before the entry function returns, or before its first `await`. An error goes to the caller with its message, and to the log with its stack. A function that takes longer than a minute goes on, but nobody gets its answer.
- **`sendUpdate(value)`** sends a value to the plugin in all your apps that are open. It can have at most 16 KiB, so for more, send a short update and have the app call a function. With more than a hundred updates in a second, it waits.
- **`store`** keeps a value for each key on your server: `get(key)`, `set(key, value)`, `delete(key)` and `keys()`, which all return promises. The function `get` gives `undefined` for a key that is not there. The store can have at most 1 MiB, with its keys. It goes once neither your repo's `main` nor a linked folder has the plugin. All four fail while your server cannot be reached.

All values are JSON, so a `Date` arrives as a text.
The arguments of a call can have at most 1 MiB together, and so can its answer.

**The store is not for secrets.**
It has no function that reaches another plugin's store, and `callServer` calls only the plugin's own part.
This protects against a mistake, and not against a plugin that sets out to do harm:

- All server parts share a container, so each can read the key with which the plugin host gets every store. With this key, it can also call the machine parts of all your plugins.
- All parts for the app share the app's window, so each can call what the window can, also in the name of another plugin.

## A part for your machines

A plugin can have a part that runs on your machines, where it can read files and run commands.
Name its file in `plugin.json`, as in `"machine": "machine.ts"`.
It is a program in Node 24 as the part for the server is, and uses the same module.

This `machine.ts` says how much room a machine has left:

```ts
import { statfs } from "node:fs/promises";
import { homedir } from "node:os";
import { addFunction, type Program } from "hyperspanner/program";

export default (() => {
  addFunction("free", async () => {
    const { bavail, bsize } = await statfs(homedir());
    return Math.round((bavail * bsize) / 1e9);
  });
}) satisfies Program;
```

This `index.tsx` asks each machine that is connected:

```tsx
import { type Hyperspanner, listMachines } from "hyperspanner";
import { useState } from "react";

export default function freeSpace(app: Hyperspanner) {
  function SpacePanel() {
    const [lines, setLines] = useState<string[]>([]);
    const ask = async () => {
      const machines = (await listMachines()).filter((machine) => machine.connected);
      const answers = machines.map(({ id, name }) =>
        app.callMachine<number>({ machine: id }, "free").then(
          (free) => `${name}: ${free} GB`,
          (error) => `${name}: ${error.message}`,
        ),
      );
      setLines(await Promise.all(answers));
    };
    return (
      <>
        <button type="button" onClick={ask}>
          Look
        </button>
        <ul>
          {lines.map((line) => (
            <li key={line}>{line}</li>
          ))}
        </ul>
      </>
    );
  }
  app.addPanel({ id: "space", title: "Free space", Panel: SpacePanel });
}
```

**To call it,** the part for the app and the part for the server both have `callMachine({ machine, wake }, name, …args)`.
In the app, it is in the object of the entry function, and on the server, it is in the module `hyperspanner/program`.
The `machine` is the ID of a machine.
If that machine sleeps, the call fails. With `wake: true`, it starts the machine and waits for it, for up to five minutes.
Everything else is as for `callServer`.

**It asks once more,** as the part for the server does, and your yes to one does not count for the other.
The yes counts for all your machines, also for those that you add later.
The part runs as your user, so it can do there all that you can.
Until you end the link, every program that runs as your user on the plugin's machine can change what runs on all of them.

**What to know about it:**

- **It starts with the first call, and ends ten minutes after the last one.** So it cannot watch something all the time.
- **The next call after a saved change runs the new version.** The old one gets the signal `SIGTERM`, and has five seconds to end.
- **If it ends by itself,** the calls that wait fail, and the next call starts it again.
- **It can use 512 MiB of memory,** together with the programs that it starts. With more, Linux ends one of them. All of them end with the part.
- **Its working directory is its own,** and stays between two starts and after a new version. Nothing deletes this folder, also not after you have removed the plugin.
  It is `~/.local/state/hyperspanner/plugins/<the plugin's ID>/`.
- **It has no `store`,** and cannot call the other parts. It can send updates: the `listener` of `onUpdate` gets the machine's ID as its second argument.
  The app does not notice if a machine was cut off and missed sending some.
  It can also [manage sessions](#manage-sessions).
- **The function `identity`** returns a token with the identity of the machine.
- **Its log** is in the panel “Plugins” under “Show the log of a machine”. It goes once the machine's runner starts again.
- **Only a call keeps the machine awake,** for as long as it takes but at most a minute.

## Skills, extensions and tools for the agent

A plugin can bring two things for pi: a folder that pi loads, and tools that the plugin's other parts answer.

### A part for the agent

Name a folder in `plugin.json`, as in `"agent": "agent"`.
It has the layout of a [package for pi](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/packages.md), with any of these folders:

- The folder `skills/` has a folder for each skill, with its `SKILL.md`.
- The folder `extensions/` has a `.ts` or `.js` file for each extension, or a folder with an `index.ts`.
- The folder `prompts/` has a Markdown file for each prompt, which you call as `/<its name>`.

Each session has all of it, on each of your machines, also on those that you add later.
There is nothing to install there.

The server bundles each extension into one file, as it does with the other parts.
So an extension can import the plugin's other files and packages from npm.
Packages of pi, such as `@earendil-works/pi-coding-agent`, and `typebox` come from pi itself.

**It asks once more,** as the parts for the server and for your machines do, and a yes to one of them does not count for the others.
An extension runs as your user, and a skill tells the agent what to do, so the yes counts for all your machines.
Until you end the link, every program that runs as your user on the plugin's machine can change what runs on all of them.

**What to know about it:**

- **A session gets a new version once pi starts again,** such as with `/reload`.
  A run that is going on is not disturbed.
  The same holds if you turn the plugin off: an open session has its skills and extensions until then.
- **If pi cannot load an extension,** it starts without this plugin, and the chat says why.
  This also happens if the extension has a tool with the name of another extension's tool.
  Of two plugins, the one whose ID comes first in the alphabet keeps the name.
- **Files are not programs there,** whatever they are in your folder.
  Have a skill run its script as `bash scripts/check.sh` or `node scripts/check.ts`.
- **Do not write into the folder.** Each start of pi makes it anew.
- **A `package.json` with a field `pi` is an error,** since the names of the three folders are fixed.

### Tools for the agent

With `addTool`, the part for the server and the part for your machines can answer a tool of the agent.
List each tool in `plugin.json`, so that the agent can read about it while the part does not run:

```json
{
  "name": "Tickets",
  "api": 2,
  "server": "server.ts",
  "tools": [
    {
      "name": "search",
      "part": "server",
      "description": "Searches the person's tickets for a text, and returns their numbers and titles.",
      "arguments": {
        "type": "object",
        "properties": { "text": { "type": "string", "description": "What the title has to contain" } },
        "required": ["text"]
      }
    }
  ]
}
```

This `server.ts` answers it:

```ts
import { addTool, type Program, store } from "hyperspanner/program";

type Ticket = { number: number; title: string };

export default (() => {
  addTool<{ text: string }>("search", async ({ text }) => {
    const tickets = (await store.get<Ticket[]>("tickets")) ?? [];
    return tickets.filter((ticket) => ticket.title.includes(text));
  });
}) satisfies Program;
```

- **`name`** has up to 40 letters, digits, `-` and `_`, but no `__`.
  The agent sees the tool as `mcp__hyperspanner__<the plugin's ID>__<name>`.
- **`part`** is `"server"` or `"machine"`.
  The part for your machines answers on the machine of the agent that asks.
- **`arguments`** is a JSON schema for an object, or missing if the tool takes none.
  The server checks the arguments against it before your function runs.
- **The answer** can be a text, which the agent reads as it is, or any other value, which it reads as JSON. If the function fails, the agent reads the error.
- **The second argument** of the function is `{ machine, session }`, the IDs of the agent's machine and session.
- **A tool has a minute,** and has the same limits as a [call](#call-the-part-for-the-server).

**A tool runs only after your yes to its part.** The part for the agent does not count for it.

**A tool of the part for the server can reach more than the agent's machine can,** such as your tickets.
So only the agents on a machine that may [reach the others](../../server/docs/protocol.md#connection-from-a-machine-to-another-one) have it.
If it can do no harm anywhere, such as one that only looks up a public holiday, set `"harmless": true`.
Then the agents on all machines have it.

**Its list is fixed when pi starts.**
A new version of the plugin answers the next call at once, but the agent gets a new tool, or another description, once pi starts again.
A tool that the plugin does not have any more answers with an error until then.

## Manage sessions

Each part of a plugin can list the sessions, and start, read, message, stop and archive them.
This `server.ts` has an agent look at the failed builds each morning, and keeps what it says:

```ts
import { addFunction, listMachines, type Program, readSession, startSession, store } from "hyperspanner/program";

async function triage(): Promise<void> {
  const machine = (await listMachines()).find(({ name }) => name === "devbox");
  if (!machine) throw new Error("There is no machine devbox");
  const session = await startSession({
    machine: machine.id,
    folder: "~/projects/shop",
    title: "Failed builds",
    message: "Look at the builds that failed last night, and say why in three sentences.",
  });
  for (;;) {
    await new Promise((resolve) => setTimeout(resolve, 10_000));
    const { items, phase, question } = await readSession(session, { wake: true });
    const last = items.at(-1);
    if (question) return store.set("result", `It asks you: ${question}`);
    if (phase === "idle" && last?.kind === "assistant") return store.set("result", last.text);
  }
}

export default (() => {
  addFunction("result", () => store.get<string>("result"));
  setInterval(() => {
    const now = new Date();
    if (now.getHours() === 7 && now.getMinutes() === 0) triage().catch(console.error);
  }, 60_000);
}) satisfies Program;
```

**Where the functions are:** in the part for the app, the hook `useSessions()` lists the sessions, and the other functions are in the object of the entry function.
In the two other parts, all of them come from the module `hyperspanner/program`.

| Function                                                   | What it does                                                                               |
| ---------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `listMachines()`                                           | The machines, and whether each is connected or asleep. In the app, it is in `hyperspanner` |
| `listSessions({ machine }?)`                               | The sessions that are not archived. In the app, take `useSessions()`                       |
| `startSession({ machine, folder, message, title, model })` | Starts a session with a first message, and returns its ID. It can do without the last two  |
| `readSession(session, { before, wake }?)`                  | The end of the conversation, or what comes before an item, and what the session asks       |
| `sendMessage(session, text, { afterRun }?)`                | Sends a message, which goes into a run that is going on, or after it with `afterRun`       |
| `stopRun(session)`                                         | Stops what the agent does now                                                              |
| `archiveSession(session)`                                  | Archives the session, and returns warnings. It fails if work would be lost                 |

**What to know about them:**

- **The app shows the plugin:** a session says which plugin has started it, and so does each message of a plugin.
  The agent sees too that the message is not from you.
- **For what you do yourself in a plugin,** such as a message that you write in its panel, the part for the app takes `startSession` and `sendMessage` from the module `hyperspanner`.
  Those count as yours.
- **A list wakes no machine.** Your server answers with what each machine last told it.
  For a machine without a connection, that can be days old.
  Reading wakes a machine only with `wake: true`, and everything else always does.
- **The limits** hold for each plugin on each machine.
  It can have eight sessions of its own open, and can start sessions and send messages 100 times within an hour.
  A session takes no more messages of plugins after 100 runs without a message from you.
- **The part for your machines** reaches the sessions of its own machine.
  It reaches those of the others only if you let that machine reach them, in the settings on its page.
- **Only you answer a question** of a session. A plugin can read it.

### Hear what happens

The part for the server can hear what happens to your sessions and machines, on all machines.
This `server.ts` keeps a list of the sessions whose last run failed:

```ts
import { addFunction, listSessions, onEvent, type Program } from "hyperspanner/program";

const failed = new Map<string, string>();

async function forgetArchived(): Promise<void> {
  const there = new Set((await listSessions()).map(({ id }) => id));
  for (const id of failed.keys()) if (!there.has(id)) failed.delete(id);
}

export default (() => {
  addFunction("failed", () => [...failed.values()]);
  onEvent((event) => {
    if (event.type === "session_failed") failed.set(event.session.id, event.session.title ?? "Without a title");
    if (event.type === "session_finished" || event.type === "session_archived") failed.delete(event.session.id);
    if (event.type === "events_missed") return forgetArchived();
  });
}) satisfies Program;
```

| The `type` of the event | What has happened                                                                         | What it has |
| ----------------------- | ----------------------------------------------------------------------------------------- | ----------- |
| `session_started`       | There is a new session                                                                    | `session`   |
| `session_finished`      | A run has ended without an error                                                          | `session`   |
| `session_failed`        | A run has ended with an error, or with the end of its chat host                           | `session`   |
| `session_asks`          | A run asks you something. The question is not in the event: get it with `readSession()`   | `session`   |
| `session_archived`      | The session is archived, also because its machine is being deleted                        | `session`   |
| `machine_created`       | You have created or added a machine                                                       | `machine`   |
| `machine_connected`     | The machine has a connection, also again after it slept, lost the connection or restarted | `machine`   |
| `machine_sleeps`        | The machine goes to sleep                                                                 | `machine`   |
| `machine_deleted`       | You have deleted the machine, or taken it from the list                                   | `machine`   |
| `events_missed`         | Some events before this one may not have reached the plugin                               |             |

The `session` is as in `listSessions()`, and the `machine` as in `listMachines()`.

- **Each event comes once.** Nobody repeats one that came while the plugin did not run.
  So if the plugin has to know how things stand, have it list the sessions at each start and after `events_missed`.
- **Several runs can end before the plugin hears of the first.** It then gets an event for each, and the `session` in all of them is as it was after the last.
- **A run that somebody stops** brings no event.
- **The events can take a few seconds,** and those of a machine without a connection come once it is back.
- **A slow plugin holds nobody up.** If 1000 events wait for it, it misses the next ones, and then gets `events_missed`.
- **Sessions that started before an update** of their machine's runner bring `session_finished`, `session_failed` and `session_asks` only once their chat host has started again.

### Find out what was missed

Since nobody repeats an event, a plugin that must not miss one looks at the counts of the sessions too.
The field `runs` of a session has how many runs have `finished` and `failed`, and how many `questions` they have asked since the session was started.
It is null if the session's chat host is from before these counts.

1. Keep the counts that the plugin has dealt with in the `store`.
2. List the sessions at each start, after each event of a session, and after `events_missed`.
3. Deal with each session whose counts have grown, and then keep the new ones.

The sample [`phone`](samples/phone/) does this.

The field `worktrees` of a session has the Git worktrees that were made for it, each with its `checkout`, `path` and `branch`.
In the part for the app, a session has its `worktrees` too, but no `runs`.

## Larger samples

These four are plugins for daily use, and a start for your own.
Copy the folder of one to a machine, link it, and say yes to its other part.

| Sample                                    | What it does                                                               | Parts         |
| ----------------------------------------- | -------------------------------------------------------------------------- | ------------- |
| [`github-issues`](samples/github-issues/) | Lists the open issues of a repo, and starts a session for one              | App, server   |
| [`old-worktrees`](samples/old-worktrees/) | Finds old Git worktrees on each machine, and removes those that you choose | App, machines |
| [`phone`](samples/phone/)                 | Sends a message to your phone when an agent asks something or is done      | Server        |
| [`openbao`](samples/openbao/)             | Shows whether your plugins can read a secret from OpenBao                  | App, server   |

Three of them read variables of the plugin host, and [Deploy the server](../../server/docs/deploy/README.md#the-plugin-host) says how to set one.
All server parts can read these variables.

### Issues of a repo on GitHub

The panel asks for the repo, and for the machine and the folder in which the sessions start.
A session gets the title of the issue, and its first message has the number and the address.

A public repo needs no login, but GitHub then answers only a few requests in an hour. For a private one, choose one of these:

- **A variable:** set `GITHUB_TOKEN` to a token that can only read the issues of the repo.
- **OpenBao or Vault:** the comment at `login` in the sample's `server.ts` says what to change. The plugin then reads the token each time it asks GitHub.

For GitHub Enterprise Server, set `GITHUB_API_URL`, such as to `https://github.example.com/api/v3`.

### Old worktrees

The panel lists the worktrees of the repos in `~/projects/` and in the folders in it, if nobody has used them for 14 days.
It looks on each machine that is connected. One that sleeps has a button that wakes it up.

A worktree stays if something in it could be lost, and the panel says why:

- It has changes or new files, or commits that no remote has now. Each remote of the repo has to answer for that.
- Commits were made there on no branch and left behind, so that only the worktree still knows them.
- A merge, a rebase or a bisect is not finished there, a stash can be from there, or another repo is in it.
- Git was told not to look at some of its files, or the worktree is locked.
- A session that is not archived uses it, or a program runs in it.

The machine part checks all of this again right before it removes a worktree.
The branch stays. Files that Git ignores go with the worktree, so the panel names them.

### Messages to the phone

1. Install the app of [ntfy](https://docs.ntfy.sh/) on your phone, and subscribe to a topic with a long random name.
2. Set the variable `NTFY_URL` to its address, such as `https://ntfy.sh/<the name>`. If the topic needs a token, set `NTFY_TOKEN` too.

A message has the title of the session, and the text of the question.
Whoever knows the name of a topic on `ntfy.sh` can read these, so choose a name that nobody can guess, or run an ntfy of your own.

Each question brings one message, also if the plugin starts again in between.
If several runs of a session end before the plugin looks, they bring one message together.
A question that somebody has answered by then brings none.

### A secret from OpenBao

1. Set up the [identity](../../server/docs/identity.md) on the server and the role `plugins` in OpenBao.
   Take the address of OpenBao for `bound_audiences`, without a slash at its end.
2. Set the variable `BAO_ADDR` to the same address.

The panel says whether the server part can read `secret/data/plugins`, or what goes wrong.
The secret itself stays in the server part.
To use one in a plugin of yours, copy the file [`openbao.ts`](samples/openbao/openbao.ts) into its folder.

## What happens on each save

1. The runner on the plugin's machine sends the [source](#the-source) to your server.
   The server builds the plugin from it, which bundles all of the plugin's code into one file.
   If the build fails, the app shows the error, and the last version that worked stays.
2. Each app removes all that the old version added, and calls the cleanup function that the old entry function returned.
   Stop there what the app does not know of, such as a timer:

   ```ts
   import { showToast } from "hyperspanner";

   export default function breaks() {
     const timer = setInterval(() => showToast("info", "Time for a break"), 3_600_000);
     return () => clearInterval(timer);
   }
   ```

3. The app calls the entry function of the new version.
   The state of the old version is gone, so keep what has to last in `localStorage`, under a key with the plugin's name.

The runner watches the files in the plugin's folder, also while no app is open.
Neither the runner nor the server looks at the types, so use an editor or `tsc` for these, or ask pi to check them, whose skill has a script for that.
They do not read `tsconfig.json` either, so its `paths` do not count.
If you remove the folder, the plugin stays as it was last built, until you end its link in the panel “Plugins”.

### The source

The source of a linked folder has all files of the folder, also those that the build does not use, such as a `README.md`.
It leaves out these, as the server does for your repo:

- **Names that begin with a dot,** such as `.env` and `.git`. Keep a secret in such a file, or better outside of the folder.
- **Links,** and what they lead to.
- **Packages that the plugin does not use.** Of `node_modules`, it has the files that the build uses, and the `package.json` files of their packages. In your repo, `node_modules` does not count at all.

The plugin can only import what is in its source, so an import of a file outside of the folder is an error.
An import by a pattern, such as ``import(`./lang/${name}.js`)``, can only lead to files below the folder of the code that has it.
The source can have at most 16 MiB.

## From a mod to a plugin

A mod that you have installed still works, as it was last built, but its link has ended.
To change it again, make a plugin of it:

1. In its folder, replace `mod.json` by a `plugin.json`, as in `{ "name": "Clock", "api": 2, "app": "index.tsx" }`.
   The field `app` is the former `entry`.
2. If the code uses `useMods`, `linkMod`, `moveMod`, `unlinkMod`, `removeMod` or the type `Mod`, write `Plugin` in place of `Mod`, as in `usePlugins`.
3. In the panel “Plugins”, choose “Link a folder” for it.

## When a plugin fails

If a part of a plugin cannot be drawn, the error shows in place of that part.
An error elsewhere shows above the chat, with the name of the plugin: in the entry function, a command, a button, the function `after` of a timeline item, an event handler or a timer.
The chat goes on in all of these cases.
Only a loop without an end stops the whole window: correct the plugin's file on the machine, then quit the app and open it again.
