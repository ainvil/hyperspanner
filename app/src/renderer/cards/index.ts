// The app's own tool cards. They are a plugin like any other, so they import from `hyperspanner` only (biome.json checks it).

import type { Hyperspanner } from "hyperspanner";
import { Edit } from "./Edit.tsx";
import { General } from "./General.tsx";
import { Read } from "./Read.tsx";
import { Search } from "./Search.tsx";
import { SESSION_TOOLS, SessionCall } from "./Sessions.tsx";
import { Shell } from "./Shell.tsx";
import { WORKTREE_TOOL, Worktree } from "./Worktree.tsx";
import { Write } from "./Write.tsx";

export default function cards(app: Hyperspanner): void {
  // The names that the chat host knows (host/src/providers/pi/tools.ts), since extensions have tools of these kinds too.
  for (const tool of ["bash", "shell", "powershell"]) app.addToolCard({ tool, Card: Shell });
  for (const tool of ["edit", "multiedit", "str_replace"]) app.addToolCard({ tool, Card: Edit });
  for (const tool of ["grep", "find", "ls", "glob"]) app.addToolCard({ tool, Card: Search });
  app.addToolCard({ tool: "read", Card: Read });
  app.addToolCard({ tool: "write", Card: Write });
  for (const tool of SESSION_TOOLS) app.addToolCard({ tool, Card: SessionCall });
  app.addToolCard({ tool: WORKTREE_TOOL, Card: Worktree });
  app.addToolCard({ tool: "*", Card: General });
}
