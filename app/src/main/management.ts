// The person's machines, signed-in apps and plugins on the server, and archiving a session. Plugins can call all of this, so
// the person has to say yes in a dialog of the system before:
//
// - a machine, an app or a plugin is added, created, removed or deleted,
// - a machine gets a new command, which can replace its runner,
// - the agents of a machine may manage the other machines,
// - a folder is linked, whose code then runs in all of the person's apps,
// - the server part of a plugin runs beside the server, or its machine part on the machines,
// - a linked folder is published, a plugin goes back to an earlier state, or one is turned on again,
// - the branch of an agent comes to `main`, whose plugins then run,
// - a new project comes to `main`, a project is put on a machine, where its scripts then run, or it is taken off,
// - the repo on the server goes to a remote, or no longer,
// - archiving a session loses work, or an archived one is deleted,
// - the person's settings for SSH on this computer change.
//
// A dialog names what the ID stands for on the server. A plugin can have renamed a machine before, so the dialog also says
// when it was added.

import type {
  Api,
  ArchivedSession,
  BranchChanges,
  DeletedMachine,
  Deletion,
  FileChange,
  JoinCommand,
  Leaving,
  Loss,
  LostWork,
  Machine,
  MachineSize,
  NewProject,
  PackageChange,
  Plugin,
  PluginChanges,
  PluginState,
  Project,
  RepoRemote,
  ScriptOutput,
  SignedInApp,
  SleepAfter,
  UpdateEvery,
  UpdateTimes,
} from "../shared/api.ts";
import { appSessionId } from "./client.ts";
import { STARTS_MS, WAKING_MS } from "./link.ts";
import type { Machines } from "./machines.ts";
import type { ServerLink } from "./server.ts";
import { runnerInstallCommand, takesSecrets } from "./settings.ts";
import { Refused, WAKING } from "./socket.ts";
import type { SSH } from "./ssh.ts";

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
  | "createMachine"
  | "startMachine"
  | "stopMachine"
  | "deleteMachine"
  | "keepMachine"
  | "sleepAfter"
  | "setSleepAfter"
  | "setMachineSleepAfter"
  | "deletedMachines"
  | "listApps"
  | "removeApp"
  | "linkPlugin"
  | "movePlugin"
  | "unlinkPlugin"
  | "removePlugin"
  | "allowServerPart"
  | "allowMachinePart"
  | "allowAgentPart"
  | "callMachinePart"
  | "pluginLog"
  | "pluginHistory"
  | "pluginChanges"
  | "publishPlugin"
  | "goBackWithPlugin"
  | "branchChanges"
  | "acceptBranch"
  | "refuseBranch"
  | "answerLinkRequest"
  | "repoRemote"
  | "setRepoRemote"
  | "removeRepoRemote"
  | "syncRepoRemote"
  | "turnPluginOff"
  | "turnPluginOn"
  | "callServerPart"
  | "archiveSession"
  | "deleteArchivedSession"
  | "sshSetup"
  | "setUpSSH"
  | "undoSSH"
  | "addProject"
  | "placeProject"
  | "answerProjectRequest"
  | "takeProjectOff"
  | "keepProject"
  | "updateProject"
  | "updatePersonal"
  | "updateTimes"
  | "setUpdateTimes"
  | "setProjectUpdates"
  | "projectOutput"
  | "personalOutput"
>;

/** A bit more than the minute after which the server itself gives up (`CallTimeout` in internal/wire/wire.go). */
const CALL_MS = 75_000;

/** What `ValidName` in internal/wire/wire.go takes, so that a name cannot add lines to the dialog. */
const isName = (name: unknown): name is string =>
  typeof name === "string" && /^[\p{L}\p{M}\p{N}\p{P}\p{S} ]{1,100}$/u.test(name);

const BAD_NAME = "The name has to have 1 to 100 characters, and no invisible ones.";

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

/** What a deletion loses without a question (server/docs/protocol.md). */
const NOT_NAMED =
  "All files go with the disk. Nobody looks for files that Git ignores, files outside of a repo, repos outside of your home folder that no session has used, and chats of pi that are not in the app's list.";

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

/** The server fetches packages from npm before it answers, and ends that after three minutes (server/internal/server/repo.go). */
const BUILD_MS = 5 * 60_000;

/** The server ends a look at the remote after twelve minutes (server/internal/server/remote.go). */
const REMOTE_MS = 13 * 60_000;

/** The address of a repo as the server takes it, or an error. Written by `URL`, it cannot look like another one in the dialog. */
function remoteAddress(text: unknown): string {
  const url = typeof text === "string" && URL.canParse(text.trim()) ? new URL(text.trim()) : null;
  if (!url || !takesSecrets(url) || url.search || url.hash || url.pathname === "/" || url.href.length > 1000)
    throw new Error("The address has to be one such as https://github.com/example/plugins.git.");
  if (url.username || url.password)
    throw new Error("Leave the login out of the address. Your server has it in a file.");
  return url.href;
}

/** How many files and packages a dialog names. */
const MAX_CHANGES = 8;

const packageText = ({ name, before, after }: PackageChange) => {
  if (!before || !after) return `${name} ${after || before}${after ? "" : " (removed)"}`;
  return before === after ? `${name} ${after} (with other files)` : `${name} ${before} → ${after}`;
};

/** How a dialog names what differs: a plugin, a project or a file. */
const changed = (name: string, change: string) => `${name}${change === "changed" ? "" : ` (${change})`}`;

/** What a commit on `main` changes, as lines of a dialog. The panel shows the whole difference, but a plugin can draw over the panel, or ask without it. */
function changedFiles({ files, packages }: PluginChanges): string {
  const named = packages.map(packageText);
  return [
    "These files change:",
    ...firstOnes(
      files.map(({ path, change }) => changed(path, change)),
      MAX_CHANGES,
    ),
    ...(named.length ? ["These packages from npm change:", ...firstOnes(named, MAX_CHANGES)] : []),
  ].join("\n");
}

