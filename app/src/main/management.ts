// The person's machines, signed-in apps and mods on the server, and archiving a session. Mods can call all of this, so the person has to say yes
// in a dialog of the system before one is added or removed, before a machine gets a new command, which can replace its
// runner, before the agents of a machine may reach the other machines, and before a folder is linked, whose code then
// runs in all of the person's apps. The same holds before archiving a session loses work, and before an archived one is deleted. A dialog names what the ID stands for on the server. A mod can have renamed a machine
// before, so the dialog also says when it was added.

import type { Api, JoinCommand, LostWork, Machine, Mod, SignedInApp } from "../shared/api.ts";
import type { Machines } from "./machines.ts";
import type { ServerLink } from "./server.ts";
import { runnerInstallCommand } from "./settings.ts";

/** `yes`: what the button says that the person has to choose. */
export type Question = { yes: string; message: string; detail: string };

type Management = Pick<
  Api,
  | "listMachines"
  | "addMachine"
  | "renameMachine"
  | "letReachOthers"
  | "newJoinCommand"
  | "updateMachine"
  | "removeMachine"
  | "listApps"
  | "removeApp"
  | "linkMod"
  | "moveMod"
  | "unlinkMod"
  | "removeMod"
  | "archiveSession"
  | "deleteArchivedSession"
>;

/** What `ValidName` in internal/wire/wire.go takes, so that a name cannot add lines to the dialog. */
const isName = (name: unknown): name is string =>
  typeof name === "string" && /^[\p{L}\p{M}\p{N}\p{P}\p{S} ]{1,100}$/u.test(name);

/** The same for `ValidFolder`. A `..` could make the folder in the dialog look like another one. */
const isFolder = (folder: unknown): folder is string =>
  typeof folder === "string" &&
  /^[\p{L}\p{M}\p{N}\p{P}\p{S} ]{1,1000}$/u.test(folder) &&
  !folder.split("/").some((part) => part === "." || part === "..");

const day = (time: string) => new Date(time).toLocaleDateString("en", { dateStyle: "long" });

/** A text that an agent can have written, as one line that cannot pass for another part of the dialog. */
const oneLine = (text: string, length = 100) => {
  const line = text.replace(/[^\p{L}\p{M}\p{N}\p{P}\p{S} ]+/gu, " ").trim();
  return line.length > length ? `${line.slice(0, length)}…` : line;
};

/** How many worktrees and warnings a dialog names, so that its buttons stay on the screen. */
const MAX_NAMED = 3;

/** The first ones, and how many more there are. The runner ends a long list with a text such as "and 7 more" itself. */
function firstOnes(all: string[], max: number): string[] {
  const uncounted = Number(/^and (\d+) more$/.exec(all.at(-1) ?? "")?.[1] ?? 0);
  const count = uncounted ? all.length - 1 + uncounted : all.length;
  const named = all.slice(0, Math.min(max, count)).map((text) => `  ${oneLine(text)}`);
  return count > named.length ? [...named, `  and ${count - named.length} more`] : named;
}

/** `max`: how many changes and commits it names. */
function lostWork({ path, changes, commits, problem }: LostWork, max: number): string {
  const lines = [oneLine(path, 300)];
  if (problem) lines.push(`It could not be checked: ${oneLine(problem, 300)}`);
  if (changes.length) lines.push("Not committed:", ...firstOnes(changes, max));
  if (commits.length) lines.push("Commits that no remote has:", ...firstOnes(commits, max));
  return lines.join("\n");
}

