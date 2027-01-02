# Write a mod

**If your mods are in `~/.config/hyperspanner/mods/`:** the app does not look there by itself any more.
Link the folder of each mod once, as [below](#link-the-folder). The folders can stay where they are.

A mod adds things to the app's window, such as a panel to the right of the chat or a card for one of pi's tools.
It is a folder on one of your machines, so pi can write one for you: point it at this page.
You link the folder once.
From then on, all your apps have the mod, and show each saved change about a second later, without a restart.

## A first mod

Make a folder on a machine, such as `~/mods/changed-files`, with these two files.

The file `mod.json` gives the mod's name, the version of the API that it is for, and the file to start with:

```json
{ "name": "Changed files", "api": 1, "entry": "index.tsx" }
```

The file `index.tsx` exports a function as its default, which adds the mod's parts to the app:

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

1. Open the app's panel “Mods”. An app without mods has a button for it above the chat. ⌘J shows the panels, or Ctrl+J on Linux, and so does `/panel`.
2. Under “Link a mod’s folder”, choose the machine, and enter the folder, such as `~/mods/changed-files`.
   The machine has to be connected.
3. Choose “Link…”. A dialog of the system asks whether to link the folder, since its code then runs in all your apps.

The mod's own panel opens once the machine has built the mod, and its tab comes before those of the app's own panels.

Your server keeps the last build.
So the mod also works while its machine is off, and in an app that you start meanwhile.
The panel “Mods” shows the folder of each mod, when its last change came, and why it could not be built.
There you can also do this:

- **Change the folder** if the mod has moved, also to another machine.
- **End the link** to keep the mod as it was last built.
- **Remove the mod** from all your apps. Its folder stays.

## What a mod can use

- **The module `hyperspanner`:** the hooks `useSession`, `useSessionState` and `useTimeline`, the functions `sendMessage` and `request`, and the app's components, such as `Card`, `Code`, `Diff`, `Markdown` and `Output`.
  [Its functions](#read-and-change-the-app) are below.
- **React:** the app's own, as `react`.
- **Packages:** those that you install in the mod's folder with `npm install`, if they are ES modules.
- **Styles:** plain elements in a panel look like the app.
  The app's colours are CSS variables, such as `var(--quiet)`, whose names are those of `ThemeColor` in the types.
  For a style sheet, `import css from "./style.css"` gives its text, and `<style>{css}</style>` applies it.

A mod runs in the app's window.
It cannot reach the network or read files, so it has pi do that.
The functions `alert`, `confirm` and `prompt` of the browser do nothing, since a dialog of the system is for the app's own questions.
A mod can write text to the clipboard with `navigator.clipboard.writeText()`, but it cannot read the clipboard, since a token can be there.
The app also refuses all else for which a browser asks the person, such as the location or notifications.

## What a mod can add

The entry function gets an object with one function for each place.
The [types of the API](../src/renderer/mods/api.ts) describe each field.
The [app's own cards](../src/renderer/cards/), its [own commands](../src/renderer/commands/) and its [panels for machines, apps and mods](../src/renderer/machines/) are built with the same API.
The four samples below are whole mods in [`samples/`](samples/): to try one, copy its folder to a machine and link it.

| Function            | What it adds                                        | If several want one place                                                      |
| ------------------- | --------------------------------------------------- | ------------------------------------------------------------------------------ |
| `addPanel`          | A tab to the right of the chat                      | Each has its own tab                                                           |
| `addToolCard`       | The card for the calls of one of pi's tools         | A mod's card wins over the app's own                                           |
| `addTheme`          | The colours of the window                           | The last theme wins                                                            |
| `addCommand`        | A command in the slash menu, with a key if you like | A mod's command wins over the app's own and pi's, for its name and for its key |
| `addTimelineItem`   | Something below items of the timeline               | All show                                                                       |
| `addComposerButton` | A button next to the text box                       | All show                                                                       |

Where one of two mods wins, it is the one that you installed last.
The [first mod](#a-first-mod) above has a panel and a tool card.

### A theme

The window has the colours of a theme as long as its mod is there.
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

## Read and change the app

These come from the module `hyperspanner`.
The hooks work in components only, and the other functions anywhere.

| Function                         | What it does                                                                         |
| -------------------------------- | ------------------------------------------------------------------------------------ |
| `useSession()`                   | The session on screen, or null                                                       |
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

Some fields name another session by its `id`:

- The field `startedBy` of a session is the one whose agent started it, or null if the person did.
- The field `fromSession` of a user message in the timeline is the one that sent it.
  It is missing from the person's own messages.
- The field `detail.session` of a tool call is the one that the call is about, if the call is one of Hyperspanner's own tools for sessions.

The person can have removed such a session.
The component `<SessionLink session={id} />` shows its title, which opens it, or says that it was removed.
With a `name`, it shows that in place of the title.
In a `Card`, put it into `aside`, since a click on the rest of the title opens the card.
A `Card` also takes a `title`, which shows in place of the one that the chat host gives the call.

These are for the person's machines, signed-in apps and mods on the server.
Before most of them change something, the app asks the person in a dialog of the system.
After a no, they return null or false.

| Function                          | What it does                                                                                | Asks |
| --------------------------------- | ------------------------------------------------------------------------------------------- | ---- |
| `listMachines()`                  | The machines, and how each is: connected, asleep, or what keeps it awake                    | no   |
| `addMachine(name)`                | Adds a machine, and returns the command that installs its runner and joins it               | yes  |
| `renameMachine(id, name)`         | Renames a machine                                                                           | no   |
| `letReachOthers(id, allowed)`     | Lets the agents of a machine use the others. Asks only if `allowed` is true                 | yes  |
| `newJoinCommand(id)`              | Returns a new command for a machine, such as one that was set up anew                       | yes  |
| `updateMachine(id)`               | Has the runner try an update again that has failed                                          | no   |
| `removeMachine(id)`               | Removes a machine, which loses its connection                                               | yes  |
| `createMachine(name, size)`       | Has the server create a machine, which joins by itself                                      | yes  |
| `startMachine(id)`                | Starts a machine that the server has created, or has the server try again what has failed   | no   |
| `stopMachine(id)`                 | Shuts it down, whatever runs there                                                          | no   |
| `deleteMachine(id)`               | Deletes it with its disk. If something would be lost, the next call asks again and names it | yes  |
| `keepMachine(id)`                 | Gives up the deletion of a machine                                                          | no   |
| `sleepAfter()`                    | After how many minutes without use machines go to sleep, or `"never"`                       | no   |
| `setSleepAfter(after)`            | Changes that time                                                                           | no   |
| `setMachineSleepAfter(id, after)` | Gives a machine a time of its own, or the one for all machines with null                    | no   |
| `listApps()`                      | The signed-in apps. The field `self` marks this one                                         | no   |
| `removeApp(id)`                   | Removes an app, which loses its connection and has to sign in again                         | yes  |
| `useMods()`                       | The installed mods, in a component. Null until the server has sent the list                 | no   |
| `linkMod(machine, folder)`        | Installs the mod in this folder, or links it again                                          | yes  |
| `moveMod(id, machine, folder)`    | Links a mod to another folder                                                               | yes  |
| `unlinkMod(id)`                   | Ends the link, and keeps the mod as it was last built                                       | yes  |
| `removeMod(id)`                   | Removes a mod from all apps                                                                 | yes  |

The components are `Card`, `Code`, `Diff`, `DiffCounts`, `Markdown`, `Output` and `SessionLink`, and the hook `useFullOutput` loads the whole output of a tool call.

## What happens on each save

1. The runner on the mod's machine builds the mod, which bundles all of its code into one file, and sends it to your server.
   If the build fails, the app shows the error, and the last version that worked stays.
2. Each app removes all that the old version added, and calls the cleanup function that the old entry function returned.
   Stop there what the app does not know of, such as a timer:

   ```ts
   export default function clock(app: Hyperspanner) {
     const timer = setInterval(tick, 1000);
     return () => clearInterval(timer);
   }
   ```

3. The app calls the entry function of the new version.
   The state of the old version is gone, so keep what has to last in `localStorage`, under a key with the mod's name.

The runner watches the files in the mod's folder, also while no app is open.
It leaves out names that begin with a dot, and what a link in the folder leads to.
It does not look at the types, so use an editor or `tsc` for these.
If you remove the folder, the mod stays as it was last built, until you remove it in the panel “Mods”.

## When a mod fails

If a part of a mod cannot be drawn, the error shows in place of that part.
An error elsewhere shows above the chat, with the name of the mod: in the entry function, a command, a button, the function `after` of a timeline item, an event handler or a timer.
The chat goes on in all of these cases.
Only a loop without an end stops the whole window: correct the mod's file on the machine, then quit the app and open it again.