/** Where the parts of a plugin run. */
const RUNS = { app: "in your apps", server: "on your server", machine: "on your machines", agent: "with the agent" };

/** How many lines of each list a dialog about a branch has, of which there can be four. */
const MAX_IN_BRANCH = 4;

/** All that the yes to a branch changes, for the same reason. What runs on the machines comes first, as the part for the agent does, and then what runs on the server, since a list can be cut. */
function changedByBranch(changes: BranchChanges, linked: (plugin: string) => boolean): string[] {
  const { files, projects } = changes;
  const list = (title: string, all: string[]) =>
    all.length ? [[title, ...firstOnes(all, MAX_IN_BRANCH)].join("\n")] : [];
  /** How much a plugin can do outside of the apps. */
  const reach = ({ parts }: BranchChanges["plugins"][number]) =>
    2 * Number(parts.includes("machine") || parts.includes("agent")) + Number(parts.includes("server"));
  const plugins = changes.plugins.toSorted((a, b) => reach(b) - reach(a));
  const named = [...plugins.map((p) => `plugins/${p.id}/`), ...projects.map((p) => `projects/${p.name}/`)];
  const ofAll = (path: string) => Number(path.startsWith("personal/"));
  const other = files
    .filter(({ path }) => !named.some((folder) => path.startsWith(folder)))
    .toSorted((a, b) => ofAll(b.path) - ofAll(a.path)); // its script runs on every machine
  const hidden = files.filter((file) => file.hidden);
  const [first] = hidden;
  return [
    ...(first
      ? [
          `The app cannot show what changes in ${hidden.length} of the files, such as “${oneLine(first.path)}”, since they are no text or too long.`,
        ]
      : []),
    ...list(
      "These plugins change:",
      plugins.map((p) => {
        const parts = p.parts.map((part) => RUNS[part]);
        const runs = parts.length ? `, runs ${parts.join(" and ")}` : "";
        return `${changed(p.id, p.change)}${runs}${linked(p.id) ? ", but its linked folder runs in its place" : ""}`;
      }),
    ),
    ...list(
      "These packages from npm change:",
      plugins.flatMap((p) => p.packages.map((change) => `${packageText(change)}, in ${p.id}`)),
    ),
    ...list(
      "These projects change:",
      projects.map((p) => {
        const scripts = changedScripts(p.name, files);
        // The scripts come first, since a line can be cut.
        const more = [
          ...(scripts.length ? [`scripts: ${scripts.join(", ")}`] : []),
          ...(p.repos?.length ? [`repos: ${p.repos.join(", ")}`] : []),
        ];
        return [changed(p.name, p.change), ...more].join("; ");
      }),
    ),
    ...list(
      "These other files of your repo change:",
      other.map(({ path, change }) => changed(path, change)),
    ),
  ];
}

/** The scripts of a project that a branch changes, such as “setup (added)”. */
const changedScripts = (project: string, files: FileChange[]): string[] =>
  ["setup", "update", "teardown"].flatMap((script) => {
    const file = files.find(({ path }) => path === `projects/${project}/${script}`);
    return file ? [changed(script, file.change)] : [];
  });

/** How many lines of a loss fit into one dialog, so that its buttons stay on the screen. */
const MAX_LINES = 25;

/** Puts texts into as few dialogs as have room for them. One that is too long goes on in the next one. */
function inPages(entries: string[]): string[] {
  const pages: string[][] = [[]];
  let room = MAX_LINES;
  for (const entry of entries) {
    const [first = "", ...lines] = entry.split("\n");
    // An entry that is too long for a dialog goes on in the next one, which names it again.
    for (let more = false; !more || lines.length; more = true) {
      if (room < MAX_LINES && room < lines.length + 2) {
        pages.push([]);
        room = MAX_LINES;
      }
      const part = [more ? `${first} (continued)` : first, ...lines.splice(0, MAX_LINES - 1)];
      pages.at(-1)?.push(part.join("\n"));
      room -= part.length + 1;
    }
  }
  return pages.map((page) => page.join("\n\n"));
}

/** The questions for a text in parts, of which only the last one has the button `yes`. `detail`: what a dialog says with its part. */
const questionsFor = (
  pages: string[],
  yes: string,
  message: string,
  detail = (page: string, _last: boolean, _first: boolean) => page,
): Question[] =>
  pages.map((page, i) => {
    const last = i === pages.length - 1;
    const part = pages.length > 1 ? ` (${i + 1} of ${pages.length})` : "";
    return { yes: last ? yes : "Next", message: `${message}${part}`, detail: detail(page, last, i === 0) };
  });

/** All lines of a text that runs on a machine, or that says from where that comes. No part of a line is left out. */
const allOf = (title: string, lines: string[]) =>
  [
    title,
    ...lines.flatMap((line) =>
      (oneLine(line, Number.POSITIVE_INFINITY).match(/.{1,100}/gu) ?? []).map((part) => `  ${part}`),
    ),
  ].join("\n");

/** All that would be lost, in as many parts as need a dialog of their own. */
export function lossPages({ unchecked, sessions, repos }: Loss): string[] {
  const all = Number.POSITIVE_INFINITY;
  const entries = [
    ...sessions.flatMap(({ title, work, transcript, problem }) => {
      const name = `The session “${oneLine(title ?? "New session")}”`;
      const about = [
        ...(transcript ? ["Its chat is only on this machine."] : []),
        ...(problem ? [`It cannot be archived: ${oneLine(problem, 300)}`] : []),
      ];
      return [
        ...(about.length || !work.length ? [[name, ...about].join("\n")] : []),
        ...work.map((w) => `${name} has work in ${lostWork(w, all)}`),
      ];
    }),
    ...repos.map((repo) => lostWork(repo, all)),
  ];
  if (unchecked)
    entries.unshift(
      `Nobody could look at the machine: ${oneLine(unchecked, 300)}\nSo the app cannot say what is on it. All sessions, chats and changes there would be lost.`,
    );
  return inPages(entries);
}