/** `confirm`: asks the person. */
export function management(
  server: Pick<ServerLink, "server" | "request" | "mods"> | null,
  confirm: (question: Question) => Promise<boolean>,
  sessions: Pick<
    Machines,
    "session" | "archive" | "sessionOp" | "archivedSession" | "deleteArchived" | "machineName"
  > | null,
): Management {
  const need = () => {
    if (!server) throw new Error("The app needs a server to manage machines, apps and mods.");
    return server;
  };

  // With two dialogs at once, a click meant for one could answer the other.
  let asking = false;
  const ask = async (question: Question) => {
    if (asking) throw new Error("The app is already asking you something. Answer that first.");
    asking = true;
    try {
      return await confirm(question);
    } finally {
      asking = false;
    }
  };

  const listMachines = async () => {
    const { machines } = (await need().request("GET", "/api/machines")) as { machines: Machine[] };
    return machines;
  };
  const listApps = async () => {
    const { apps, self } = (await need().request("GET", "/api/apps")) as {
      apps: Omit<SignedInApp, "self">[];
      self: string;
    };
    return apps.map((app) => ({ ...app, self: app.id === self }));
  };
  const one = <T extends { id: string }>(all: T[], id: string, what: string): T => {
    const found = all.find((it) => it.id === id);
    if (!found) throw new Error(`The server has no such ${what} any more.`);
    return found;
  };
  const pathOf = (machine: string) => `/api/machines/${encodeURIComponent(machine)}`;
  const joinCommand = async (path: string, body?: object): Promise<JoinCommand> => {
    const { machine, token } = (await need().request("POST", path, body)) as { machine: Machine; token: string };
    return { machine: machine.id, command: runnerInstallCommand(need().server, token) };
  };

  const modWith = (id: string): Mod => one(need().mods ?? [], id, "mod");
  const pathOfMod = (mod: string) => `/api/mods/${encodeURIComponent(mod)}`;
  /** Asks whether to link a folder, and sends what the server needs for it. */
  const link = async (method: string, path: string, machine: string, folder: string, mod?: Mod): Promise<boolean> => {
    if (!isFolder(folder))
      throw new Error(
        "The path of the folder has to have 1 to 1000 characters, no invisible ones, and no “.” or “..” as a part.",
      );
    const { id, name, created } = one(await listMachines(), machine, "machine");
    const yes = await ask({
      yes: "Link",
      message: `Link ${mod ? `the mod “${mod.name}” to ` : ""}the folder “${folder}” on “${name}”?`,
      detail: `You added this machine on ${day(created)}. All your apps then run the code in this folder, now and after each saved change. It can do there what you can do in the app, such as send messages to pi.`,
    });
    if (yes) await need().request(method, path, { machine: id, folder });
    return yes;
  };

  const archiveSession = async (id: string): Promise<string[] | null> => {
    const session = sessions?.session(id);
    if (!sessions || !session) throw new Error("This session is not in the list any more.");
    let answer = await sessions.archive(id, false);
    // It can be refused again, if the connection was cut before the person's yes arrived.
    while (answer.lost) {
      const { lost, warnings } = answer;
      const more = lost.length > MAX_NAMED ? [`There is such work in ${lost.length - MAX_NAMED} more worktrees.`] : [];
      // The runner looks again after it has ended the host, and can have closed the session before it refused.
      const closed = session.running && !sessions.session(id)?.open;
      const question = {
        yes: "Archive and lose it",
        message: `Archive “${oneLine(session.title ?? "New session")}” and lose work?`,
        detail: [
          "Archiving deletes the session's worktrees, with all changes that are not committed. Commits stay only on this machine, and only if they are on a branch.",
          ...lost.slice(0, MAX_NAMED).map((work) => lostWork(work, lost.length > 1 ? 3 : 10)),
          ...more,
          ...warnings.slice(0, MAX_NAMED).map((w) => oneLine(w, 300)),
          "What the agent does until then is lost too. So are the files that Git ignores, and those in the session's folder “scratch”.",
        ].join("\n\n"),
      };
      let yes = false;
      try {
        yes = await ask(question);
      } finally {
        if (!yes && closed) await sessions.sessionOp("open", id); // also if another question is open
      }
      if (!yes) return null;
      answer = await sessions.archive(id, true);
    }
    return answer.warnings;
  };

  const deleteArchivedSession = async (id: string): Promise<boolean> => {
    const session = await sessions?.archivedSession(id);
    if (!sessions || !session) throw new Error("This session is not among the archived ones any more.");
    const archived = new Date(session.archived).toLocaleString("en", { dateStyle: "long", timeStyle: "medium" });
    const yes = await ask({
      yes: "Delete",
      message: `Delete “${oneLine(session.title ?? "New session")}” for good?`,
      detail: [
        `It ran in ${oneLine(session.folder, 300)} on “${oneLine(sessions.machineName(session.machine))}”, and was archived on ${archived}. The whole chat with its attachments is lost, unless your script “archive” has put a copy elsewhere.`,
        "The app does not know of such copies, and they stay. So do the branches of the session's worktrees.",
      ].join("\n\n"),
    });
    if (yes) await sessions.deleteArchived(session);
    return yes;
  };

  return {
    archiveSession,
    deleteArchivedSession,
    listMachines,
    addMachine: async (name) => {
      need();
      if (!isName(name)) throw new Error("The name has to have 1 to 100 characters, and no invisible ones.");
      const yes = await ask({
        yes: "Add",
        message: `Add the machine “${name}”?`,
        detail: "You get a command for it. The computer that runs the command first becomes this machine in the app.",
      });
      return yes ? joinCommand("/api/machines", { name }) : null;
    },
    renameMachine: async (id, name) => {
      await need().request("PATCH", pathOf(id), { name });
    },
    letReachOthers: async (id, allowed) => {
      if (allowed) {
        const { name, created } = one(await listMachines(), id, "machine");
        const yes = await ask({
          yes: "Allow",
          message: `Let “${name}” use all your other machines?`,
          detail: `You added this machine on ${day(created)}. Its agents can then start, read, message and stop sessions on all your other machines, also on those that you add later. This is not limited to agents: every program that runs as your user on “${name}” can then run any command on the others.`,
        });
        if (!yes) return false;
      }
      await need().request("PATCH", pathOf(id), { reachesOthers: Boolean(allowed) });
      return true;
    },
    newJoinCommand: async (id) => {
      const { name, created } = one(await listMachines(), id, "machine");
      const yes = await ask({
        yes: "Get a new command",
        message: `Get a new command for “${name}”?`,
        detail: `You added this machine on ${day(created)}. The computer that runs the command first takes its place, and the one before loses its connection.`,
      });
      return yes ? joinCommand(`${pathOf(id)}/token`) : null;
    },
    // Without a question, since the runner does this by itself after each update of the server.
    updateMachine: async (id) => {
      await need().request("POST", `${pathOf(id)}/update`);
    },
    removeMachine: async (id) => {
      const { name, created } = one(await listMachines(), id, "machine");
      const yes = await ask({
        yes: "Remove",
        message: `Remove the machine “${name}”?`,
        detail: `You added it on ${day(created)}. It loses its connection at once. Its sessions go on there, but the app cannot reach them any more. Mods from there stay as they were last built.`,
      });
      if (yes) await need().request("DELETE", pathOf(id));
      return yes;
    },
    listApps,
    removeApp: async (id) => {
      const { name, created, self } = one(await listApps(), id, "app");
      const yes = await ask({
        yes: "Remove",
        message: self ? "Remove the app that you are using?" : `Remove the app “${name}”?`,
        detail: `It signed in on ${day(created)}. It loses its connection at once, and has to sign in again.`,
      });
      if (yes) await need().request("DELETE", `/api/apps/${encodeURIComponent(id)}`);
      return yes;
    },
    linkMod: (machine, folder) => link("POST", "/api/mods", machine, folder),
    moveMod: async (id, machine, folder) => link("PATCH", pathOfMod(id), machine, folder, modWith(id)),
    unlinkMod: async (id) => {
      const { name, folder } = modWith(id);
      const yes = await ask({
        yes: "End the link",
        message: `End the link of the mod “${name}”?`,
        detail: `Your apps keep the mod as it was last built. They do not get later changes in the folder “${folder}”.`,
      });
      if (yes) await need().request("DELETE", `${pathOfMod(id)}/link`);
      return yes;
    },
    removeMod: async (id) => {
      const { name, folder } = modWith(id);
      const yes = await ask({
        yes: "Remove",
        message: `Remove the mod “${name}”?`,
        detail: `It goes from all your apps. The folder “${folder}” stays on its machine.`,
      });
      if (yes) await need().request("DELETE", pathOfMod(id));
      return yes;
    },
  };
}
