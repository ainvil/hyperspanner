# Write a mod

A mod adds things to the app's window, such as a panel to the right of the chat or a card for one of pi's tools.
It is a folder on the machine that runs pi, so pi can write one for you: point it at this page.
The app loads a new mod by itself, and shows each saved change about a second later, without a restart.

## A first mod

Make a folder in `~/.config/hyperspanner/mods/`, such as `changed-files`, with these two files.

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

The panel opens once the app has built the mod.
⌘J hides it and shows it again, or Ctrl+J on Linux.

## What a mod can use

- **The module `hyperspanner`:** the hooks `useSession`, `useSessionState` and `useTimeline`, the functions `sendMessage` and `request`, and the app's components, such as `Card`, `Code`, `Diff`, `Markdown` and `Output`.
  The [types of the API](../src/renderer/mods/api.ts) say what a mod can add, and the [app's own cards](../src/renderer/cards/) are built with the same API.
  So far, the app shows panels and tool cards.
  It takes commands, themes, timeline items and text box buttons too, but does not show them yet.
- **React:** the app's own, as `react`.
- **Packages:** those that you install in the mod's folder with `npm install`, if they are ES modules.
- **Styles:** plain elements in a panel look like the app.
  The app's colours are CSS variables, such as `var(--quiet)`, whose names are those of `ThemeColor` in the types.
  For a style sheet, `import css from "./style.css"` gives its text, and `<style>{css}</style>` applies it.

A mod runs in the app's window.
It cannot reach the network or read files, so it has pi do that.

## What happens on each save

1. The runner builds the mod, which bundles all of its code into one file.
   If that fails, the app shows the error, and the last version that worked stays.
2. The app removes all that the old version added, and calls the cleanup function that the old entry function returned.
   Stop there what the app does not know of, such as a timer:

   ```ts
   export default function clock(app: Hyperspanner) {
     const timer = setInterval(tick, 1000);
     return () => clearInterval(timer);
   }
   ```

3. The app calls the entry function of the new version.
   The state of the old version is gone, so keep what has to last in `localStorage`, under a key with the mod's name.

The runner watches the files in the mod's folder.
It leaves out names that begin with a dot, and what a link in the folder leads to.
It does not look at the types, so use an editor or `tsc` for these.
To remove a mod, remove its folder.

## When a mod fails

If a part of a mod cannot be drawn, the error shows in place of that part.
An error in the entry function, an event handler or a timer shows above the chat, with the name of the mod.
The chat goes on in all of these cases.
Only a loop without an end stops the whole window: correct the mod's file on the machine, then quit the app and open it again.
