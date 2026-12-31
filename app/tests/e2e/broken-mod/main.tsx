// The app's window with one more mod, whose cards throw.

import "../../../src/renderer/main.tsx";
import type { Hyperspanner, ToolItem } from "hyperspanner";
import { loadMod } from "../../../src/renderer/mods/registry.ts";

function Broken(): never {
  throw new Error("no such colour");
}

function BrokenAtFirst({ item }: { item: ToolItem }) {
  if (item.status !== "done") throw new Error("not done yet");
  return <p>{item.name} is done</p>;
}

loadMod({ name: "broken", api: 1 }, (app: Hyperspanner) => {
  app.addToolCard({ tool: "bash", Card: Broken });
  app.addToolCard({ tool: "read", Card: BrokenAtFirst });
});