const isSize = (size: MachineSize) =>
  [size?.cpus, size?.memoryMiB, size?.diskGiB].every((n) => Number.isInteger(n) && n > 0 && n < 1e9);

const sizeText = ({ cpus, memoryMiB, diskGiB }: MachineSize) =>
  `${cpus} ${cpus === 1 ? "processor" : "processors"}, ${memoryMiB} MiB of memory and ${diskGiB} GiB of disk`;

/** What the server takes as the name of a project (`ValidRepoFolder` in internal/wire/wire.go). */
const isProjectName = (name: unknown) => typeof name === "string" && /^[a-z0-9][a-z0-9_-]{0,63}$/.test(name);

/** What the yes to a project on a machine allows, which the person cannot see in the window. */
const PLACED =
  "The scripts in the project's folder of your repo run there as your user, now and after each change and update. From then on, the machine can also read the secrets that other services keep for this project.";

/** `confirm`: asks the person. */
export function management(
  server: Pick<ServerLink, "server" | "request" | "plugins" | "pluginRequests" | "projects" | "projectRequests"> | null,
  confirm: (question: Question) => Promise<boolean>,
  sessions: Pick<
    Machines,
    "session" | "archive" | "sessionOp" | "archivedSession" | "deleteArchived" | "machineName" | "wake" | "stopWaking"
  > | null,
  ssh: Pick<SSH, "setup" | "setUp" | "undo"> | null = null,
): Management {
  const need = () => {
    if (!server) throw new Error("The app needs a server to manage machines, apps and plugins.");
    return server;
  };

  const needSSH = () => {
    if (!ssh) throw new Error("The app needs a server to reach machines over SSH.");
    return ssh;
  };

  // With two dialogs at once, a click meant for one could answer the other.
  let asking = false;
  /** Asks the questions one after the other. Only a yes to all of them is one. */
  const ask = async (...questions: Question[]) => {
    if (asking) throw new Error("The app is already asking you something. Answer that first.");
    asking = true;
    try {
      for (const question of questions) if (!(await confirm(question))) return false;
      return true;
    } finally {
      asking = false;
    }
  };

  const listMachines = async () => {
    const { machines } = (await need().request("GET", "/api/machines")) as { machines: Machine[] };
    return machines.map((m) => ({
      ...m,
      needs: m.needs?.map((n) => ({ ...n, ...(n.session && { session: appSessionId(m.id, n.session) }) })) ?? null,
      deletion: m.deletion?.by
        ? {
            ...m.deletion,
            by: { ...m.deletion.by, session: appSessionId(m.deletion.by.machine, m.deletion.by.session) },
          }
        : (m.deletion ?? null),
    }));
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

  const pluginWith = (id: string): Plugin => one(need().plugins ?? [], id, "plugin");
  const pathOfPlugin = (plugin: string) => `/api/plugins/${encodeURIComponent(plugin)}`;
  const pluginChanges = async (plugin: string, commit?: string) => {
    const query = commit ? `?${new URLSearchParams({ commit: String(commit) })}` : "";
    return (await need().request("GET", `${pathOfPlugin(plugin)}/changes${query}`)) as PluginChanges;
  };
  /** The changes as they are now, if the person has seen the same. */
  const asSeen = async (plugin: string, seen: Pick<PluginChanges, "main" | "to">, commit?: string) => {
    const changes = await pluginChanges(plugin, commit);
    if (changes.main !== seen?.main || changes.to !== seen.to)
      throw new Error("The plugin has changed since you looked at it. Look at the changes again.");
    if (changes.problem) throw new Error(changes.problem);
    if (!changes.files.length) throw new Error("Your server already has the plugin like this.");
    return changes;
  };
  const branchChanges = async (branch: string) =>
    (await need().request(
      "GET",
      `/api/repo/changes?${new URLSearchParams({ branch: String(branch) })}`,
    )) as BranchChanges;
  const repoRemote = async () =>
    ((await need().request("GET", "/api/repo/remote")) as { remote: RepoRemote | null }).remote;
  /** Asks whether to link a folder, and then has `send` do it. `asks`: who wants this, if it is an agent. */
  const link = async (
    machine: string,
    folder: string,
    send: (place: { machine: string; folder: string }) => Promise<unknown>,
    plugin?: Plugin,
    asks = "",
  ): Promise<boolean> => {
    if (!isFolder(folder))
      throw new Error(
        "The path of the folder has to have 1 to 1000 characters, no invisible ones, and no “.” or “..” as a part.",
      );
    const { id, name, created } = one(await listMachines(), machine, "machine");
    const yes = await ask({
      yes: "Link",
      message: `Link ${plugin ? `the plugin “${plugin.name}” to ` : ""}the folder “${folder}” on “${name}”?`,
      detail: `${asks}You added this machine on ${day(created)}. All your apps then run the code in this folder, now and after each saved change. It can do there what you can do in the app, such as send messages to pi. Until you end the link, every program that runs as your user on “${name}” can change that code, and so act in your apps and, through them, on all your machines. If the plugin has a part for your server, your machines or the agent, the app asks you again before that part runs. After that yes, such a program can also change what runs there.`,
    });
    if (yes) await send({ machine: id, folder });
    return yes;
  };

  /** Asks whether a part of the plugin can run. `later`: what a program on the linked machine can change from then on. */
  const allow = async (plugin: Plugin, path: string, message: string, runs: string, later: string) => {
    const { id, machine, folder } = plugin;
    const from = machine && (await listMachines()).find((m) => m.id === machine);
    const where = from ? `“${from.name}”` : "a machine that is not in the list any more";
    const origin = folder
      ? `It comes from the folder “${folder}” on ${where}${from ? `, which you added on ${day(from.created)}` : ""}.`
      : "It comes from a folder whose link has ended.";
    const yes = await ask({
      yes: "Allow",
      message,
      detail: [
        `${origin} ${runs}`,
        folder
          ? `This counts for each later change in this folder too. Until you end the link, every program that runs as your user on ${where} can change ${later}.`
          : "The plugin is not linked, so this counts only for the version that your server has now.",
      ].join("\n\n"),
    });
    // The server refuses it if the plugin has another link by now than the one in the question.
    if (yes) await need().request("POST", `${pathOfPlugin(id)}/${path}`, { machine, folder });
    return yes;
  };

  /** Has a part of a plugin run a function. */
  const callPart = async (path: string, name: string, args: unknown[]): Promise<unknown> => {
    const answer = await need().request("POST", path, { function: name, args }, CALL_MS);
    const { value, error } = answer as { value?: unknown; error?: string };
    if (error !== undefined) throw new Error(error);
    return value;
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

  const startDeletion = async ({ id, name, created, state, size }: Machine): Promise<boolean> => {
    const joined = state !== "creating" && state !== "joining";
    const yes = await ask({
      yes: "Delete",
      message: `Delete the machine “${name}” with its whole disk?`,
      detail: [
        `You added it on ${day(created)}.${size ? ` It has ${sizeText(size)}.` : ""} Nobody can bring it back.`,
        joined
          ? `The server first archives the sessions. If a chat or work in a repo would be lost, it stops, and the app asks you again. ${NOT_NAMED}`
          : "It has not joined yet, so it has no sessions.",
      ].join("\n\n"),
    });
    if (yes) await need().request("POST", `${pathOf(id)}/deletion`, {});
    return yes;
  };

  /** Names the loss that the server has found, and sends the ID of this same one. */
  const confirmLoss = async ({ id, name, created }: Machine, deletion: Deletion, loss: Loss): Promise<boolean> => {
    const { by } = deletion;
    const asks = by
      ? `The session “${oneLine(by.title || "New session")}” on “${oneLine(by.machineName)}” asks you for this.\n\n`
      : "";
    const questions = questionsFor(
      lossPages(loss),
      "Delete and lose it",
      `Delete “${name}” and lose this?`,
      (page, last, first) =>
        [first ? asks : "", page, last ? `\n\nYou added this machine on ${day(created)}. ${NOT_NAMED}` : ""].join(""),
    );
    const loseNothing = {
      yes: "Delete",
      message: `Delete the machine “${name}” with its whole disk?`,
      detail: `${asks}The server has not found anything that would be lost. You added this machine on ${day(created)}. Nobody can bring it back. ${NOT_NAMED}`,
    };
    const forget = {
      yes: "Take it from the list",
      message: `Take “${name}” from the list without deleting it?`,
      detail: `${asks}You added this machine on ${day(created)}. The server cannot delete it: ${oneLine(loss.unchecked, 300)}\n\nThe machine itself can still exist, and the app cannot reach its sessions any more.`,
    };
    const nothing = !loss.unchecked && !loss.sessions.length && !loss.repos.length;
    const yes = await ask(...(loss.forgets ? [forget] : nothing ? [loseNothing] : questions));
    if (yes) await need().request("POST", `${pathOf(id)}/deletion`, { confirm: deletion.id });
    return yes;
  };

  const projectWith = (name: string): Project => {
    const project = need().projects?.find((p) => p.name === name);
    if (!project) throw new Error("The server has no such project any more.");
    return project;
  };
  const pathOfProject = (project: string) => `/api/projects/${encodeURIComponent(project)}`;
  /**
   * Where a project goes: on this machine, or with null on a new one, for which the server chooses a size if there is none.
   * The function `put` puts it there, after the yes, with `putOn`.
   */
  const placeFor = async (
    name: string,
    id: string | null,
    size: MachineSize | null,
    putOn = (id: string) => need().request("PUT", `${pathOfProject(name)}/machine`, { machine: id }),
  ) => {
    const machine = id === null ? null : one(await listMachines(), id, "machine");
    return {
      on: machine ? `on “${machine.name}”` : "on a new machine",
      text: machine
        ? `You added the machine “${machine.name}” on ${day(machine.created)}. ${PLACED}`
        : `Your server makes a new machine “${name}” ${size ? `with ${sizeText(size)}` : "of its usual size"}. ${PLACED}`,
      put: async () => {
        if (machine) return void (await putOn(machine.id));
        const made = (await need().request("POST", "/api/machines", { name, size: size ?? {} })) as {
          machine: Machine;
        };
        try {
          await putOn(made.machine.id);
        } catch (e) {
          throw new Error(`Your server makes the machine “${name}”, but not for the project: ${(e as Error).message}`);
        }
      },
    };
  };

  const addProject = async (project: NewProject, machine: string | null): Promise<boolean> => {
    need();
    const { name, repos, setup, size } = project;
    if (!isProjectName(name))
      throw new Error(
        "The name of a project has to have 1 to 64 lower-case letters, digits, “-” and “_”, and to begin with a letter or a digit.",
      );
    if (!Array.isArray(repos) || !repos.length || !repos.every((repo) => typeof repo === "string" && repo))
      throw new Error("A project needs the address of at least one repo.");
    if (typeof setup !== "string") throw new Error("The script has to be a text.");
    if (size !== null && !isSize(size)) throw new Error("The size of a machine has to be in whole numbers above 0.");
    if (need().projects?.some((p) => p.name === name)) throw new Error(`You already have a project “${name}”.`);
    const place = await placeFor(
      name,
      machine,
      size && { cpus: size.cpus, memoryMiB: size.memoryMiB, diskGiB: size.diskGiB },
    );
    const script = setup.trim() ? setup.trimEnd().split("\n") : [];
    // A plugin can have written it, so the person sees all that will run.
    const pages = inPages([
      `A commit on the branch main of your repo on the server adds the folder “projects/${name}”.`,
      place.text,
      allOf("The machine clones these repos:", repos),
      script.length ? allOf("It then runs this script “setup”:", script) : "The project has no script “setup”.",
    ]);
    const yes = await ask(...questionsFor(pages, "Add", `Add the project “${name}” ${place.on}?`));
    if (!yes) return false;
    await need().request("POST", "/api/projects", { name, repos, setup, ...(size && { size }) });
    try {
      await place.put();
    } catch (e) {
      throw new Error(`Your repo has the project “${name}” now, but it is on no machine yet: ${(e as Error).message}`);
    }
    return true;
  };

  /** Asks before the first step, or before the project leaves without its `teardown`. */
  const startLeaving = async ({ name, leaving }: Project, on: string, skip: boolean): Promise<boolean> => {
    const yes = await ask({
      yes: "Take it off",
      message: `Take the project “${name}” off ${on}${skip ? " without its script “teardown”" : ""}?`,
      detail: [
        leaving?.step === "teardown"
          ? "You have seen before what would be lost. If there is more by now, the app asks you again."
          : `The machine first looks for work in the folder “~/projects/${name}” that is nowhere else. If something would be lost, it stops, and the app asks you again.`,
        skip
          ? "Then the project's sessions are closed, and the folder is deleted. What the scripts have made outside of the folder stays on the machine."
          : "Then the project's sessions are closed, its script “teardown” runs, and the folder is deleted.",
        "The project stays in your repo, and you can put it on a machine again.",
      ].join("\n\n"),
    });
    if (yes) await need().request("POST", `${pathOfProject(name)}/leaving`, skip ? { skip } : {});
    return yes;
  };

  /** Names the loss that the machine has found, and sends the ID of this same one. */
  const confirmLeaving = async ({ name }: Project, on: string, { id }: Leaving, loss: Loss, skip: boolean) => {
    const then = skip
      ? "Its script “teardown” does not run."
      : "Before that, its sessions are closed and its script “teardown” runs.";
    const questions = questionsFor(
      lossPages(loss),
      "Take it off and lose it",
      `Take “${name}” off ${on} and lose this?`,
      (page, last) =>
        last
          ? `${page}\n\nThe folder “~/projects/${name}” is deleted. ${then} Nobody looks for files that Git ignores.`
          : page,
    );
    const unseen = {
      yes: "Take it off",
      message: `Take “${name}” off ${on} without a look at the machine?`,
      detail: `Nobody could look at it: ${oneLine(loss.unchecked, 300)}\n\nSo the app cannot say what is there that is nowhere else. The folder “~/projects/${name}” stays on the machine, and the script “teardown” does not run.`,
    };
    const yes = await ask(...(loss.unchecked ? [unseen] : questions));
    if (yes) await need().request("POST", `${pathOfProject(name)}/leaving`, { confirm: id, ...(skip && { skip }) });
    return yes;
  };

  /** Asks whether to put a project that `main` has on a machine. `asks`: who wants this, if it is an agent. */
  const place = async (name: string, machine: string | null, asks = "", putOn?: (id: string) => Promise<unknown>) => {
    const project = projectWith(name);
    const at = await placeFor(name, machine, project.size, putOn);
    const pages = inPages([...(asks ? [asks] : []), at.text, allOf("The machine clones these repos:", project.repos)]);
    const button = machine === null ? "Create and put it there" : "Put it there";
    const yes = await ask(...questionsFor(pages, button, `Put the project “${name}” ${at.on}?`));
    if (yes) await at.put();
    return yes;
  };

  const outputOf = async (path: string) => (await need().request("GET", `${path}/output`)) as ScriptOutput;

  return {
    addProject,
    placeProject: (name, machine) => place(name, machine),
    answerProjectRequest: async (project, machine, yes) => {
      const answer = () =>
        need().request("POST", "/api/project-requests/answer", { project, machine, yes: Boolean(yes) });
      if (!yes) {
        await answer();
        return true;
      }
      const request = need().projectRequests.find((q) => q.project === project && q.machine === machine);
      if (!request) throw new Error("This request does not wait for your answer any more.");
      const { title, machineName } = request.by;
      const session = `The session “${oneLine(title || "New session")}” on “${oneLine(machineName)}” asks you for this.`;
      return place(project, machine, session, answer);
    },
    takeProjectOff: async (name, skip) => {
      const project = projectWith(name);
      const { machine, leaving } = project;
      if (machine === null) throw new Error("The project is on no machine.");
      const on = `“${one(await listMachines(), machine, "machine").name}”`;
      const without = Boolean(skip) || Boolean(leaving?.skip);
      return leaving?.step === "asking" && leaving.loss
        ? confirmLeaving(project, on, leaving, leaving.loss, without)
        : startLeaving(project, on, without);
    },
    keepProject: async (name) => {
      await need().request("DELETE", `${pathOfProject(name)}/leaving`);
    },
    // These need no question: the scripts are those that the person has said yes to, and the runner also runs them by itself.
    updateProject: async (name) => {
      await need().request("POST", `${pathOfProject(name)}/update`);
    },
    updatePersonal: async (machine) => {
      await need().request("POST", `${pathOf(machine)}/personal/update`);
    },
    updateTimes: async () => {
      type Settings = { updateEvery: UpdateEvery; personalUpdateEvery: UpdateEvery | null };
      const settings = (await need().request("GET", "/api/settings")) as Settings;
      return { projects: settings.updateEvery, personal: settings.personalUpdateEvery };
    },
    setUpdateTimes: async ({ projects, personal }: Partial<UpdateTimes>) => {
      await need().request("PATCH", "/api/settings", {
        ...(projects !== undefined && { updateEvery: projects }),
        ...(personal !== undefined && { personalUpdateEvery: personal }),
      });
    },
    setProjectUpdates: async (name, every) => {
      await need().request("PATCH", pathOfProject(name), { updateEvery: every });
    },
    projectOutput: (name) => outputOf(pathOfProject(name)),
    personalOutput: (machine) => outputOf(`${pathOf(machine)}/personal`),
    createMachine: async (name, size) => {
      need();
      if (!isName(name)) throw new Error(BAD_NAME);
      if (!isSize(size)) throw new Error("The size of a machine has to be in whole numbers above 0.");
      const { cpus, memoryMiB, diskGiB } = size;
      const yes = await ask({
        yes: "Create",
        message: `Create the machine “${name}”?`,
        detail: `Your server makes a new machine with ${sizeText(size)}.`,
      });
      if (yes) await need().request("POST", "/api/machines", { name, size: { cpus, memoryMiB, diskGiB } });
      return yes;
    },
    startMachine: async (id) => {
      await need().request("POST", `${pathOf(id)}/start`);
      sessions?.wake(id);
    },
    stopMachine: async (id) => {
      need();
      sessions?.stopWaking(id); // before the request, since a try of the app to connect could start the machine again
      await need().request("POST", `${pathOf(id)}/stop`);
    },
    deleteMachine: async (id) => {
      const machine = one(await listMachines(), id, "machine");
      const { deletion } = machine;
      if (deletion?.step === "asking" && deletion.loss) return confirmLoss(machine, deletion, deletion.loss);
      if (deletion && deletion.step !== "checking") throw new Error("The server is deleting this machine.");
      return startDeletion(machine);
    },
    keepMachine: async (id) => {
      await need().request("DELETE", `${pathOf(id)}/deletion`);
    },
    sleepAfter: async () => ((await need().request("GET", "/api/settings")) as { sleepAfter: SleepAfter }).sleepAfter,
    setSleepAfter: async (sleepAfter) => {
      await need().request("PATCH", "/api/settings", { sleepAfter });
    },
    setMachineSleepAfter: async (id, sleepAfter) => {
      await need().request("PATCH", pathOf(id), { sleepAfter });
    },
    deletedMachines: async () => {
      type Deleted = Omit<DeletedMachine, "sessions"> & { sessions: Omit<ArchivedSession, "machine">[] };
      const { machines } = (await need().request("GET", "/api/archived")) as { machines: Deleted[] };
      const sessionsOf = (m: Deleted) => m.sessions.map((s) => ({ ...s, id: appSessionId(m.id, s.id), machine: m.id }));
      return machines.map((m) => ({ ...m, sessions: sessionsOf(m) }));
    },
    archiveSession,
    deleteArchivedSession,
    listMachines,
    addMachine: async (name) => {
      need();
      if (!isName(name)) throw new Error(BAD_NAME);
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
          detail: `You added this machine on ${day(created)}. Its agents can then start, read, message and stop sessions on all your other machines, also on those that you add later. They can also create machines, and start and stop those that your server has created. Before one is deleted for them, you are asked. This is not limited to agents: every program that runs as your user on “${name}” can then run any command on the others.`,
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
      const { name, created, state } = one(await listMachines(), id, "machine");
      const yes = await ask({
        yes: "Remove",
        message: `Remove the machine “${name}”?`,
        detail:
          state === "gone"
            ? `You added it on ${day(created)}. It does not exist any more, and this takes it from the list. Its archived sessions stay in theirs.`
            : `You added it on ${day(created)}. It loses its connection at once. Its sessions go on there, but the app cannot reach them any more. The links of folders there end. Their plugins go on only if the branch main of your repo on the server has them, or if they are old mods.`,
      });
      if (yes) await need().request("DELETE", pathOf(id));
      return yes;
    },
    sshSetup: async () => needSSH().setup,
    setUpSSH: async () => {
      const yes = await ask({
        yes: "Add the line",
        message: "Add a line to the file ~/.ssh/config on this computer?",
        detail: [
          `This line comes first in the file, and the rest stays as it is:\n\n${needSSH().setup.line}`,
          "It gives each of your machines a name for SSH. Every program that runs as your user on this computer can then log in to all of them, and starts this app for that if it does not run.",
        ].join("\n\n"),
      });
      if (yes) await needSSH().setUp();
      return yes;
    },
    undoSSH: async () => {
      const yes = await ask({
        yes: "Remove the line",
        message: "Remove the app's line from the file ~/.ssh/config on this computer?",
        detail: `The rest of the file stays as it is. Programs such as your editor can then no longer reach your machines by these names. This is the line:\n\n${needSSH().setup.line}`,
      });
      if (yes) needSSH().undo();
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
    linkPlugin: (machine, folder) => link(machine, folder, (place) => need().request("POST", "/api/plugins", place)),
    movePlugin: async (id, machine, folder) =>
      link(machine, folder, (place) => need().request("PATCH", pathOfPlugin(id), place), pluginWith(id)),
    answerLinkRequest: async (machine, folder, yes) => {
      const answer = (place: { machine: string; folder: string }) =>
        need().request("POST", "/api/link-requests/answer", { ...place, yes: Boolean(yes) });
      if (!yes) {
        await answer({ machine, folder });
        return true;
      }
      const request = need().pluginRequests.find((q) => q.machine === machine && q.folder === folder);
      if (request?.folder === undefined) throw new Error("This request does not wait for your answer any more.");
      const session = `The session “${oneLine(request.title || "New session")}” on this machine asks you for this.`;
      const installed = need().plugins?.find((p) => p.id === folder.split("/").at(-1));
      const instead = installed && `The folder then runs in place of your plugin “${oneLine(installed.name)}”.`;
      return link(machine, folder, answer, undefined, `${[session, instead].filter(Boolean).join(" ")}\n\n`);
    },
    branchChanges,
    acceptBranch: async (branch, seen) => {
      const changes = await branchChanges(branch);
      if (changes.commit !== seen?.commit || changes.main !== seen.main)
        throw new Error("The branch or your repo has changed since you looked at it. Look at the changes again.");
      if (changes.problem) throw new Error(changes.problem);
      const { commit, main, text, machineName, files } = changes;
      const linked = (id: string) => need().plugins?.some((p) => p.id === id && p.folder !== null) ?? false;
      const server = changes.plugins.some((p) => p.parts.includes("server"));
      const onMachines = changes.plugins.filter((p) => p.parts.includes("machine")).length;
      const forAgent = changes.plugins.filter((p) => p.parts.includes("agent")).length;
      const yes = await ask({
        yes: "Accept",
        message: `Accept the branch “${oneLine(branch)}” from “${oneLine(machineName)}”?`,
        detail: [
          `Its last commit is “${oneLine(text)}”. The branch main of your repo on the server gets all that this branch has: ${files.length} ${files.length === 1 ? "file changes" : "files change"}. All your apps then run its plugins, which can do there what you can do in the app, such as send messages to pi.`,
          files.some(({ path }) => !path.startsWith("plugins/")) &&
            "Your machines also run the scripts “setup” and “update” that the branch has in “personal” and in the folders of your projects, and the script “teardown” of a project that leaves its machine. They can do there what you can do.",
          ...changedByBranch(changes, linked),
          [
            server &&
              "Your yes counts for the parts on your server too. They run beside it all the time, can use the network, and can start, read and message sessions on all your machines.",
            onMachines > 0 &&
              `Your yes counts for the part on your machines too, which ${onMachines} of these plugins ${onMachines === 1 ? "has" : "have"}. It runs as your user on each machine on which the plugin calls it, and can read and change all your files there.`,
            forAgent > 0 &&
              `Your yes counts for the part for the agent too, which ${forAgent} of these plugins ${forAgent === 1 ? "has" : "have"}. Pi loads it in each session that starts on your machines. Its extensions run as your user, and can read and change all your files there.`,
          ]
            .filter(Boolean)
            .join(" "),
        ]
          .filter(Boolean)
          .join("\n\n"),
      });
      if (yes) await need().request("POST", "/api/repo/main", { branch, commit, main }, BUILD_MS);
      return yes;
    },
    repoRemote,
    setRepoRemote: async (text) => {
      need();
      const address = remoteAddress(text);
      const before = await repoRemote();
      const yes = await ask({
        yes: "Push it there",
        message: `Push your whole repo to “${address}”?`,
        detail: [
          "Your server pushes the branch main there with its whole history, now and after each change. Whoever can read the repo at this address sees all your plugins and projects.",
          "What others push to main there comes to you as a request, and nothing of it runs before your yes.",
          before &&
            before.address !== address &&
            `This takes the place of “${before.address}”, which keeps what it has.`,
        ]
          .filter(Boolean)
          .join("\n\n"),
      });
      if (yes) await need().request("PUT", "/api/repo/remote", { address });
      return yes;
    },
    removeRepoRemote: async () => {
      const remote = await repoRemote();
      if (!remote) throw new Error("Your repo has no remote any more.");
      const yes = await ask({
        yes: "Remove",
        message: `Remove the remote “${remote.address}”?`,
        detail:
          "Your server no longer pushes there, and no longer looks at what others push. The repo there keeps what it has.",
      });
      if (yes) await need().request("DELETE", "/api/repo/remote");
      return yes;
    },
    // Without a question, since the server does this by itself every few minutes.
    syncRepoRemote: async () =>
      ((await need().request("POST", "/api/repo/remote/sync", undefined, REMOTE_MS)) as { remote: RepoRemote | null })
        .remote,
    // Without a question, since a no changes nothing that runs.
    refuseBranch: async (branch, commit) => {
      await need().request("POST", "/api/repo/refuse", { branch, commit });
    },
    unlinkPlugin: async (id) => {
      const { name, folder, stays } = pluginWith(id);
      const yes = await ask({
        yes: "End the link",
        message: `End the link of the plugin “${name}”?`,
        detail: `The folder “${folder}” no longer runs in your apps, and stays as it is. ${
          stays
            ? "The plugin goes on as the branch main of your repo on the server has it. An old plugin that main lacks goes on as it was built before."
            : "The branch main of your repo on the server does not have this plugin, so it stops in all your apps."
        }`,
      });
      if (yes) await need().request("DELETE", `${pathOfPlugin(id)}/link`);
      return yes;
    },
    removePlugin: async (id) => {
      const { name, folder, stays } = pluginWith(id);
      const yes = await ask({
        yes: "Remove",
        message: `Remove the plugin “${name}”?`,
        detail: [
          "It goes from all your apps.",
          folder !== null && `The folder “${folder}” stays on its machine.`,
          stays &&
            "If the branch main of your repo on the server has it, a new commit removes it there. The commits before still have it.",
        ]
          .filter(Boolean)
          .join(" "),
      });
      if (yes) await need().request("DELETE", pathOfPlugin(id));
      return yes;
    },
    allowServerPart: async (id) => {
      const plugin = pluginWith(id);
      if (plugin.server?.state !== "asks") throw new Error("This plugin has no server part that waits for your yes.");
      return allow(
        plugin,
        "server",
        `Run the server part of the plugin “${plugin.name}”?`,
        "It runs beside your server all the time, also while your apps are closed and your machines are off. It can use the network, can read what the other server parts hold, and can call the machine parts of your plugins on all your machines. It can also start sessions on all your machines, and read, message, stop and archive those that are there.",
        "what runs on your server",
      );
    },
    allowMachinePart: async (id) => {
      const plugin = pluginWith(id);
      if (plugin.machinePart !== "asks") throw new Error("This plugin has no machine part that waits for your yes.");
      return allow(
        plugin,
        "machine",
        `Run the machine part of the plugin “${plugin.name}” on all your machines?`,
        "It runs on each machine on which the plugin calls it, also on those that you add later. It runs there as your user, so it can read and change all your files, and run commands.",
        "what runs on all your machines",
      );
    },
    allowAgentPart: async (id) => {
      const plugin = pluginWith(id);
      if (plugin.agentPart !== "asks")
        throw new Error("This plugin has no part for the agent that waits for your yes.");
      return allow(
        plugin,
        "agent",
        `Give the agent the part of the plugin “${plugin.name}” on all your machines?`,
        "Pi loads it in each session that starts from now on, also on the machines that you add later. Its skills and prompts tell the agent what to do. Its extensions run as your user, so they can read and change all your files, and run commands.",
        "what the agent does on all your machines",
      );
    },
    pluginHistory: async (id) =>
      ((await need().request("GET", `${pathOfPlugin(id)}/history`)) as { states: PluginState[] }).states,
    pluginChanges,
    publishPlugin: async (id, seen) => {
      const { name, folder, error, off } = pluginWith(id);
      const changes = await asSeen(id, seen);
      const yes = await ask({
        yes: "Publish",
        message: `Publish the plugin “${name}”?`,
        detail: [
          `A commit on the branch main of your repo on the server gets the files of the folder “${folder}”. The folder stays linked. Once its link ends, all your apps run what you publish now.`,
          changedFiles(changes),
          error && "The files in the folder cannot be built as they are now. This publishes the last ones that could.",
          changes.parts.includes("server") &&
            "The plugin has a part for your server. Your yes counts for that part too: once the link ends, it runs beside your server all the time, can use the network, and can start, read and message sessions on all your machines.",
          changes.parts.includes("machine") &&
            "The plugin has a part for your machines. Your yes counts for that part too: once the link ends, it runs as your user on each machine on which the plugin calls it, and can read and change all your files there.",
          changes.parts.includes("agent") &&
            "The plugin has a part for the agent. Your yes counts for that part too: once the link ends, pi loads it in each session that starts on your machines. Its extensions run as your user, and can read and change all your files there.",
          off && "The plugin is turned off, and stays so.",
        ]
          .filter(Boolean)
          .join("\n\n"),
      });
      const { main, to } = changes;
      if (yes) await need().request("POST", `${pathOfPlugin(id)}/publish`, { main, to }, BUILD_MS);
      return yes;
    },
    goBackWithPlugin: async (id, seen) => {
      const { name, folder, off } = pluginWith(id);
      if (!seen?.to) throw new Error("There is no such state of the plugin.");
      const changes = await asSeen(id, seen, seen.to);
      const { time = "", text = "" } = changes.state ?? {};
      const yes = await ask({
        yes: "Go back",
        message: `Take the plugin “${name}” back to how it was on ${day(time)}?`,
        detail: [
          `The commit was “${oneLine(text)}”. A new commit on the branch main of your repo on the server brings its files back, and all your apps run them. What came after stays in the history.`,
          folder && `The link of the folder “${folder}” ends. The folder itself stays as it is.`,
          changedFiles(changes),
          changes.parts.includes("server") &&
            "This state has a part for your server. Your yes counts for that part too: it runs beside your server all the time, can use the network, and can start, read and message sessions on all your machines.",
          changes.parts.includes("machine") &&
            "This state has a part for your machines. Your yes counts for that part too: it runs as your user on each machine on which the plugin calls it, and can read and change all your files there.",
          changes.parts.includes("agent") &&
            "This state has a part for the agent. Your yes counts for that part too: pi loads it in each session that starts on your machines. Its extensions run as your user, and can read and change all your files there.",
          off && "The plugin is turned off, and stays so.",
        ]
          .filter(Boolean)
          .join("\n\n"),
      });
      const { main, to } = changes;
      if (yes) await need().request("POST", `${pathOfPlugin(id)}/back`, { main, to }, BUILD_MS);
      return yes;
    },
    // Without a question, since the person may need this in a hurry.
    turnPluginOff: async (id) => {
      await need().request("POST", `${pathOfPlugin(id)}/off`);
    },
    turnPluginOn: async (id) => {
      const { name } = pluginWith(id);
      const yes = await ask({
        yes: "Turn on",
        message: `Turn on the plugin “${name}”?`,
        detail:
          "Its code runs in all your apps again. If it has a part for your server, your machines or the agent that you have allowed, that part can run again too.",
      });
      if (yes) await need().request("POST", `${pathOfPlugin(id)}/on`);
      return yes;
    },
    pluginLog: async (id, machine) => {
      const part = machine === undefined ? "server" : `machines/${encodeURIComponent(machine)}`;
      return ((await need().request("GET", `${pathOfPlugin(id)}/${part}/log`)) as { log: string }).log;
    },
    callServerPart: (id, name, args) => callPart(`${pathOfPlugin(id)}/server/call`, name, args),
    callMachinePart: async (id, machine, wake, name, args) => {
      const path = `${pathOfPlugin(id)}/machines/${encodeURIComponent(machine)}/call?wake=${wake}`;
      for (const end = Date.now() + STARTS_MS; ; ) {
        try {
          return await callPart(path, name, args);
        } catch (e) {
          const waits = wake && e instanceof Refused && e.code === WAKING && Date.now() < end;
          if (!waits) throw e;
        }
        await new Promise((resolve) => setTimeout(resolve, WAKING_MS));
      }
    },
  };
}
