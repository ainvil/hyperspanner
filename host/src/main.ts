#!/usr/bin/env node
// The chat host: serve | sessions | inspect | send | op
import { appendFileSync, mkdirSync, rmSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import type { Args } from "./args.ts";
import { parseArgs } from "./args.ts";
import { Attachments } from "./attachments.ts";
import { Chat, titleOf } from "./chat.ts";
import { claimChat } from "./claim.ts";
import { ChatClient, parseWait } from "./client.ts";
import { Kept } from "./kept.ts";
import { Messages } from "./messages.ts";
import { PiAdapter } from "./providers/pi/adapter.ts";
import type { RegistryEntry, Runs } from "./registry.ts";
import { readRegistry, writeRegistry } from "./registry.ts";
import { serveSessions } from "./saved.ts";
import { ChatServer, socketPath } from "./server.ts";
import { getAgentParts, runStartScript } from "./startscript.ts";

const USAGE = `hyperspanner-host serve   --chat <id> --cwd <dir> [--state-dir <dir>] [--session <file>] [--pi <cmd>] [--runner <path>] [--reopened] [-- <pi args>]
  (--pi <cmd> or HYPERSPANNER_PI picks the pi binary; the default state folder is ~/.local/state/hyperspanner;
  --reopened: the session was closed since the chat's last host;
  --runner names the runner's program, which gives pi the tools that manage other sessions.
  The runner of the state folder then also runs the script start before each start of pi)
hyperspanner-host sessions
  (answers the runner's requests for the list of Pi's saved sessions, until its input ends)
hyperspanner-host inspect --chat <id> [--state-dir <dir>] [--wait 'phase=idle,items>=3'] [--timeout <s>]
  (inspect/send/op wait up to --timeout seconds, default 10 s for connecting and 30 s for --wait, for a starting host)
hyperspanner-host send    --chat <id> [--state-dir <dir>] [--mode auto|steer|followUp] [--image <path>]... <text>
hyperspanner-host op      --chat <id> [--state-dir <dir>] <op> ['<json args>']`;

/** serve's exit when another live host has the chat (claim.ts). */
const EXIT_CHAT_TAKEN = 3;

/** Adds a line to the chat's log, once serve has opened it. */
let log = (_msg: string): void => {};

function die(msg: string): never {
  process.stderr.write(`hyperspanner-host: ${msg}\n`);
  process.exit(2);
}

function defaultStateDir(): string {
  return join(homedir(), ".local", "state", "hyperspanner");
}

async function serve(a: Args): Promise<void> {
  const chatId = a.flags.get("chat")?.[0] ?? die("serve needs --chat");
  if (!/^[\w.-]+$/.test(chatId)) die("--chat must be [A-Za-z0-9_.-]");
  const cwd = resolve(a.flags.get("cwd")?.[0] ?? process.cwd());
  const stateDir = resolve(a.flags.get("state-dir")?.[0] ?? defaultStateDir());
  const sessionArg = a.flags.get("session")?.[0];
  const session = sessionArg ? resolve(sessionArg) : null;
  let socket: string;
  try {
    socket = socketPath(stateDir, chatId);
  } catch (e) {
    die((e as Error).message);
  }
  const logDir = join(stateDir, "logs");
  mkdirSync(logDir, { recursive: true, mode: 0o700 });
  const logFile = join(logDir, `${chatId}.log`);
  log = (msg) => {
    try {
      appendFileSync(logFile, `${new Date().toISOString()} ${msg}\n`);
    } catch {}
  };
  const previous = readRegistry(stateDir, chatId);
  // One host per chat (claim.ts): before the registry, the chat's files or the agent.
  const claimed = claimChat(stateDir, chatId);
  if (!claimed.ok) {
    const h = claimed.holder;
    const msg = `chat ${chatId} already has a host (pid ${h.pid}): not starting a second one`;
    log(`refused: ${msg} (pid=${process.pid})`);
    process.stderr.write(`hyperspanner-host: ${msg}\n`);
    process.exit(EXIT_CHAT_TAKEN);
  }
  if (claimed.tookOver) log(`took over the claim of a host that died (pid ${claimed.tookOver.pid})`);
  const command = a.flags.get("pi")?.[0] || process.env.HYPERSPANNER_PI || "pi";
  const runner = a.flags.get("runner")?.[0];
  const adapter = new PiAdapter({ cwd, command, args: a.after, registry: { chat: chatId, stateDir }, runner });
  log(`serve chat=${chatId} cwd=${cwd} session=${session ?? "-"} cmd=${command} pid=${process.pid}`);

  // Images saved by an earlier run of this chat belong to items that no longer exist.
  rmSync(join(stateDir, "images", chatId), { recursive: true, force: true });
  const sessionFile = session ?? previous?.sessionFile ?? null;
  // Not if the chat starts on another session than its last host had.
  const sameSession = sessionFile === previous?.sessionFile;
  const questions = (sameSession && previous?.questions) || [];
  const last = previous?.runs ?? { finished: 0, failed: 0, questions: 0, active: false };
  // The last host was killed during a run, so that one has failed. The runner has counted it in the same way.
  const cutOff = last.active && !previous?.questions?.length;
  const runs: Runs = { ...last, failed: last.failed + (cutOff ? 1 : 0), active: questions.length > 0 };
  // The notice asks for a message, which an open question makes wrong: it waits for its answer.
  const interrupted =
    sameSession && !questions.length && (previous?.phase === "working" || previous?.phase === "compacting");
  // Until Pi has opened a session that the person resumes, or if another program has it, the list shows its title too.
  const saved = session && session !== previous?.sessionFile ? adapter.sessions.describe(session)?.info : undefined;
  let entry: RegistryEntry = {
    v: 1,
    chat: chatId,
    pid: process.pid,
    socket: null,
    cwd,
    sessionFile,
    agentVersion: null,
    title:
      sessionFile === previous?.sessionFile
        ? (previous?.title ?? null)
        : saved
          ? titleOf(saved.name, saved.firstMessage)
          : null,
    phase: null,
    asks: questions.length > 0,
    works: true, // it starts
    subagents: 0,
    processes: 0,
    lastMessageAt: 0,
    runsWithoutPerson: previous?.runsWithoutPerson ?? 0,
    takesPlugins: true,
    runs,
    questions,
  };
  // Only the chat's claim holder writes the registry: none after the claim is released.
  let holding = true;
  const save = (patch: Partial<RegistryEntry>) => {
    entry = { ...entry, ...patch };
    if (!holding) return;
    try {
      writeRegistry(stateDir, entry);
    } catch (e) {
      log(`registry write failed: ${e}`);
    }
  };
  // The claim goes last on the way out: the next host of this chat may start as soon as it does.
  const release = () => {
    holding = false;
    claimed.release();
  };

  let shuttingDown = false;
  let registryCheck: NodeJS.Timeout | undefined;
  const kept = new Kept(join(stateDir, "queue", `${chatId}.json`), log);
  const attachments = new Attachments(join(stateDir, "attachments", chatId));
  let onNeeds = () => {};
  const chat = new Chat({
    chat: chatId,
    cwd,
    session,
    adapter,
    log,
    imageDir: join(stateDir, "images", chatId),
    attachments,
    messages: new Messages(
      join(stateDir, "messages", `${chatId}.jsonl`),
      log,
      questions.length > 0,
      new Set(kept.all.map((m) => m.message)),
    ),
    kept,
    reopened: a.flags.has("reopened"),
    onSessionFile: (f) => {
      if (f && f !== entry.sessionFile) save({ sessionFile: f });
    },
    onVersion: (v) => save({ agentVersion: v }),
    onOwnMessage: () => save({ lastMessageAt: Date.now() }),
    runsWithoutPerson: entry.runsWithoutPerson,
    onRunsWithoutPerson: (runsWithoutPerson) => save({ runsWithoutPerson }),
    runs,
    onRuns: (now) => save({ runs: now }),
    questions,
    // At once, and not with the next patch: the host can be killed at any moment.
    onQuestions: (now) => {
      if (JSON.stringify(now) !== JSON.stringify(entry.questions)) save({ questions: structuredClone(now) });
    },
    onNeeds: () => onNeeds(),
    onShutdown: () => void exit(0),
    ...(runner
      ? {
          runStartScript: (signal: AbortSignal) => runStartScript(stateDir, chatId, signal),
          getAgentParts: (signal: AbortSignal) => getAgentParts(stateDir, chatId, signal),
        }
      : {}),
  });
  const server = new ChatServer(chat, socket, log);
  const saveChat = () => {
    // Not on the way out: a run that the host's end cuts off stays in the registry, for the next host.
    if (shuttingDown) return;
    const { phase, historyPending, dialog } = chat.state;
    // Until the session is in the timeline, and if it can't be opened, the title that the chat's last host knew stays.
    const unknown = historyPending || phase === "starting" || phase === "conflict" || phase === "error";
    const title = unknown ? entry.title : chat.chatTitle();
    const asks = dialog !== null;
    const now = { phase, title, asks, ...chat.needs() };
    if (Object.entries(now).some(([k, v]) => entry[k as keyof typeof now] !== v)) save(now);
  };
  onNeeds = saveChat;
  chat.sinks.push({ patch: saveChat, snapshot: saveChat, toast: () => {}, bye: () => {} });

  const exit = async (code: number) => {
    if (shuttingDown) return;
    shuttingDown = true;
    log("shutting down");
    clearInterval(registryCheck);
    try {
      await chat.stopAgent(true);
    } catch {}
    chat.releaseLock();
    // Cleared only while the registry names this host: a second host of the chat may have
    // written it since, and the chat (connected to that one) must keep finding it.
    if (readRegistry(stateDir, chatId)?.pid === process.pid)
      save({ pid: null, socket: null, works: false, subagents: 0, processes: 0 });
    // Before the claim goes: closing removes the socket file, which would else be the next host's.
    await server.close().catch(() => {});
    release();
    process.exit(code);
  };
  for (const sig of ["SIGTERM", "SIGINT", "SIGHUP"] as const) process.on(sig, () => void exit(0));
  process.on("exit", () => {
    chat.killAgent();
    release();
  });
  process.on("uncaughtException", (e) => {
    log(`uncaught: ${e?.stack ?? e}`);
  });
  process.on("unhandledRejection", (e) => {
    log(`unhandled rejection: ${(e as Error)?.stack ?? e}`);
  });

  await server.listen();
  save({ socket: server.path });
  // The claim says who the chat's host is; the registry is how clients find it, so it must agree.
  // Anything else that wrote it (a second host of the chat) or removed it would leave this host
  // serving a chat nobody can reach, and the runner starting hosts that refuse.
  registryCheck = setInterval(() => {
    if (shuttingDown || readRegistry(stateDir, chatId)?.pid === process.pid) return;
    log("the registry didn't name this host: written back");
    save({});
  }, Number(process.env.HYPERSPANNER_REGISTRY_CHECK_MS) || 2000);
  registryCheck.unref();
  chat.start(entry.sessionFile);
  if (interrupted)
    chat.notice(
      "warning",
      "The chat's host ended while Pi was working, so the run was interrupted. Send a message to go on.",
    );
}

async function withClient<T>(a: Args, fn: (c: ChatClient) => Promise<T>): Promise<T> {
  const chatId = a.flags.get("chat")?.[0] ?? die("needs --chat");
  const stateDir = resolve(a.flags.get("state-dir")?.[0] ?? defaultStateDir());
  // The host may still be starting: wait for its registry entry and a welcome.
  const timeoutMs = Number(a.flags.get("timeout")?.[0] ?? "10") * 1000;
  const c = await ChatClient.waitForHost(stateDir, chatId, timeoutMs);
  try {
    return await fn(c);
  } finally {
    c.close();
  }
}

async function main(): Promise<void> {
  const a = parseArgs(process.argv.slice(2));
  switch (a.cmd) {
    case "serve":
      return serve(a);
    case "sessions":
      return serveSessions();
    case "inspect": {
      const startedAt = Date.now();
      return withClient(a, async (c) => {
        const spec = a.flags.get("wait")?.[0];
        if (spec) {
          const timeout = Number(a.flags.get("timeout")?.[0] ?? "30") * 1000 - (Date.now() - startedAt);
          await c.waitFor(parseWait(spec), timeout, spec).catch((e) => {
            process.stdout.write(
              JSON.stringify({ state: c.state, items: c.items, hasOlder: c.hasOlder }, null, 2) + "\n",
            );
            die(e.message);
          });
        }
        process.stdout.write(JSON.stringify({ state: c.state, items: c.items, hasOlder: c.hasOlder }, null, 2) + "\n");
      });
    }
    case "send":
      return withClient(a, async (c) => {
        const text = a.rest.join(" ");
        const data = await c.req("send", {
          text,
          mode: a.flags.get("mode")?.[0] ?? "auto",
          images: a.flags.get("image") ?? [],
        });
        process.stdout.write(JSON.stringify(data) + "\n");
      });
    case "op":
      return withClient(a, async (c) => {
        const [op, json] = a.rest;
        if (!op) die("op needs a name");
        const data = await c.req(op, json ? JSON.parse(json) : {}, 120_000);
        process.stdout.write(JSON.stringify(data, null, 2) + "\n");
      });
    default:
      process.stdout.write(USAGE + "\n");
      process.exit(a.cmd === "help" || a.cmd === "--help" ? 0 : 2);
  }
}

main().catch((e) => {
  log(`failed to start: ${e?.stack ?? e}`);
  die(e instanceof Error ? e.message : String(e));
});
