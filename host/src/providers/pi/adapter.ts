// Pi, through `pi --mode rpc`. Spawns and supervises Pi, turns its RPC events
// and its session's entries into normalized events, and carries out the
// core's commands. The settle fallback (a `get_state` probe after a quiet
// spell) lives here because it is Pi's.
import { execFile } from "node:child_process";
import { lstatSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { stripVTControlCharacters } from "node:util";
import { Minimatch } from "minimatch";
import lockfile from "proper-lockfile";
import { EXTENSION_SENDER, parseHcEnvelope } from "../../sender.ts";
import { newId } from "../../timeline.ts";
import type {
  AdapterHost,
  AdapterOptions,
  AgentCommand,
  AgentModel,
  AgentPart,
  AskAnswer,
  AssistantBlock,
  Disposition,
  EventOf,
  ImageBlock,
  ModelInfo,
  NormalizedEvent,
  Prompt,
  SessionSource,
  SkillLead,
  StartInfo,
  StopReason,
  Usage,
  UsageInfo,
} from "../types.ts";
import { AgentError } from "../types.ts";
import { contentText, countImages, echoText, imageBlocks, resultImages, resultText, summaryText } from "./content.ts";
import type { ExitInfo, Oversized, PiRecord } from "./rpc.ts";
import { PiProcess } from "./rpc.ts";
import { agentDir, sessionSource, tilde } from "./sessions.ts";
import { expandSkills, PiSkillFiles, piSkillBlock, userText } from "./skill.ts";

type Rec = Record<string, any>;

/** The status by which extension/pi-chat-session-change.ts says that Pi has opened another session. */
const SESSION_CHANGE = "pi-chat-session-change";
/** The status in which extension/pi-chat-subagents-processes.ts says how many subagents and processes run. */
const RUNNING = "pi-chat-running";

/** How long a stop or a change of the queue waits for Pi to empty its queue. */
const CLEAR_QUEUE_MS = 5000;
/** A message that Pi has given back from its queue. `id`: the host's, if it is the host's message. */
type Gone = { text: string; id: string | null };

function str(v: unknown): string | undefined {
  return typeof v === "string" ? v : undefined;
}
function num(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

export function mapModel(m: Rec | undefined | null): ModelInfo | null {
  if (!m || typeof m !== "object" || typeof m.id !== "string") return null;
  return {
    provider: String(m.provider ?? ""),
    id: m.id,
    name: String(m.name ?? m.id),
    reasoning: m.reasoning === true,
    contextWindow: typeof m.contextWindow === "number" ? m.contextWindow : null,
    input: Array.isArray(m.input) ? m.input.map(String) : ["text"],
  };
}

const levelSuffix = /:(off|minimal|low|medium|high|xhigh|max)$/;

type Favorite = { provider: string; modelId: string; favorite: boolean };

// Unlike a settings lookup, a failed read must never become an empty file on save.
function settingsForEdit(path: string) {
  let settings: Rec;
  try {
    settings = JSON.parse(readFileSync(path, "utf8"));
  } catch (e: any) {
    if (e.code === "ENOENT") return {};
    throw e;
  }
  if (!settings || typeof settings !== "object" || Array.isArray(settings))
    throw new Error(`Invalid settings in ${path}`);
  return settings;
}

function modelSettings(cwd: string, args: string[]): string {
  const flags = args.includes("--") ? args.slice(0, args.indexOf("--")) : args;
  const trust = flags.findLast((a) => ["--no-approve", "-na", "--approve", "-a"].includes(a));
  if (trust !== "--no-approve" && trust !== "-na") {
    const project = join(cwd, ".pi", "settings.json");
    if (Object.hasOwn(settingsForEdit(project), "enabledModels")) return project;
  }
  const i = flags.lastIndexOf("--agent-dir");
  return resolve(cwd, tilde(i < 0 ? agentDir() : flags[i + 1]!), "settings.json");
}

async function saveFavorite(path: string, models: AgentModel[], change: Favorite) {
  mkdirSync(dirname(path), { recursive: true });
  const release = await lockfile.lock(path, { realpath: false, retries: { retries: 4, minTimeout: 30 } });
  try {
    if (lstatSync(path, { throwIfNoEntry: false })?.isSymbolicLink())
      throw new Error(`Cannot edit linked settings: ${path}`);
    const settings = settingsForEdit(path);
    const patterns = editPatterns(settings.enabledModels, models, change);
    if (patterns !== settings.enabledModels) {
      settings.enabledModels = patterns;
      const tmp = `${path}.${newId()}.tmp`;
      try {
        writeFileSync(tmp, JSON.stringify(settings, null, 2) + "\n", { flag: "wx", mode: 0o600 });
        renameSync(tmp, path);
      } finally {
        rmSync(tmp, { force: true });
      }
    }
    return patterns;
  } finally {
    await release();
  }
}

const modelKey = (m: AgentModel) => `${m.provider}/${m.id}`;

// Resolve a qualified reference before considering bare ids: another provider
// can offer a model whose id is itself "openai/gpt-5".
function scopeMatches(models: AgentModel[], patterns: string[] = []) {
  if (!Array.isArray(patterns) || patterns.some((p) => typeof p !== "string"))
    throw new Error("Expected enabledModels to be a list of model patterns");
  const full = new Map(models.map((m) => [modelKey(m), m]));
  const bare = new Map<string, AgentModel[]>();
  for (const m of models) {
    const group = bare.get(m.id);
    if (group) group.push(m);
    else bare.set(m.id, [m]);
  }
  return patterns.map((pattern) => {
    const level = pattern.match(levelSuffix)?.[0] ?? "";
    const base = pattern.slice(0, pattern.length - level.length);
    const exact = full.get(pattern) ?? full.get(base);
    let matches = exact ? [exact] : (bare.get(pattern) ?? bare.get(base));
    if (!matches && /[*?[]/.test(base)) {
      const glob = new Minimatch(base, { nocase: true });
      matches = models.filter((m) => glob.match(modelKey(m)) || glob.match(m.id));
    }
    return { pattern, level, matches: matches ?? [] };
  });
}

function editPatterns(patterns: string[] = [], models: AgentModel[], { provider, modelId, favorite }: Favorite) {
  const target = models.find((m) => m.provider === provider && m.id === modelId);
  if (!target) throw new Error("Model not found");
  const entries = scopeMatches(models, patterns);
  if (entries.some((e) => e.matches.includes(target)) === favorite) return patterns;
  if (favorite) return [...patterns, modelKey(target)];
  return entries.flatMap(({ pattern, level, matches }) =>
    matches.includes(target) ? matches.filter((m) => m !== target).map((m) => modelKey(m) + level) : [pattern],
  );
}

/** Pi message usage in protocol form (`cost` is Pi's `cost.total`). */
function usageOf(m: Rec): Usage | undefined {
  const u = m.usage;
  if (!u || typeof u !== "object") return undefined;
  const n = (v: unknown) => num(v) ?? 0;
  const cost = typeof u.cost === "object" && u.cost ? (num(u.cost.total) ?? null) : (num(u.cost) ?? null);
  return { input: n(u.input), output: n(u.output), cacheRead: n(u.cacheRead), cacheWrite: n(u.cacheWrite), cost };
}

/** A finished Pi assistant message → `assistant_end`. */
export function assistantEnd(m: Rec): EventOf<"assistant_end"> {
  const raw: Rec[] = Array.isArray(m.content)
    ? m.content
    : typeof m.content === "string"
      ? [{ type: "text", text: m.content }]
      : [];
  const content: (AssistantBlock | null)[] = raw.map((b) => {
    if (!b || typeof b !== "object") return null;
    if (b.type === "text") return { type: "text", text: String(b.text ?? "") };
    if (b.type === "thinking") return { type: "thinking", text: String(b.thinking ?? "") };
    if (b.type === "toolCall")
      return { type: "toolCall", callId: String(b.id), name: String(b.name ?? "tool"), args: b.arguments };
    return null;
  });
  let stopReason = str(m.stopReason) as StopReason | undefined;
  const error = str(m.errorMessage);
  // Pi 1.5 ends an aborted request with stopReason "error" and "This operation was aborted".
  if (stopReason === "error" && error && /\babort(ed)?\b/i.test(error)) stopReason = "aborted";
  const usage = usageOf(m);
  const durationMs = num(m.durationMs);
  const model = str(m.provider) && str(m.model) ? `${m.provider}/${m.model}` : undefined;
  return {
    type: "assistant_end",
    content,
    ...(stopReason ? { stopReason } : {}),
    ...(error ? { error } : {}),
    ...(model ? { model } : {}),
    ...(usage ? { usage } : {}),
    ...(durationMs !== undefined ? { durationMs } : {}),
  };
}

/**
 * `get_entries` → the messages of the current branch, oldest first, with each compaction at the place where it happened.
 * Pi's `get_messages` has only what the model still sees: it leaves out what a compaction summarized.
 */
export function branchMessages(entries: Rec[], leafId: string | null): Rec[] {
  const byId = new Map(entries.map((e) => [e.id, e]));
  const branch: Rec[] = [];
  for (let e = byId.get(leafId); e; e = byId.get(e.parentId)) branch.push(e);
  return branch
    .reverse()
    .map(entryMessage)
    .filter((m) => m !== null);
}

/** The message that Pi makes of a session's entry, or null if the entry has none. */
function entryMessage(e: Rec): Rec | null {
  const timestamp = Date.parse(e.timestamp);
  switch (e.type) {
    case "message":
      return e.message;
    case "custom_message":
      return { ...e, role: "custom", timestamp };
    case "compaction":
      return { ...e, role: "compactionSummary", timestamp };
    case "branch_summary":
      return { ...e, role: "branchSummary", timestamp };
    default: // a change of the model or the name, an extension's state, ...
      return null;
  }
}

/** Pi's messages → the events that rebuild the timeline. */
function historyEvents(messages: Rec[]): NormalizedEvent[] {
  const out: NormalizedEvent[] = [];
  for (const m of messages) {
    const ts = num(m.timestamp) ?? Date.now();
    switch (m.role) {
      case "user":
        out.push({
          type: "user_message",
          ...userText(echoText(m.content)),
          images: countImages(m.content),
          imageBlocks: imageBlocks(m.content),
          source: "composer",
          ts,
        });
        break;
      case "assistant":
        out.push({ ...assistantEnd(m), ts });
        break;
      case "toolResult": {
        const result = { content: m.content, details: m.details };
        const durationMs = num(m.durationMs);
        out.push({
          type: "tool_ended",
          callId: String(m.toolCallId),
          name: str(m.toolName) ?? "tool",
          isError: m.isError === true,
          output: resultText(result),
          images: resultImages(result),
          result,
          ...(durationMs !== undefined ? { durationMs } : {}),
          ts,
        });
        break;
      }
      case "custom":
        if (m.display !== false)
          out.push({ type: "custom", customType: str(m.customType) ?? "custom", text: contentText(m.content), ts });
        break;
      case "bashExecution": {
        const callId = newId("bash");
        const args = { command: m.command };
        const output = String(m.output ?? "");
        out.push({ type: "tool_call", callId, name: "bash", args, ts });
        out.push({
          type: "tool_ended",
          callId,
          name: "bash",
          isError: m.cancelled === true || (m.exitCode ?? 0) !== 0,
          output,
          result: { content: [{ type: "text", text: output }], structuredContent: { exit_code: m.exitCode ?? null } },
          ts,
        });
        break;
      }
      case "compactionSummary":
        out.push({
          type: "notice",
          level: "info",
          source: "compaction",
          text: `Compacted the conversation (${Math.round((num(m.tokensBefore) ?? 0) / 1000)}k tokens before).`,
          summary: summaryText(m.summary),
          ts,
        });
        break;
      case "branchSummary":
        out.push({
          type: "notice",
          level: "info",
          source: "host",
          text: "Continued from another branch.",
          summary: summaryText(m.summary),
          ts,
        });
        break;
    }
  }
  return out;
}

/** Whether `text` is the message `u`, as Pi has it in its queue and in its echo: with its skills expanded. */
const isText = (u: { text: string; lead?: SkillLead }, text: string): boolean =>
  u.text === text || (!!u.lead && text.startsWith("<skill ") && text.endsWith(u.lead.rest));

/**
 * The parts without which Pi has to start again, each with the reason. Pi ends at its start if an extension fails to load,
 * or has a tool or a flag of another extension, and then names both. If it names none, each part can be the cause.
 */
export function failedParts({ stderr }: Pick<ExitInfo, "stderr">, parts: AgentPart[]): Map<AgentPart, string> {
  const failed = new Map<AgentPart, string>();
  const partOf = (text: string) => parts.find((p) => text.startsWith(`${p.folder}/`));
  const errors = [...stripVTControlCharacters(stderr).matchAll(/Failed to load extension "(.+?)": (.*)/g)];
  for (const [, path, error] of errors) {
    const part = partOf(path!) ?? partOf(/ conflicts with (.*)$/.exec(error!)?.[1] ?? "");
    if (part && !failed.has(part)) failed.set(part, error!);
  }
  if (!errors.length) for (const part of parts) failed.set(part, "Pi ended at its start, and did not name the cause.");
  return failed;
}

/** A message of the host that Pi hasn't echoed yet. */
type Unechoed = {
  id: string;
  kind: "prompt" | "steer" | "followUp";
  text: string;
  lead?: SkillLead;
  images: ImageBlock[];
  /** Pi has answered the `prompt`. It does so before it starts the message's run. */
  answered?: boolean;
};

export class PiAdapter {
  private opts: AdapterOptions;
  private proc: PiProcess | null = null;
  private host: AdapterHost | null = null;
  private activity = 0;
  private probeTimer: NodeJS.Timeout | null = null;
  /** Resolves once the last Pi that `dispose` stopped is gone, with the host's messages that this Pi still took. */
  private stopped: Promise<string[]> = Promise.resolve([]);
  /**
   * The host's messages Pi hasn't echoed yet, oldest first. Pi has no message
   * ids, so its echoes are matched by their text, and else in the order it delivers them: a
   * prompt at once, then steers, then follow-ups (Pi drains the steers before a follow-up).
   */
  private unechoed: Unechoed[] = [];
  /** How many messages wait in Pi's queue, by its last queue_update, without those known to be an extension's. */
  private queued = { steer: 0, followUp: 0 };
  /** The texts that an extension put into Pi's queue, until Pi echoes them. */
  private extensions = new Set<string>();
  /** Every entry of Pi's last queue_update is one of ours: a steer can be taken back (clear, re-add the others). */
  private queueOurs = false;
  /** Removals run one at a time (each clears Pi's queue and re-adds). */
  private queueOp: Promise<unknown> = Promise.resolve();
  /** Each skill command's SKILL.md, by Pi's `get_commands` (skills.ts): a message's second and later skills are read from it. */
  private skillFiles = new PiSkillFiles(() => this.require().request("get_commands", {}, 15_000) as Promise<Rec>);
  /**
   * Prompts reach Pi one at a time, in the order `prompt` was called: one that
   * first looks up skill files can't be overtaken (Pi matches echoes by order).
   */
  private sendOrder: Promise<unknown> = Promise.resolve();
  /** How often Pi has said that the session has another name. */
  private renames = 0;
  /** The session Pi was on when it last answered `get_state`. */
  private sessionId: unknown = undefined;
  /** Changes of the model and the thinking level run one at a time: until Pi has switched the model, it answers about the old one. */
  private changes: Promise<unknown> = Promise.resolve();

  constructor(opts: AdapterOptions) {
    this.opts = opts;
  }

  /** The Pi process is up. */
  get alive(): boolean {
    return !!this.proc && !this.proc.exited;
  }

  private emit(ev: NormalizedEvent): void {
    this.host?.emit(ev);
  }

  private require(): PiProcess {
    if (!this.proc) throw new Error("Pi is not running. Use /reload to restart it.");
    return this.proc;
  }

  // ---------------------------------------------------------------- lifecycle

  /**
   * Spawn Pi on `session` (null = a new one). Emits `version`, `session`,
   * `model`, `thinking_levels` and `thinking` events as they become known.
   * Resolves when Pi answers; rejects when it doesn't start (an `exited` event
   * follows if the process died). The `variables` are those that the person's script `start` has set for this Pi.
   * If Pi can't start with one of the `agentParts`, it starts without it, and a notice says so.
   */
  async start(
    session: string | null,
    host: AdapterHost,
    variables: Record<string, string>,
    agentParts: AgentPart[] = [],
  ): Promise<StartInfo> {
    this.host = host;
    this.unechoed = [];
    this.queued = { steer: 0, followUp: 0 };
    this.extensions.clear();
    this.queueOurs = false;
    // They come from the host's own install, so they always fit this adapter.
    const extension = (file: string) => ["-e", join(import.meta.dirname, "../../../extension", file)];
    const { runner } = this.opts;
    const args = [
      "--mode",
      "rpc",
      ...extension("pi-chat-session-change.ts"), // before any other extension, also those in the person's Pi arguments
      ...this.opts.args,
      ...(session ? ["--session", session] : []),
      ...extension("ask-user/pi-chat-ask-user.ts"),
      ...extension("pi-chat-subagents-processes.ts"),
      ...(runner
        ? [
            ...extension("hyperspanner-mcp.ts"),
            ...extension("hyperspanner-worktrees.ts"),
            ...extension("hyperspanner-memory.ts"),
            // It points to the guide, the types and the samples with paths that are the same in the repo and in the archive.
            "--skill",
            join(import.meta.dirname, "../../../skills/hyperspanner"),
          ]
        : []),
    ];
    const { chat, stateDir } = this.opts.registry;
    const env = {
      ...process.env,
      ...variables,
      HERDR_CHAT_HOST: "1",
      PI_CHAT_ID: chat,
      PI_CHAT_STATE_DIR: stateDir,
      ...(runner ? { HYPERSPANNER_RUNNER: runner, HYPERSPANNER_START_VARIABLES: Object.keys(variables).join() } : {}),
    };
    let current: PiProcess;
    let ready = false;
    // The person hears of them once Pi has started without them. If it fails without them too, they can be innocent.
    const left = new Map<AgentPart, string>();
    const spawn = (parts: AgentPart[]) => {
      // Ours come first, so that Pi names a plugin if it has a tool of ours. Pi loads those of the person after all of these.
      const all = [...args, ...parts.flatMap((p) => ["-e", p.folder])];
      host.log(`spawn ${this.opts.command} ${all.join(" ")}`);
      const pi = new PiProcess({ command: this.opts.command, args: all, cwd: this.opts.cwd, env });
      current = this.proc = pi;
      this.listen(pi, host, (info) => {
        const failed = ready || info.spawnError ? new Map<AgentPart, string>() : failedParts(info, parts);
        if (!failed.size) return false;
        for (const [part, why] of failed) left.set(part, why);
        spawn(parts.filter((p) => !failed.has(p)));
        return true;
      });
    };
    spawn(agentParts);
    this.probeVersion(host);
    for (;;) {
      const pi = current!;
      try {
        const { st } = await this.readState(0);
        ready = true;
        for (const [part, why] of left)
          host.emit({
            type: "notice",
            level: "warning",
            source: "host",
            text: `Pi has started without the skills and extensions of the plugin “${part.plugin}”: ${why}`,
          });
        return { streaming: st.isStreaming === true, hasHistory: (st.messageCount ?? 0) > 0 };
      } catch (e) {
        if (current! === pi || this.proc !== current!) throw e; // else another Pi has started in its place
      }
    }
  }

  /** The callback `startsAgain` can have another Pi start in place of one that has exited. */
  private listen(pi: PiProcess, host: AdapterHost, startsAgain: (info: ExitInfo) => boolean): void {
    pi.onEvent = (rec) => this.proc === pi && this.onRecord(rec);
    pi.onOversized = (o) => this.proc === pi && this.onOversized(o);
    pi.onBadLine = (line) => host.log(`pi stdout (not JSON): ${line.slice(0, 200)}`);
    pi.onExit = (info) => {
      if (this.proc !== pi) return;
      this.proc = null;
      if (startsAgain(info)) return;
      host.emit({
        type: "exited",
        code: info.code,
        signal: info.signal,
        stderrTail: info.stderr,
        ...(info.spawnError ? { spawnError: info.spawnError } : {}),
        command: this.opts.command,
      });
    };
  }

  /** The core adopted the run Pi reported at start; settle it by probe if Pi never says so. */
  watchRun(): void {
    this.probe(3000);
  }

  private probeVersion(host: AdapterHost): void {
    execFile(
      this.opts.command,
      ["--version"],
      { timeout: 10_000, env: { ...process.env, HERDR_CHAT_HOST: "1" } },
      (err, stdout) => {
        const v = err ? null : (/\d+\.\d+\.\d+[\w.-]*/.exec(stdout)?.[0] ?? null);
        host.emit({ type: "version", version: v });
        if (v && /^(0\.|1\.[0-4]\.)/.test(v))
          host.emit({
            type: "notice",
            level: "warning",
            source: "host",
            text: `Pi ${v} is older than 1.5; the chat needs Pi 1.5 or newer.`,
          });
      },
    );
  }

  /** Asks Pi for its state and its model's thinking levels, and emits both. The requests go out together, so that both answers are about the same model. */
  private async readState(timeoutMs: number): Promise<{ st: Rec; levels: string[] }> {
    const pi = this.require();
    const { renames } = this;
    const [st, available] = (await Promise.all([
      pi.request("get_state", {}, timeoutMs),
      pi.request("get_available_thinking_levels", {}, timeoutMs),
    ])) as [Rec, { levels: string[] }];
    const model = mapModel(st.model);
    if (model) this.emit({ type: "model", model });
    // A model without reasoning has only "off": nothing to choose from.
    const levels = available.levels.join() === "off" ? [] : available.levels;
    this.emit({ type: "thinking_levels", levels });
    if (typeof st.thinkingLevel === "string") this.emit({ type: "thinking", level: st.thinkingLevel });
    this.emit({
      type: "session",
      file: typeof st.sessionFile === "string" ? st.sessionFile : null,
      // A name that came while this waited for both answers is newer than the state.
      ...(renames === this.renames ? { name: typeof st.sessionName === "string" ? st.sessionName : null } : {}),
    });
    this.sessionId = st.sessionId;
    return { st, levels };
  }

  private async refreshState(): Promise<void> {
    if (!this.proc) return;
    try {
      await this.readState(10_000);
    } catch {}
  }

  /**
   * Pi doesn't say when an extension switches its model or its session (`pi.setModel()`, `ctx.switchSession()`).
   * An extension does so in a run or in a command. `prompt` reads the state after a command, and this reads it when a run settles.
   */
  private refreshAfterExtensions(): void {
    void this.inOrder(async () => {
      if (!this.proc) return;
      try {
        await this.readState(10_000);
      } catch (e) {
        // If Pi has exited, the chat's notice of the exit says so.
        if (!this.proc || (e instanceof AgentError && e.agentExited)) return;
        this.emit({
          type: "notice",
          level: "warning",
          source: "host",
          text: `The chat couldn't ask Pi for its model and session after the run: ${e instanceof Error ? e.message : String(e)}. If an extension switched them, the chat still shows the old ones.`,
        });
      }
    });
  }

  /**
   * Close stdin, wait, then kill the process tree. No event follows, nor `exited`. Waits too for a Pi that an earlier call
   * stopped. Returns the ids of the host's messages that Pi took without an event.
   */
  async dispose(): Promise<string[]> {
    const pi = this.proc;
    if (pi) {
      this.proc = null;
      // Its echoes can still be on their way, or it takes a message from its queue before it ends.
      const taken: string[] = [];
      pi.onEvent = (rec: Rec) => {
        if (rec.type !== "message_start" || rec.message?.role !== "user") return;
        const id = this.takeEchoed(echoText(rec.message.content));
        if (id) taken.push(id);
      };
      if (this.probeTimer) clearTimeout(this.probeTimer);
      this.probeTimer = null;
      this.stopped = pi.stop().then(() => taken);
    }
    return this.stopped;
  }

  /** Synchronous last resort (process exit handlers). */
  kill(): void {
    this.proc?.killNow();
  }

  // ---------------------------------------------------------------- events

  private onRecord(rec: PiRecord): void {
    const ev = rec as Rec;
    const t = ev.type;
    if (t !== "extension_ui_request" && t !== "response") {
      this.activity++;
      this.emit({ type: "heartbeat" });
    }
    switch (t) {
      case "response":
        if (ev.command === "parse" && ev.success === false) this.host?.log(`pi parse error: ${ev.error}`);
        return;
      case "agent_start":
        this.emit({ type: "run_started" });
        return;
      case "agent_end":
        this.probe(3000);
        return;
      case "agent_settled":
        if (this.probeTimer) clearTimeout(this.probeTimer);
        this.probeTimer = null;
        this.dropUnechoed();
        this.emit({ type: "run_settled", aborted: ev.aborted === true });
        this.refreshAfterExtensions();
        return;
      case "turn_end":
        this.emit({ type: "turn_end" });
        return;
      case "message_start": {
        const m: Rec = ev.message ?? {};
        if (m.role === "user") {
          // Not one the chat sent: in RPC mode only an extension's sendUserMessage sends one.
          const clientId = this.takeEchoed(echoText(m.content));
          this.emit({
            type: "user_message",
            ...userText(echoText(m.content)),
            images: countImages(m.content),
            imageBlocks: imageBlocks(m.content),
            ...(clientId ? { clientId } : { from: EXTENSION_SENDER }),
          });
        } else if (m.role === "custom" && m.display !== false) {
          this.emit({ type: "custom", customType: String(m.customType ?? "custom"), text: contentText(m.content) });
          this.emit({ type: "run_cause", text: `Started by ${m.customType ?? "an extension"}.` });
        } else if (m.role === "assistant") {
          this.emit({ type: "assistant_start" });
        }
        return;
      }
      case "message_update":
        this.onMessageUpdate(ev.assistantMessageEvent ?? {});
        return;
      case "message_end":
        if (ev.message?.role === "assistant") this.emit(assistantEnd(ev.message));
        return;
      case "tool_execution_start":
        this.emit({
          type: "tool_started",
          callId: String(ev.toolCallId),
          name: str(ev.toolName) ?? "tool",
          args: ev.args,
        });
        return;
      case "tool_execution_update":
        this.emit({
          type: "tool_progress",
          callId: String(ev.toolCallId),
          name: str(ev.toolName) ?? "tool",
          args: ev.args,
          ...(ev.partialResult !== undefined ? { output: resultText(ev.partialResult) } : {}),
        });
        return;
      case "tool_execution_end": {
        const durationMs = num(ev.durationMs);
        this.emit({
          type: "tool_ended",
          callId: String(ev.toolCallId),
          name: str(ev.toolName) ?? "tool",
          args: ev.args,
          isError: ev.isError === true,
          output: resultText(ev.result),
          images: resultImages(ev.result),
          result: ev.result,
          ...(durationMs !== undefined ? { durationMs } : {}),
        });
        return;
      }
      case "queue_update": {
        const steering = (ev.steering ?? []).map(String);
        const followUp = (ev.followUp ?? []).map(String);
        this.queueOurs = true;
        const ids = (kind: "steer" | "followUp", texts: string[]): (string | null)[] => {
          const mine = this.unechoed.filter((u) => u.kind === kind);
          const left = [...mine];
          // From the newest on: Pi may have taken an older one with the same text, whose echo still comes.
          const byText = texts.map(() => null as string | null);
          for (let i = texts.length - 1; i >= 0; i--) {
            const at = left.findLastIndex((u) => isText(u, texts[i]!));
            if (at >= 0) byText[i] = left.splice(at, 1)[0]!.id;
          }
          // With each of ours found, the others are an extension's. Else Pi may have changed a text of ours.
          const others = left.length ? [] : texts.filter((_, i) => !byText[i]);
          for (const text of others) this.extensions.add(text);
          this.queued[kind] = texts.length - others.length;
          if (mine.length !== texts.length) this.queueOurs = false;
          return mine.length === texts.length ? mine.map((u) => u.id) : byText;
        };
        const steeringIds = ids("steer", steering);
        const followUpIds = ids("followUp", followUp);
        this.emit({ type: "queue_changed", steering, followUp, steeringIds, followUpIds });
        return;
      }
      case "compaction_start": {
        const reason = String(ev.reason ?? "manual");
        this.emit({
          type: "compaction",
          phase: "start",
          reason: reason === "overflow" ? "overflow" : reason === "manual" ? "manual" : "auto",
        });
        return;
      }
      case "compaction_end":
        this.emit({
          type: "compaction",
          phase: "end",
          outcome: ev.result ? "done" : ev.aborted ? "aborted" : "failed",
          ...(ev.result
            ? {
                tokensBefore: ev.result.tokensBefore ?? 0,
                tokensAfter: ev.result.estimatedTokensAfter ?? 0,
                summary: summaryText(ev.result.summary),
              }
            : {}),
          ...(ev.errorMessage !== undefined && ev.errorMessage !== null ? { error: String(ev.errorMessage) } : {}),
        });
        return;
      case "auto_retry_start":
        this.emit({
          type: "retry",
          phase: "start",
          attempt: ev.attempt ?? 1,
          maxAttempts: ev.maxAttempts ?? null,
          delayMs: ev.delayMs ?? 0,
          error: String(ev.errorMessage ?? "error"),
        });
        return;
      case "auto_retry_end":
        this.emit({
          type: "retry",
          phase: "end",
          success: !!ev.success,
          attempt: ev.attempt ?? null,
          ...(ev.finalError !== undefined && ev.finalError !== null ? { error: String(ev.finalError) } : {}),
        });
        return;
      case "extension_error": {
        const ext = typeof ev.extensionPath === "string" ? basename(ev.extensionPath) : "an extension";
        this.emit({
          type: "notice",
          level: "error",
          source: "extension_error",
          text: `Extension error in ${ext}${ev.event ? ` (${ev.event})` : ""}: ${ev.error ?? ""}`,
        });
        return;
      }
      case "extension_ui_request":
        this.onUi(ev);
        return;
      case "session_info_changed":
        this.renames++;
        this.emit({ type: "session", name: typeof ev.name === "string" && ev.name ? ev.name : null });
        return;
      case "thinking_level_changed":
        if (typeof ev.level === "string") this.emit({ type: "thinking", level: ev.level });
        return;
    }
  }

  private onMessageUpdate(u: Rec): void {
    const index = num(u.contentIndex) ?? 0;
    switch (u.type) {
      case "text_start":
      case "thinking_start":
        this.emit({ type: "assistant_block_start", index, kind: u.type === "text_start" ? "text" : "thinking" });
        return;
      case "text_delta":
      case "thinking_delta": {
        const kind = u.type === "text_delta" ? "text" : "thinking";
        if (typeof u.delta === "string") this.emit({ type: "assistant_delta", index, kind, delta: u.delta });
        else this.emit({ type: "assistant_block_start", index, kind });
        return;
      }
      case "text_end":
      case "thinking_end":
        this.emit({
          type: "assistant_block_end",
          index,
          kind: u.type === "text_end" ? "text" : "thinking",
          ...(typeof u.content === "string" ? { text: u.content } : {}),
        });
        return;
      case "toolcall_start":
        this.emit({
          type: "tool_call_start",
          index,
          callId: str(u.id) ?? `call-${index}`,
          name: str(u.toolName) ?? "tool",
        });
        return;
      case "toolcall_delta":
        this.emit({ type: "tool_call_delta", index, delta: str(u.delta) ?? "" });
        return;
      case "toolcall_end": {
        const call: Rec = u.toolCall ?? {};
        this.emit({
          type: "tool_call",
          index,
          callId: str(call.id) ?? `call-${index}`,
          name: str(call.name) ?? "tool",
          args: call.arguments,
        });
        return;
      }
    }
  }

  private onUi(ev: Rec): void {
    const id = String(ev.id ?? "");
    switch (ev.method) {
      case "select":
      case "confirm":
      case "input":
      case "editor":
        this.emit({
          type: "ask",
          ask: {
            id,
            kind: ev.method,
            title: String(ev.title ?? ""),
            ...(typeof ev.message === "string" ? { message: ev.message } : {}),
            ...(Array.isArray(ev.options) ? { options: ev.options.map((o: unknown) => String(o)) } : {}),
            ...(typeof ev.placeholder === "string" ? { placeholder: ev.placeholder } : {}),
            ...(typeof ev.prefill === "string" ? { prefill: ev.prefill } : {}),
            ...(typeof ev.timeout === "number" && ev.timeout > 0 ? { timeoutAt: Date.now() + ev.timeout } : {}),
          },
        });
        return;
      case "notify": {
        const level = ev.notifyType === "error" ? "error" : ev.notifyType === "warning" ? "warning" : "info";
        this.emit({ type: "notice", level, source: "notify", text: String(ev.message ?? "") });
        return;
      }
      case "setStatus":
        if (ev.statusKey === SESSION_CHANGE) {
          this.emit({ type: "extension_ui_cleared" });
          return;
        }
        if (ev.statusKey === RUNNING) {
          const { subagents, processes } = JSON.parse(String(ev.statusText));
          this.emit({ type: "running", subagents, processes });
          return;
        }
        this.emit({
          type: "status",
          key: String(ev.statusKey ?? ""),
          text: typeof ev.statusText === "string" && ev.statusText.length ? ev.statusText : null,
        });
        return;
      case "setWidget":
        this.emit({
          type: "widget",
          key: String(ev.widgetKey ?? ""),
          placement: ev.widgetPlacement === "belowEditor" ? "belowEditor" : "aboveEditor",
          lines: Array.isArray(ev.widgetLines) ? ev.widgetLines.slice(0, 200).map(String) : null,
        });
        return;
      case "setTitle":
        this.emit({ type: "title", text: typeof ev.title === "string" && ev.title ? ev.title : null });
        return;
      case "set_editor_text":
        this.emit({ type: "editor_text", text: typeof ev.text === "string" ? ev.text : null });
        return;
      default:
        // An unknown method that may await an answer: cancel it so Pi doesn't hang.
        if (id) this.proc?.write({ type: "extension_ui_response", id, cancelled: true });
    }
  }

  /**
   * Settle fallback: if Pi shows no activity for `delay` ms while the core
   * thinks a run is on, ask get_state and settle when Pi is idle.
   */
  private probe(delay: number): void {
    if (this.probeTimer) clearTimeout(this.probeTimer);
    const rev = this.activity;
    this.probeTimer = setTimeout(async () => {
      this.probeTimer = null;
      const pi = this.proc;
      const host = this.host;
      if (!pi || !host || rev !== this.activity) return;
      if (!host.running && !host.working) return;
      let st: Rec;
      try {
        st = (await pi.request("get_state", {}, 10_000)) as Rec;
      } catch {
        return;
      }
      if (rev !== this.activity) return;
      if (!st.isStreaming && !st.isCompacting && !(st.pendingMessageCount > 0)) {
        host.log("settled by get_state probe");
        host.emit({ type: "run_settled", aborted: false });
        this.refreshAfterExtensions();
      } else {
        this.probe(Math.max(delay, 2000));
      }
    }, delay);
  }

  /** A record over the 8 MiB cap: recover what it was from its head, so the timeline stays consistent. */
  private onOversized(o: Oversized): void {
    this.activity++;
    this.emit({ type: "heartbeat" });
    const type = /^\{"type":"([a-z_]+)"/.exec(o.head)?.[1] ?? null;
    const mb = (o.size / 1048576).toFixed(1);
    this.host?.log(`dropped an oversized Pi record (${type ?? "unknown"}, ${o.size} bytes)`);
    const tool = /^\{"type":"tool_execution_(start|update|end)","toolCallId":"([^"\\]+)","toolName":"([^"\\]+)"/.exec(
      o.head,
    );
    if (tool) {
      const [, phase, callId, name] = tool as unknown as [string, string, string, string];
      this.emit({ type: "tool_started", callId, name });
      if (phase === "end") {
        const durationMs = Number(/"durationMs":(\d+)/.exec(o.head)?.[1]);
        this.emit({
          type: "tool_ended",
          callId,
          name,
          isError: false,
          output: "",
          lostBytes: o.size,
          ...(Number.isFinite(durationMs) ? { durationMs } : {}),
        });
      }
    } else if (type === "message_end" && /^\{"type":"message_end","message":\{"role":"assistant"/.test(o.head)) {
      this.emit({ type: "assistant_end", content: [] });
    } else if (type === "message_start" && /"role":"user"/.test(o.head.slice(0, 64))) {
      // Whose it was is in the part dropped: no sender.
      const clientId = this.takeEchoed();
      this.emit({
        type: "user_message",
        ...(clientId ? { clientId } : {}),
        text: `[message too large to show: ${mb} MiB]`,
        images: 0,
        source: "external",
      });
    }
    this.emit({
      type: "notice",
      level: "warning",
      source: "host",
      text: `Pi sent an update too large to show (${mb} MiB), so part of this turn is missing here.`,
      once: "run",
    });
    if (this.host?.running) this.probe(3000);
  }

  // ---------------------------------------------------------------- commands

  /**
   * The result has `sessionChanged` when the message was an extension's command that put Pi on another session, as
   * `ctx.newSession()` does. Pi doesn't say so in RPC mode, so this asks Pi for its state once the command is done.
   * Then `streaming` says whether Pi is still running in that session, as after an unawaited `sendUserMessage()`.
   */
  async prompt(p: Prompt): Promise<{ disposition: Disposition; sessionChanged?: boolean; streaming?: boolean }> {
    if (!/^\/\S/.test(p.text)) return this.send(p);
    const before = this.sessionId;
    // Pi echoes a message only in the session it was sent to. One that Pi hasn't echoed by now, such as an extension's
    // command that still waits for an answer, would otherwise take the echo of the next message in the new session.
    const unechoed = new Set(this.unechoed);
    const r = await this.send(p);
    if (r.disposition !== "handled") return r;
    let st: Rec;
    try {
      st = (await this.readState(0)).st;
    } catch (e) {
      // If Pi has exited, the chat's notice of the exit says so.
      if (!(e instanceof AgentError && e.agentExited)) {
        const command = p.text.split(/\s/)[0];
        this.emit({
          type: "notice",
          level: "warning",
          source: "host",
          text: `The chat couldn't ask Pi which session it is on after ${command}: ${e instanceof Error ? e.message : String(e)}. If ${command} opened another session, the chat still shows the old one.`,
        });
      }
      return r;
    }
    if (st.sessionId === before) return r;
    this.forgetUnechoed((u) => unechoed.has(u));
    return { ...r, sessionChanged: true, streaming: st.isStreaming === true };
  }

  private async send(p: Prompt): Promise<{ disposition: Disposition }> {
    const pi = this.require();
    const behavior: "steer" | "followUp" | undefined = p.busy
      ? p.mode === "followUp"
        ? "followUp"
        : "steer"
      : undefined;
    const images = p.images.map((i) => ({ type: "image", data: i.data, mimeType: i.mimeType }));
    // Recorded before anything awaits: the echo can come before the reply, and
    // Pi delivers in the order the messages were sent.
    const entry: Unechoed = {
      id: p.id,
      kind: behavior ?? "prompt",
      text: p.text,
      lead: p.lead,
      images: p.images,
    };
    this.unechoed.push(entry);
    const forget = () => {
      const i = this.unechoed.indexOf(entry);
      if (i >= 0) this.unechoed.splice(i, 1);
    };
    // An extension's command can start a run as it ends, and Pi sends that run's events right after its answer.
    // The adapter handles the answer before them, so the echo and the chat don't take the run for this message's.
    const onReply = (d: unknown) => {
      entry.answered = true;
      if ((d as Rec)?.disposition !== "handled") return;
      forget(); // an extension command: no message
      p.onHandled?.();
    };
    const d = (await this.sendOrder
      .then(async () =>
        pi.request(
          "prompt",
          {
            message: await this.asSent(p),
            ...(images.length ? { images } : {}),
            ...(behavior ? { streamingBehavior: behavior } : {}),
          },
          0,
          onReply,
        ),
      )
      .catch((e) => {
        forget();
        throw e;
      })) as Rec;
    const disposition = String(d?.disposition ?? "started");
    if (disposition === "started") this.probe(5000);
    return { disposition };
  }

  /** The host will see no echo of these messages. One that Pi hasn't answered yet gets its end from the answer. */
  private forgetUnechoed(gone: (u: Unechoed) => boolean): void {
    const ids = this.unechoed.filter((u) => gone(u) && u.answered).map((u) => u.id);
    this.unechoed = this.unechoed.filter((u) => !gone(u));
    if (ids.length) this.emit({ type: "messages_dropped", ids });
  }

  /**
   * Pi has settled. A message's echo comes inside its run, so Pi won't echo one that it has answered, unless the message
   * still waits in Pi's queue. One without an answer belongs to a later run.
   */
  private dropUnechoed(): void {
    const answered = this.unechoed.filter((u) => u.answered);
    const waiting = (["steer", "followUp"] as const).flatMap((kind) => {
      const mine = answered.filter((u) => u.kind === kind);
      return mine.slice(Math.max(0, mine.length - this.queued[kind])); // Pi delivers its oldest first
    });
    this.forgetUnechoed((u) => !!u.answered && !waiting.includes(u));
  }

  /**
   * The host's message a user echo is: the oldest one with the echo's text. Pi can change a text (a template, an
   * extension), so if none has it, the echo is the next one in Pi's delivery order, unless it is an extension's message.
   */
  private takeEchoed(text?: string): string | undefined {
    const of = (kind: Unechoed["kind"]) => this.unechoed.filter((u) => u.kind === kind);
    const inOrder = [...of("prompt").filter((u) => u.answered), ...of("steer"), ...of("followUp")];
    const exact = inOrder.find((u) => text !== undefined && isText(u, text));
    if (!exact && text !== undefined && this.extensions.delete(text)) return undefined;
    const next = exact ?? inOrder[0];
    if (!next) return undefined;
    this.unechoed.splice(this.unechoed.indexOf(next), 1);
    return next.id;
  }

  /**
   * Drops queued messages and returns them (for the composer). Called before `abort`. Returns null if Pi does not answer
   * in time. Then Pi still has its queue, and `late` gets the messages if Pi answers after all.
   */
  async clearQueue(late: (gone: Gone[]) => void): Promise<Gone[] | null> {
    const pi = this.proc;
    if (!pi) return [];
    let timer: NodeJS.Timeout | undefined;
    const emptied = this.emptyQueue(pi, 0).then((back) => back.map(({ text, u }) => ({ text, id: u?.id ?? null })));
    const timeout = new Promise<null>((r) => {
      timer = setTimeout(r, CLEAR_QUEUE_MS, null);
    });
    try {
      const gone = await Promise.race([emptied, timeout]);
      if (!gone) emptied.then(late, () => {}); // if Pi ends instead, the chat returns what the queue had
      return gone;
    } catch {
      return [];
    } finally {
      clearTimeout(timer);
    }
  }

  /**
   * The host can take this queued message (its id, from `prompt`) back now.
   * Pi's RPC has no per-message removal: clear its queue and re-add the rest.
   * Their order holds only while the whole queue is ours (we have their images too).
   */
  canRemoveQueued(id: string): boolean {
    return this.queueOurs && this.unechoed.some((u) => u.id === id && u.kind === "steer");
  }

  /** Takes the queued message back. Resolves false when Pi already took it. It emits the new `queue_changed`. */
  removeQueued(id: string): Promise<boolean> {
    const run = this.queueOp.then(() => this.clearAndReadd(id));
    this.queueOp = run.catch(() => {});
    return run;
  }

  private async clearAndReadd(id: string): Promise<boolean> {
    const pi = this.require();
    const back = await this.emptyQueue(pi);
    const found = back.some(({ u }) => u?.id === id);
    for (const { kind, text, u } of back) {
      if (u?.id === id) continue;
      try {
        // An extension's, which goes back as the text that Pi returned.
        if (!u) await pi.request("prompt", { message: text, streamingBehavior: kind }, 0);
        else {
          const { id, text, lead, images } = u;
          // `busy` also if the run has ended: the first one then starts a run, and Pi queues the others.
          await this.prompt({ id, text, ...(lead ? { lead } : {}), images, mode: kind, busy: true });
        }
      } catch (e) {
        // The chat ends all of Pi's messages as Pi exits.
        if (this.proc !== pi || (e instanceof AgentError && e.agentExited)) throw e;
        // The others still go back, and the message that was asked for is out of the queue.
        if (u) this.emit({ type: "messages_dropped", ids: [u.id] });
        const why = e instanceof Error ? e.message : String(e);
        this.emit({
          type: "notice",
          level: "error",
          source: "host",
          text: `Pi didn't take a queued message back: ${why}\n${parseHcEnvelope(u?.text ?? text).text}`,
        });
      }
    }
    return found;
  }

  /**
   * Empties Pi's queue, and returns what was in it, each with the host's message that it is. Those leave `unechoed`, so
   * that `prompt` puts each one that goes back at the end, in the order of Pi's new queue.
   */
  private async emptyQueue(pi: PiProcess, timeoutMs = CLEAR_QUEUE_MS) {
    let back: { kind: "steer" | "followUp"; text: string; u?: Unechoed }[] = [];
    // As the answer comes, and not once it is awaited: Pi's answer to a newer message can be right behind it.
    const onReply = (q: unknown) => {
      const { steering, followUp } = (q ?? {}) as Rec;
      const lane = (kind: "steer" | "followUp", texts: string[]) => {
        const mine = this.givenBack(kind, texts);
        return texts.map((text, i) => ({ kind, text, u: mine[i] }));
      };
      back = [...lane("steer", (steering ?? []).map(String)), ...lane("followUp", (followUp ?? []).map(String))];
      this.unechoed = this.unechoed.filter((u) => !back.some((b) => b.u === u));
    };
    await pi.request("clear_queue", {}, timeoutMs, onReply);
    return back;
  }

  /**
   * Which of the host's messages Pi's answer to `clear_queue` has, for each of its `texts`. Not by their number alone: Pi
   * may have taken an older one meanwhile, whose echo still comes, and the host may have sent a newer one, which Pi got
   * after it had emptied its queue. Pi has not answered such a newer one yet.
   */
  private givenBack(kind: "steer" | "followUp", texts: string[]): (Unechoed | undefined)[] {
    const left = this.unechoed.filter((u) => u.kind === kind);
    const found = texts.map(() => undefined as Unechoed | undefined);
    const match = (is: (u: Unechoed, text: string) => boolean) => {
      for (let i = texts.length - 1; i >= 0; i--) {
        if (found[i]) continue;
        const at = left.findLastIndex((u) => is(u, texts[i]!));
        if (at >= 0) found[i] = left.splice(at, 1)[0];
      }
    };
    match((u, text) => !!u.answered && isText(u, text));
    match(isText);
    // Pi can change a text (a template, an extension).
    match((u, text) => !!u.answered && !this.extensions.has(text));
    return found;
  }

  /** Stops the run. Fire and forget: `run_settled` follows. */
  abort(): void {
    const pi = this.proc;
    if (!pi) return;
    pi.request("abort", {}, 0)
      .then(() => this.probe(300))
      .catch(() => {});
    this.probe(5000);
  }

  answer(askId: string, a: AskAnswer): void {
    this.proc?.write({ type: "extension_ui_response", id: askId, ...a });
  }

  /** The normalized events that rebuild the current session's timeline. */
  async history(): Promise<NormalizedEvent[]> {
    const pi = this.require();
    try {
      const { entries, leafId } = (await pi.request("get_entries", {}, 30_000)) as Rec;
      return historyEvents(branchMessages(entries, leafId));
    } catch (e) {
      if (!(e instanceof AgentError) || e.agentExited) throw e;
      // The entries of a very long session can be too large for one reply (MAX_REPLY_BYTES). What the model still sees is smaller.
      const { messages } = (await pi.request("get_messages", {}, 30_000)) as Rec;
      const text = `The turns from before a compaction may be missing here: ${e.message}`;
      return [
        { type: "notice", level: "warning", source: "host", text, ts: num(messages[0]?.timestamp) ?? Date.now() },
        ...historyEvents(messages),
      ];
    }
  }

  get sessions(): SessionSource {
    return sessionSource(this.opts.cwd, this.opts.args);
  }

  listModels() {
    return this.modelsWithFavorites();
  }

  setFavorite(change: Favorite) {
    return this.modelsWithFavorites(change);
  }

  private async modelsWithFavorites(change?: Favorite): Promise<AgentModel[]> {
    const d = (await this.require().request("get_available_models", {}, 30_000)) as Rec;
    const list = Array.isArray(d?.models) ? d.models : [];
    const models: AgentModel[] = list.map((m: Rec) => ({
      provider: String(m.provider),
      id: String(m.id),
      name: String(m.name ?? m.id),
      reasoning: m.reasoning === true,
      enabled: false,
    }));
    try {
      const path = modelSettings(this.opts.cwd, this.opts.args);
      const patterns = change ? await saveFavorite(path, models, change) : settingsForEdit(path).enabledModels;
      for (const { matches } of scopeMatches(models, patterns)) for (const m of matches) m.enabled = true;
    } catch (e) {
      // A broken settings file must not prevent picking a model, but never overwrite it.
      if (change) throw e;
    }
    return models;
  }

  /** Read at start and on a session change. */
  async commands(): Promise<AgentCommand[]> {
    const d = (await this.require().request("get_commands", {}, 15_000)) as Rec;
    const list: Rec[] = (Array.isArray(d?.commands) ? d.commands : []).filter(
      (c: Rec) => c && typeof c === "object" && typeof c.name === "string",
    );
    return list.map((c: Rec) => ({
      name: c.name,
      description: typeof c.description === "string" ? c.description : "",
      source: c.source === "prompt" || c.source === "skill" ? c.source : "extension",
    }));
  }

  /**
   * A message as Pi gets it: Pi expands only its first `/skill:`, so one with
   * more skills carries the others' blocks after it (skill.ts). Throws when a
   * skill's file can't be found or read: nothing goes without it.
   */
  private async asSent(p: Prompt): Promise<string> {
    const lead = p.lead;
    if (!lead) return p.text;
    const [first, ...more] = lead.skills;
    const blocks = more.length
      ? await Promise.all(more.map(async (s) => piSkillBlock(s.name, await this.skillFiles.path(s.command))))
      : [];
    return expandSkills(first!, blocks, lead.rest);
  }

  async usage(): Promise<UsageInfo> {
    const s = (await this.require().request("get_session_stats", {}, 15_000)) as Rec;
    const cu: Rec = s?.contextUsage ?? {};
    return {
      contextTokens: typeof cu.tokens === "number" ? cu.tokens : null,
      contextWindow: typeof cu.contextWindow === "number" ? cu.contextWindow : null,
      percent: typeof cu.percent === "number" ? cu.percent : null,
      cost: typeof s?.cost === "number" ? s.cost : null,
    };
  }

  private inOrder(change: () => Promise<void>): Promise<void> {
    const run = this.changes.then(change);
    this.changes = run.catch(() => {});
    return run;
  }

  setModel(provider: string, id: string): Promise<void> {
    return this.inOrder(async () => {
      const m = (await this.require().request("set_model", { provider, modelId: id }, 30_000)) as Rec;
      const model = mapModel(m);
      if (model) this.emit({ type: "model", model });
      await this.refreshState();
    });
  }

  /** Rejects a level that the model lacks: Pi would use another one without saying so. */
  setThinking(level: string): Promise<void> {
    return this.inOrder(async () => {
      const { levels } = await this.readState(15_000);
      if (!levels.length) throw new Error("Pi has no thinking levels for this model");
      if (!levels.includes(level))
        throw new Error(`Pi has no thinking level "${level}" for this model, only ${levels.join(", ")}`);
      await this.require().request("set_thinking_level", { level }, 15_000);
      this.emit({ type: "thinking", level });
      await this.refreshState();
    });
  }

  /** Resolves when compaction is done; rejects when it fails. */
  async compact(instructions?: string): Promise<void> {
    await this.require().request("compact", instructions ? { customInstructions: instructions } : {}, 0);
  }

  async setName(name: string): Promise<void> {
    await this.require().request("set_session_name", { name }, 15_000);
    this.emit({ type: "session", name: name || null });
  }
}
