// One chat: supervises Pi through its adapter (providers/pi/adapter.ts), turns
// normalized events into ChatState + Items, runs ops.

import { randomUUID } from "node:crypto";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Span } from "./ansi.ts";
import { stripAnsi, toSpanLines, toSpans } from "./ansi.ts";
import type { Attachments, Uploaded } from "./attachments.ts";
import { loadImages, readPiece } from "./clipboard.ts";
import type { Command } from "./commands.ts";
import { BUILTINS, mergeCommands, parseBuiltin } from "./commands.ts";
import type { ForComposer } from "./editortext.ts";
import { EditorTexts } from "./editortext.ts";
import { FileIndex } from "./files.ts";
import type { GitState } from "./git.ts";
import { GitWatch } from "./git.ts";
import { PIECE_BYTES } from "./imagelimits.ts";
import type { Kept, KeptMessage } from "./kept.ts";
import { type End, type Messages, UNKNOWN } from "./messages.ts";
import type { PiAdapter } from "./providers/pi/adapter.ts";
import type {
  AdapterHost,
  AgentModel,
  AgentPart,
  Ask,
  AskAnswer,
  EventOf,
  Handed,
  ModelInfo,
  NormalizedEvent,
} from "./providers/types.ts";
import { AgentError } from "./providers/types.ts";
import { answerMessage, OTHER, type Question, withoutTimeout } from "./questions.ts";
import type { LockInfo, Runs } from "./registry.ts";
import { releaseLock, takeLock } from "./registry.ts";
import {
  hasEnvelope,
  hcEnvelope,
  MAX_RUNS_WITHOUT_PERSON,
  parseHcEnvelope,
  pluginRef,
  type Sender,
  sessionRef,
} from "./sender.ts";
import type { SessionList } from "./sessions.ts";
import { SessionCatalog } from "./sessions.ts";
import type { SkillLead, SkillRef } from "./skill.ts";
import { splitSkills, typedText } from "./skill.ts";
import type { AgentParts, Variables } from "./startscript.ts";
import type { ImageBlock, Item, NoticeItem, UserSource, WireItem } from "./timeline.ts";
import { Timeline, toWire } from "./timeline.ts";
import { agentPath, WorkDir } from "./workdir.ts";

export const MAX_SNAPSHOT_ITEMS = 200;
/** For the items of a snapshot or of a `history` page: a record holds at most 8 MiB. */
const MAX_PAGE_BYTES = 6 * 1024 * 1024;

const HISTORY_ITEMS = 100;
const MAX_HISTORY_ITEMS = 500;

type Page = { items: WireItem[]; hasOlder: boolean };
const SEND_REPLY_WAIT_MS = 1500;
const STARTUP_DIALOG_HINT_MS = 10_000;
const STARTUP_TIMEOUT_MS = 45_000;
const COMMAND_HINT_MS = 10_000;
// The chat shows this many of the last lines that an exited Pi printed. They have to reach back to Node's
// message, which Node prints above its stack (19 lines above the end at most, with Node 24).
const LAST_LINES = 25;
export type Phase = "starting" | "idle" | "working" | "compacting" | "conflict" | "exited" | "error";
/** Another live process holds the session's lock. Its `chat` and `terminal` come from the lock: a process outside any chat has no `chat`. */
export type Conflict = { chat: string | null; terminal: string | null; pid: number };
const conflictWith = (l: LockInfo | null): Conflict | null =>
  l && { chat: l.chat ?? null, terminal: l.terminal ?? null, pid: l.pid };
export type Dialog = {
  id: string;
  method: "select" | "confirm" | "input" | "editor";
  title: string;
  message?: string;
  options?: { id: string; text: string }[];
  placeholder?: string;
  prefill?: string;
  timeoutAt?: number;
};
export type ChatState = {
  phase: Phase;
  error: string | null;
  cwd: string;
  sessionFile: string | null;
  sessionName: string | null;
  agentVersion: string | null;
  model: ModelInfo | null;
  thinking: string | null;
  /** The model's thinking levels, lowest first; [] = it has none, or the agent hasn't answered yet. */
  thinkingLevels: string[];
  usage: {
    contextTokens: number | null;
    contextWindow: number | null;
    percent: number | null;
    cost: number | null;
  } | null;
  queue: Queue;
  dialog: Dialog | null;
  dialogsPending: number;
  statuses: { key: string; spans: Span[] }[];
  widgets: { key: string; placement: "aboveEditor" | "belowEditor"; lines: Span[][] }[];
  title: string | null;
  commands: Command[];
  conflict: Conflict | null;
  /** The branch of the folder (git.ts); null outside a repo. */
  git: GitState | null;
  /**
   * The agent is starting on a session whose history isn't in the timeline yet. A client
   * that already shows the conversation (a restarted host) keeps it until this clears.
   */
  historyPending: boolean;
  /** So many runs went by without a message of the person that the chat takes none of other sessions until they write. */
  refusesSessions: boolean;
};
/** The state as one client gets it, with what its own composer has to take (editortext.ts). */
export type ClientState = ChatState & ForComposer;

const oneLine = (s: string | null | undefined) => (s ?? "").replace(/[\s\u0000-\u001f\u007f-\u009f]+/g, " ").trim();
/** A chat's title: its name, else the start of its first message. */
export function titleOf(name: string | null, firstMessage: string): string {
  const text = oneLine(firstMessage);
  return oneLine(name) || (text.length > 60 ? `${text.slice(0, 59)}…` : text) || "Pi";
}

const URGENT = new Set<keyof ChatState>(["phase", "dialog", "dialogsPending", "queue", "error", "conflict"]);

/**
 * The two lanes above the composer. Steering is the agent's queue; the
 * follow-ups are the agent's (rare) then the ones the host holds until the run
 * settles. The arrays are aligned with the texts and present when a lane has
 * something: `…Ids` the host's message id (null = not the host's: it can't be
 * removed, moved or edited), `…Removable` whether the host can take it back
 * now, `…From` who sent it (null = the user;
 * present only when some entry has a sender), `…Plugins` the ID of the plugin
 * that sent it (present only when one did), `…Images` how many images it has
 * (present only when some entry has one).
 */
export type Queue = {
  steering: string[];
  followUp: string[];
  steeringIds?: (string | null)[];
  followUpIds?: (string | null)[];
  steeringRemovable?: boolean[];
  followUpRemovable?: boolean[];
  steeringFrom?: (string | null)[];
  followUpFrom?: (string | null)[];
  steeringPlugins?: (string | null)[];
  followUpPlugins?: (string | null)[];
  steeringImages?: number[];
  followUpImages?: number[];
};

export type Patch = { state: Partial<ChatState>; upsert: WireItem[]; remove: string[] };
export type Sink = {
  patch(p: Patch): void;
  snapshot(): void;
  toast(level: "info" | "warning" | "error", text: string): void;
  bye(reason: string): void;
};

export type ChatOptions = {
  chat: string;
  cwd: string;
  session: string | null;
  adapter: PiAdapter;
  /** Where images from tool results and user messages are saved (<stateDir>/images/<chat>). */
  imageDir?: string | null;
  /** The composer's pasted and dropped images (<stateDir>/attachments/<chat>). The folder outlives this host, so the chat's next host still has them. */
  attachments: Attachments;
  messages: Messages;
  /** What the chat's last host left, and what this one keeps for the next (kept.ts). */
  kept: Kept;
  /** The session was closed since the chat's last host. The messages of other sessions and plugins ended with that. */
  reopened?: boolean;
  log: (msg: string) => void;
  onSessionFile?: (file: string | null) => void;
  onVersion?: (v: string | null) => void;
  /** The person sent a message. The host may hold it, and send it to the agent later. */
  onOwnMessage?: () => void;
  /** How many runs there were in a row without a message of the person, by the chat's last host. */
  runsWithoutPerson?: number;
  onRunsWithoutPerson?: (n: number) => void;
  /** What the runs had come to with the chat's last host. */
  runs?: Runs;
  /** After each change. */
  onRuns?: (runs: Runs) => void;
  /** The questions that the chat's last host left, for the same session. */
  questions?: Question[];
  /** The questions for the chat's next host, after each change, with the answers that Pi hasn't got yet. */
  onQuestions?: (questions: Question[]) => void;
  /** What `needs()` says may have changed. */
  onNeeds?: () => void;
  onShutdown?: () => void;
  /** Runs the person's script `start` before each start of the agent, and returns the variables that it sets. The signal ends the script. */
  runStartScript?: (signal: AbortSignal) => Promise<Variables>;
  /** Gets what plugins bring for the agent, before each start of it. */
  getAgentParts?: (signal: AbortSignal) => Promise<AgentParts>;
};

/**
 * Where a message came from. It stays with the message until the agent echoes it, also if the message waits, moves to
 * the other lane or goes back. `own`: it is the person's. `view`: the chat view that sent it, which gets the text back.
 * `message`: the ID that its client gave it. `answers`: it has the answers to the questions in `asked`. `kept`: its ID in
 * `opts.kept`, once the host has it there.
 */
type Origin = Sender & { own?: boolean; view?: string; message?: string; answers?: boolean; kept?: string };
const originOf = ({ own, from, fromSession, fromPlugin, view, message, answers, kept }: Origin): Origin => ({
  ...(own ? { own } : {}),
  ...(answers ? { answers } : {}),
  ...(from ? { from } : {}),
  ...(fromSession ? { fromSession } : {}),
  ...(fromPlugin ? { fromPlugin } : {}),
  view,
  message,
  ...(kept ? { kept } : {}),
});
/**
 * A message the host sent that its echo hasn't confirmed yet. `item`: its user
 * item, shown at send time (a queued one shows in the queue until delivered).
 * `text` and `images` (paths) are what was sent, for taking a queued one back.
 */
type Sent = Origin & { source: UserSource; item?: string; text: string; images: string[] };
/** A follow-up the host holds until the run settles. */
type Held = Origin & { id: string; text: string; images: string[] };
/** A message that the agent didn't take. `view`: null if it is no view's. */
type Unsent = Sender & {
  text: string;
  images?: string[];
  view?: string | null;
  message?: string;
  answers?: boolean;
  kept?: string;
};
type SendArgs = Origin & { text?: string; images?: string[]; mode?: string; source?: UserSource };
type SendOptions = { onRejected?: () => void };
const NO_QUEUE: EventOf<"queue_changed"> = {
  type: "queue_changed",
  steering: [],
  followUp: [],
  steeringIds: [],
  followUpIds: [],
};

/** The requests that a chat view sends by itself: they don't show that the person is at that view. */
const AUTOMATIC = new Set(["ack_editor_text"]);

type Rec = Record<string, any>;

function errText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/** The file that a tool item wrote or edited, as the agent named it: only a call that succeeded. */
function writtenPath(it: Item | undefined): string | null {
  if (it?.kind !== "tool" || it.status !== "done") return null;
  return it.detail.type === "edit" || it.detail.type === "write" ? it.detail.path || null : null;
}

/** The file that a tool item read, wrote or edited, as the agent named it: only a call that succeeded. */
function touchedPath(it: Item): string | null {
  return it.kind === "tool" && it.status === "done" && it.detail.type === "read"
    ? it.detail.path || null
    : writtenPath(it);
}

export class Chat {
  opts: ChatOptions;
  adapter: PiAdapter;
  state: ChatState;
  timeline: Timeline;
  sinks: Sink[] = [];

  private editorTexts: EditorTexts;
  /** The messages of other sessions and plugins that the chat's last host still had. They wait for the first agent. */
  private fromLastHost: Held[] = [];
  private editorTextsChanged = false;
  private dirtyState = new Set<keyof ChatState>();
  private flushTimer: NodeJS.Timeout | null = null;
  private urgentQueued = false;

  private dialogs: Dialog[] = [];
  private dialogOptions = new Map<string, string[]>(); // dialog id -> a select's options as the extension gave them, with their ANSI
  private dialogRun = new Map<string, number>(); // dialog id -> the run it opened in
  private dialogTimers = new Map<string, NodeJS.Timeout>();
  /**
   * The questions of a run whose program has ended, with Pi or with the last host. They stay until Pi takes their answers
   * or another message of the person, or until a stop or another session. Until then, the messages of that run have not
   * ended, and those of other sessions wait.
   */
  private asked: Question[];
  /** The answers are on their way, and not in `unconfirmed` yet: Pi may have to start first. */
  private sendingAnswers = false;

  private runActive = false;
  private runAborted = false;
  private expectRun = 0;
  private autonomousNotice: string | null = null;
  private autonomousCause: string | null = null;
  private activity = 0;
  private runsWithoutPerson: number;
  private runs: Runs;
  /** By the host's message id (the adapter puts it on the echo as `clientId`). */
  private unconfirmed = new Map<string, Sent>();
  /** The agent's last queue (`queue_changed`). */
  private agentQueue: EventOf<"queue_changed"> = NO_QUEUE;
  /** Follow-ups the host holds: the next goes as a prompt when the run settles, one per run. */
  private held: Held[] = [];
  private heldSending = false;
  /** What the session's extensions run. */
  private running = { subagents: 0, processes: 0 };
  /** The requests that the host has not answered yet, but for `needs`. */
  private requests = 0;
  /** The host is about to end: what Pi hasn't taken stays for the chat's next host. */
  private ending = false;
  private retryNotice: string | null = null;
  private compactionNotice: string | null = null;
  /**
   * The compact requests that the agent hasn't answered, oldest first. A request's `ended` is set when the agent reports
   * the end of its compaction. That report already shows how the compaction ended, so the request's error is not shown again.
   */
  private compactRequests: { ended: boolean }[] = [];
  private onceRun = new Map<string, number>(); // notice key -> the run it was shown in
  private runSeq = 0;
  private lastRunError: string | null = null;
  private ready: Promise<void> = Promise.resolve();
  /** Resolves `ready`; null once it has. */
  private readyResolve: (() => void) | null = null;
  /** What the script `start` has set for the agent that starts now, and what plugins bring for it. The time limits for the agent's start begin only once this resolves. */
  private before: Promise<[Variables, AgentPart[]]> = Promise.resolve([{}, []]);
  private beforeStart: AbortController | null = null;
  private startupTimers: NodeJS.Timeout[] = [];
  private commandHint: NodeJS.Timeout | null = null;
  private statsBusy = false;
  private statsAgain = false;
  private lockedFile: string | null = null;
  private files: FileIndex;
  private git: GitWatch;
  private workDir: WorkDir;
  private catalog: SessionCatalog;
  /** Goes up each time the host starts or stops the agent. An event or a wait that began with a lower number is out of date. */
  private generation = 0;

  constructor(opts: ChatOptions) {
    this.opts = opts;
    this.adapter = opts.adapter;
    this.runsWithoutPerson = opts.runsWithoutPerson ?? 0;
    this.runs = opts.runs ?? { finished: 0, failed: 0, questions: 0, active: false };
    this.asked = (opts.questions ?? []).map(withoutTimeout);
    this.editorTexts = new EditorTexts(opts.kept.returned);
    this.timeline = this.newTimeline();
    this.files = new FileIndex(opts.cwd);
    this.catalog = new SessionCatalog(opts.adapter.sessions, opts.cwd, () => this.state.sessionFile);
    this.state = {
      phase: "starting",
      error: null,
      cwd: opts.cwd,
      sessionFile: opts.session,
      sessionName: null,
      agentVersion: null,
      model: null,
      thinking: null,
      thinkingLevels: [],
      usage: null,
      queue: { steering: [], followUp: [] },
      dialog: null,
      dialogsPending: 0,
      statuses: [],
      widgets: [],
      title: null,
      commands: [],
      // Until start() knows the session: a client may connect before it runs (main.ts listens first).
      conflict: null,
      git: null,
      historyPending: true,
      refusesSessions: this.runsWithoutPerson >= MAX_RUNS_WITHOUT_PERSON,
    };
    this.state.commands = this.menu();
    this.reopen(); // the last host may have ended before Pi took the answers
    this.syncDialogs();
    this.takeOver();
    this.git = new GitWatch(
      opts.cwd,
      (git) => {
        if (!git) this.workDir.check(); // a worktree removed while the chat is idle
        this.set({ git });
      },
      opts.log,
    );
    this.workDir = new WorkDir(opts.cwd, (dir) => {
      opts.log(`following the repo ${dir}`);
      this.git.setCwd(dir);
    });
  }

  /** The agent's own commands, from the last `commands()`. */
  private agentCommands: unknown = [];
  /** Resolves once the last `commands()` has answered. */
  private commandsRead: Promise<void> = Promise.resolve();

  /** The slash menu: the built-ins, then the agent's commands. */
  private menu(): Command[] {
    return mergeCommands(BUILTINS, this.agentCommands);
  }

  private newTimeline(): Timeline {
    const dir = this.opts.imageDir;
    if (!dir) return new Timeline(this.opts.cwd);
    const EXT: Record<string, string> = {
      "image/png": "png",
      "image/jpeg": "jpg",
      "image/jpg": "jpg",
      "image/gif": "gif",
      "image/webp": "webp",
    };
    return new Timeline(this.opts.cwd, ({ itemId, n, bytes, mimeType }) => {
      const ext = EXT[mimeType.toLowerCase()];
      if (!ext) return null;
      try {
        mkdirSync(dir, { recursive: true, mode: 0o700 });
        const path = join(dir, `${itemId}-${n}.${ext}`);
        writeFileSync(path, bytes, { mode: 0o600 });
        return path;
      } catch (e) {
        this.opts.log(`could not save an image: ${errText(e)}`);
        return null;
      }
    });
  }

  // ---------------------------------------------------------------- publishing

  private set(patch: Partial<ChatState>): void {
    for (const k of Object.keys(patch) as (keyof ChatState)[]) {
      const v = patch[k];
      if (JSON.stringify(this.state[k]) === JSON.stringify(v)) continue;
      (this.state as Record<string, unknown>)[k] = v;
      this.dirtyState.add(k);
      if (URGENT.has(k)) this.urgent();
    }
    this.schedule();
  }

  /** Changes what goes back to the composers, with the texts of the messages `from`. Each client gets its own (`forComposer`) with the next patch. */
  private changeEditorTexts(change: (t: EditorTexts) => void, from: Unsent[] = []): void {
    change(this.editorTexts);
    this.opts.kept.change({ returned: this.editorTexts.own, drop: from.map((m) => m.kept) });
    this.editorTextsChanged = true;
    this.urgent();
  }

  forComposer(view: string): ForComposer {
    return this.editorTexts.for(view);
  }

  viewConnected(view: string): void {
    this.changeEditorTexts((t) => t.connected(view));
  }

  viewDisconnected(view: string): void {
    this.changeEditorTexts((t) => t.disconnected(view));
  }

  /** Something in the timeline changed: flush within 50 ms. */
  schedule(): void {
    if (this.flushTimer || this.urgentQueued) return;
    this.flushTimer = setTimeout(() => this.flush(), 50);
  }

  private urgent(): void {
    if (this.urgentQueued) return;
    this.urgentQueued = true;
    setImmediate(() => this.flush());
  }

  flush(): void {
    if (this.flushTimer) clearTimeout(this.flushTimer);
    this.flushTimer = null;
    this.urgentQueued = false;
    if (!this.dirtyState.size && !this.timeline.dirty.size && !this.timeline.removed.size && !this.editorTextsChanged)
      return;
    this.editorTextsChanged = false;
    const state: Partial<ChatState> = {};
    for (const k of this.dirtyState) (state as Record<string, unknown>)[k] = this.state[k];
    this.dirtyState.clear();
    const upsert: Item[] = [];
    for (const it of this.timeline.items) if (this.timeline.dirty.has(it.id)) upsert.push(it);
    const remove = [...this.timeline.removed];
    this.timeline.dirty.clear();
    this.timeline.removed.clear();
    const p = { state, upsert: upsert.map(toWire), remove };
    for (const s of this.sinks) s.patch(p);
  }

  snapshotData(): { state: ChatState } & Page {
    const last = this.timeline.items.length - 1;
    return {
      state: structuredClone(this.state),
      ...this.page(last, MAX_SNAPSHOT_ITEMS),
    };
  }

  /** The item at `at` of the timeline and the ones before it, `limit` in all, as long as they fit in one record. */
  private page(at: number, limit: number): Page {
    const all = this.timeline.items;
    const items: WireItem[] = [];
    let bytes = 0;
    let start = at + 1;
    while (start > 0 && items.length < limit) {
      const it = toWire(all[start - 1]!);
      bytes += Buffer.byteLength(JSON.stringify(it));
      if (items.length && bytes > MAX_PAGE_BYTES) break;
      items.unshift(it);
      start--;
    }
    return { items, hasOlder: start > 0 };
  }

  /**
   * Replace the whole timeline (another session, a restart). `state`: changes that go out in
   * the same snapshot (the end of historyPending must not arrive before the history).
   */
  private replaceTimeline(t: Timeline, state: Partial<ChatState> = {}): void {
    this.flush();
    const old = this.timeline;
    this.timeline = t;
    Object.assign(this.state, state);
    t.dirty.clear();
    this.dirtyState.clear();
    for (const s of this.sinks) s.snapshot();
    this.removeImages(old, t);
    if (t !== old) void this.workDir.followLast(t.items.flatMap((it) => writtenPath(it) ?? []));
  }

  /** Removes the image files of a timeline that is gone, except those that `now` still refers to. */
  private removeImages(old: Timeline, now?: Timeline): void {
    const files = (it: Item) =>
      (it.kind === "tool" || it.kind === "user" ? (it.imageFiles ?? []) : []).map((f) => f.path);
    const keep = new Set(now?.items.flatMap(files));
    for (const p of old.items.flatMap(files)) if (!keep.has(p)) rmSync(p, { force: true });
  }

  private toast(level: "info" | "warning" | "error", text: string): void {
    for (const s of this.sinks) s.toast(level, text);
  }

  notice(level: NoticeItem["level"], text: string, source: NoticeItem["source"] = "host"): string {
    const n = this.timeline.addNotice(level, source, text);
    if (level === "error") this.urgent();
    this.schedule();
    return n.id;
  }

  // ---------------------------------------------------------------- agent lifecycle

  /** The adapter's view of this chat, bound to one start: events from an older process are dropped. */
  private hostFor(gen: number): AdapterHost {
    const chat = this;
    return {
      emit: (ev) => {
        if (gen === chat.generation) chat.onEvent(ev);
      },
      log: (msg) => chat.opts.log(msg),
      get running() {
        return chat.runActive;
      },
      get working() {
        return chat.state.phase === "working";
      },
    };
  }

  /**
   * Starts the agent on `sessionFile`, unless the chat can't have that session (`refuse`).
   * The new agent starts only once the last one is gone, because two would write the same session.
   */
  start(sessionFile: string | null = this.state.sessionFile): void {
    const stopped = this.stopAgent();
    const gen = ++this.generation; // once more, so that stopAgent() doesn't let go of the lock
    this.git.refresh();
    // A request that still waits for an agent that never got ready waits for this one instead.
    if (!this.readyResolve) {
      this.ready = new Promise(
        (r) =>
          (this.readyResolve = () => {
            this.readyResolve = null;
            r();
          }),
      );
    }
    const refusal = this.setLock(sessionFile, stopped); // before the agent opens the session: another chat may start on it right now
    if (refusal) {
      this.refuse(sessionFile!, refusal);
      return;
    }
    this.held.push(...this.fromLastHost.splice(0)); // after stopAgent(), which drops what other sessions sent
    this.publishQueue();
    this.set({ phase: "starting", error: null, sessionFile, conflict: null, historyPending: sessionFile !== null });
    const { signal } = (this.beforeStart = new AbortController());
    this.before = stopped.then(() => Promise.all([this.runStartScript(gen, signal), this.getAgentParts(gen, signal)]));
    void this.boot(gen, sessionFile);
  }

  /** Never throws: without the variables, the agent starts all the same. */
  private async runStartScript(gen: number, signal: AbortSignal): Promise<Variables> {
    if (gen !== this.generation || !this.opts.runStartScript) return {};
    try {
      return await this.opts.runStartScript(signal);
    } catch (e) {
      if (gen === this.generation)
        this.notice("warning", `Pi starts without the variables of your script \`start\`: ${errText(e)}`);
      return {};
    }
  }

  /** Never throws either. */
  private async getAgentParts(gen: number, signal: AbortSignal): Promise<AgentPart[]> {
    if (gen !== this.generation || !this.opts.getAgentParts) return [];
    let got: AgentParts;
    try {
      got = await this.opts.getAgentParts(signal);
    } catch (e) {
      got = { parts: [], error: errText(e) };
    }
    if (got.error && gen === this.generation) {
      const has = got.parts.length ? "with the skills and extensions of plugins that it had before" : "without plugins";
      this.notice("warning", `Pi starts ${has}, since the chat could not get the current ones: ${got.error}`);
    }
    return got.parts;
  }

  // ---------------------------------------------------------------- one writer per session

  /** The chat can't have the session `file`. Its phase becomes "conflict" if another live process holds the lock, and "error" if the lock can't be taken. No agent may still run. */
  private refuse(file: string, why: Conflict | Error): void {
    if (!(why instanceof Error)) {
      this.enterConflict(file, why);
      return;
    }
    this.opts.log(why.message);
    if (file !== this.state.sessionFile) this.replaceTimeline(this.newTimeline());
    this.set({ sessionFile: file, conflict: null });
    this.fatal(why.message);
    this.readyResolve?.();
  }

  private enterConflict(file: string, c: Conflict): void {
    for (const t of this.startupTimers) clearTimeout(t);
    this.releaseLock();
    if (file !== this.state.sessionFile && this.timeline.items.length) this.replaceTimeline(this.newTimeline());
    this.set({ phase: "conflict", conflict: c, sessionFile: file, error: null, historyPending: false });
    this.dropQueue();
    this.opts.onSessionFile?.(file);
    this.readyResolve?.();
  }

  private conflictText(c: Conflict): string {
    if (c.chat === this.opts.chat) return `This session is open in a second host of this chat (pid ${c.pid}).`;
    const at = `${c.terminal ? `terminal ${c.terminal}, ` : ""}pid ${c.pid}`;
    return c.chat
      ? `This session is open in another chat (${c.chat}, ${at}).`
      : `This session is open in Pi outside a chat (${at}).`;
  }

  private conflictWayOut(c: Conflict): string {
    if (c.chat === this.opts.chat) return "End that process, then use /reload to check again.";
    return "Close it there, then use /reload to check again.";
  }

  private stalledPrefixes(): string[] {
    return ["An extension is waiting", "Pi did not answer"];
  }

  private async boot(gen: number, sessionFile: string | null): Promise<void> {
    const [variables, agentParts] = await this.before;
    if (gen !== this.generation) return;
    for (const t of this.startupTimers) clearTimeout(t);
    this.startupTimers = [
      setTimeout(() => {
        if (gen !== this.generation || this.state.phase !== "starting") return;
        const d = this.dialogs[0];
        if (d) {
          const msg = `An extension is waiting for input during startup, which Pi's RPC mode may not deliver: "${d.title}". Answer it here. If Pi still doesn't start, disable that extension${d.timeoutAt ? " (Pi will resolve it itself when its timeout runs out)" : ""}.`;
          this.set({ error: msg });
          this.notice("warning", msg);
        } else {
          this.notice("warning", "Pi is taking a long time to start.");
        }
      }, STARTUP_DIALOG_HINT_MS),
      setTimeout(() => {
        if (gen !== this.generation || this.state.phase !== "starting") return;
        if (this.dialogs.length) return; // the hint already explains it; keep waiting
        const msg = "Pi did not answer within 45 s of starting.";
        this.set({ error: msg });
        this.notice("error", msg);
      }, STARTUP_TIMEOUT_MS),
    ];
    let info: Awaited<ReturnType<PiAdapter["start"]>>;
    try {
      info = await this.adapter.start(sessionFile, this.hostFor(gen), variables, agentParts);
    } catch (e) {
      if (gen !== this.generation) return;
      if (this.adapter.alive) this.fatal(`Pi failed to start: ${errText(e)}`);
      return;
    }
    if (gen !== this.generation) return;
    for (const t of this.startupTimers) clearTimeout(t);
    if (this.stalledPrefixes().some((p) => this.state.error?.startsWith(p))) this.set({ error: null });
    // A startup dialog with a timeout: the agent resolved it itself, which is how it got past startup.
    for (const d of this.dialogs.filter((d) => d.timeoutAt !== undefined)) this.removeDialog(d.id);
    this.refreshCommands();
    this.refreshStats();
    // Stay "starting" until the history is in, so a send can't race the timeline swap.
    if (sessionFile !== null || info.hasHistory) {
      try {
        const events = await this.adapter.history();
        if (gen !== this.generation) return;
        this.loadHistory(events);
      } catch (e) {
        if (gen !== this.generation) return;
        // What a client kept from before is no longer this timeline: it takes this one.
        this.replaceTimeline(this.timeline, { historyPending: false });
        this.notice("warning", `Could not load the session history: ${errText(e)}`);
      }
    } else if (this.state.historyPending) this.set({ historyPending: false });
    if (info.streaming) this.adoptRun();
    if (this.state.phase === "starting") this.set({ phase: this.runActive || info.streaming ? "working" : "idle" });
    this.readyResolve?.();
    this.drainHeld();
  }

  /** History's user messages with their skills split off, as live ones are. */
  private historyWithSkills(events: NormalizedEvent[]): NormalizedEvent[] {
    return events.map((ev) => (ev.type === "user_message" ? { ...ev, ...this.withSkills(ev.text, ev.skills) } : ev));
  }

  private loadHistory(events: NormalizedEvent[]): void {
    const t = this.newTimeline();
    t.load(this.historyWithSkills(events));
    // Keep what arrived during startup (extension notices) after the history, and what the chat showed before a /reload.
    // The history has its own notices again, such as those of the compactions.
    const keep = this.timeline.items.filter(
      (i) => i.kind === "notice" && i.source !== "compaction" && !this.timeline.loaded.has(i.id),
    );
    for (const it of keep) {
      t.items.push(it);
      t.byId.set(it.id, it);
    }
    this.replaceTimeline(t, { historyPending: false });
  }

  /** Takes the session's lock, unless another live process holds it: returns that one. Throws if the lock can't be taken. */
  private takeLock(file: string): Conflict | null {
    try {
      return conflictWith(takeLock(file, this.opts.chat));
    } catch (e) {
      throw new Error(`Can't open this session, because the chat can't lock it: ${errText(e)}`, { cause: e });
    }
  }

  /** The chat goes on to `file`: lets go of its last session's lock, once `lastGone` resolves, and takes this one's. Returns what is in the way: the other live process that holds the lock, or the error. */
  private setLock(file: string | null, lastGone?: Promise<unknown>): Conflict | Error | null {
    if (file === this.lockedFile) return null;
    const last = this.lockedFile;
    this.lockedFile = null;
    // The last agent may still write its session until it is gone, so the chat holds that lock until then.
    if (last && lastGone) void lastGone.then(() => this.lockedFile !== last && releaseLock(last));
    else if (last) releaseLock(last);
    this.opts.onSessionFile?.(file);
    if (!file) return null;
    try {
      const other = this.takeLock(file);
      if (!other) this.lockedFile = file;
      return other;
    } catch (e) {
      return e as Error;
    }
  }

  releaseLock(): void {
    if (this.lockedFile) releaseLock(this.lockedFile);
    this.lockedFile = null;
  }

  private fatal(msg: string): void {
    this.set({ phase: "error", error: msg, historyPending: false });
    this.notice("error", msg);
    this.readyResolve?.();
  }

  /**
   * The extensions ended, with the agent or with their session, so their statuses, widgets and title go.
   * The extensions that start next don't know of them, so they would never clear them.
   */
  private clearExtensionUi(): void {
    this.set({ statuses: [], widgets: [], title: null });
    this.running = { subagents: 0, processes: 0 };
    this.opts.onNeeds?.();
  }

  private onExit(ev: EventOf<"exited">): void {
    for (const t of this.startupTimers) clearTimeout(t);
    // An open question of an earlier run does not keep this one from failing.
    const cutOff = this.runActive && !this.keepQuestions();
    this.clearDialogs(false);
    this.clearExtensionUi();
    const wasStarting = this.state.phase === "starting";
    this.runActive = false;
    this.expectRun = 0;
    this.timeline.autonomous = false;
    this.timeline.closeOpen("exited");
    this.releaseLock();
    this.readyResolve?.();
    const why = ev.spawnError
      ? `Could not start Pi (${ev.command}): ${ev.spawnError}`
      : `Pi ${wasStarting ? "failed to start" : "exited"} (${ev.signal ? `signal ${ev.signal}` : `code ${ev.code}`})`;
    const tail = stripAnsi(ev.stderrTail).trim().split("\n").filter(Boolean).slice(-LAST_LINES).join("\n");
    const msg = tail ? `${why}:\n${tail}` : why;
    this.opts.log(msg);
    this.set({ phase: wasStarting || ev.spawnError ? "error" : "exited", error: msg, historyPending: false });
    const left = this.dropSent();
    this.endRun("failed", cutOff);
    this.giveUp([...left.sent.values(), ...left.others]);
    this.returnHeld();
    this.opts.kept.forgetTaken();
    // The notice gives only the reason: Pi's lines can be many, and a new chat shows its notices in a block
    // that doesn't scroll. The banner shows them from `error`, and the log keeps them.
    this.notice("error", `${why}\nSend a message or use /reload to restart Pi on this session.`);
  }

  /**
   * Waits until the agent is gone, then lets go of the session's lock. False if another request has
   * started or stopped the agent meanwhile: the agent and the lock are then up to that request.
   * `ending`: the host ends too, so its open questions are for the chat's next host.
   */
  async stopAgent(ending = false): Promise<boolean> {
    const gen = ++this.generation;
    this.beforeStart?.abort();
    if (ending) {
      this.ending = true;
      this.keepQuestions();
    }
    this.runActive = false;
    this.expectRun = 0;
    this.clearDialogs(false);
    this.clearExtensionUi();
    this.timeline.closeOpen("aborted");
    const left = this.dropSent();
    const held = ending ? [] : this.takeHeld(); // the next host gets them from `opts.kept`
    this.publishQueue();
    this.endRun("stopped");
    const taken = await this.adapter.dispose();
    for (const id of taken) {
      const m = left.sent.get(id);
      if (!m) continue;
      left.sent.delete(id);
      if (m.own) this.dropAsked();
      this.opts.kept.take(m.kept);
      this.opts.messages.take(m.message);
      this.opts.messages.end(m.message, "stopped");
    }
    if (!this.ending) {
      this.giveUp([...left.sent.values(), ...left.others]);
      this.returnToComposer(held);
    }
    this.opts.kept.forgetTaken();
    if (gen !== this.generation) return false;
    this.releaseLock();
    return true;
  }

  /** Synchronous last resort (process exit handlers). */
  killAgent(): void {
    this.adapter.kill();
  }

  /** Waits until the agent answered (or exited). */
  whenReady(timeoutMs = 60_000): Promise<void> {
    return Promise.race([this.ready, new Promise<void>((r) => setTimeout(r, timeoutMs))]);
  }

  /**
   * Waits until the agent is ready or has failed to start, for 30 s at most after `before`. Throws if it failed
   * (phase "error"), but not if it needs longer, or if the chat is in a conflict instead.
   */
  private async whenStarted(): Promise<void> {
    // Another start can replace this one meanwhile, and runs the script again.
    for (let last: unknown; last !== this.before; ) {
      last = this.before;
      await last;
    }
    await this.whenReady(30_000);
    if (this.state.phase === "error") throw new Error(this.state.error ?? "Pi failed to start");
  }

  /** A request that needs the agent waits here while it starts. */
  private async afterStart(): Promise<void> {
    if (this.state.phase === "starting") await this.whenStarted();
  }

  // ---------------------------------------------------------------- events

  private onEvent(ev: NormalizedEvent): void {
    switch (ev.type) {
      case "heartbeat":
        this.activity++;
        return;
      case "run_started":
        this.onRunStart();
        return;
      case "run_settled":
        this.settle(ev.aborted);
        return;
      case "run_cause":
        this.setCause(ev.text);
        return;
      case "messages_dropped":
        for (const id of ev.ids) {
          const m = this.forgetSent(id);
          this.opts.messages.end(m?.message, "lost");
          this.opts.kept.change({ drop: [m?.kept] });
        }
        return;
      case "turn_end":
        this.refreshStats();
        return;
      case "queue_changed":
        this.agentQueue = ev;
        this.publishQueue();
        return;
      case "user_message":
        if (ev.source) {
          if (ev.clientId) this.takeSent(ev.clientId);
          this.timeline.apply({ ...ev, ...this.withSkills(ev.text, ev.skills) });
          this.schedule();
        } else this.onUserEcho(ev);
        return;
      case "compaction":
        this.onCompaction(ev);
        return;
      case "retry":
        this.onRetry(ev);
        return;
      case "notice":
        this.onNotice(ev);
        return;
      case "editor_text":
        this.changeEditorTexts((t) => t.replace(ev.text));
        return;
      case "ask":
        this.onAsk(ev.ask);
        return;
      case "status": {
        const statuses = new Map(this.state.statuses.map((s) => [s.key, s]));
        if (ev.text !== null) statuses.set(ev.key, { key: ev.key, spans: toSpans(ev.text.replace(/\n/g, " ")) });
        else statuses.delete(ev.key);
        this.set({ statuses: [...statuses.values()] });
        return;
      }
      case "widget": {
        const widgets = new Map(this.state.widgets.map((w) => [w.key, w]));
        if (ev.lines)
          widgets.set(ev.key, {
            key: ev.key,
            placement: ev.placement,
            lines: toSpanLines(ev.lines.slice(0, 200)),
          });
        else widgets.delete(ev.key);
        this.set({ widgets: [...widgets.values()] });
        return;
      }
      case "title":
        this.set({ title: ev.text ? stripAnsi(ev.text) : null });
        return;
      case "running":
        this.running = { subagents: ev.subagents, processes: ev.processes };
        this.opts.onNeeds?.();
        return;
      case "extension_ui_cleared":
        // Like Pi's terminal UI, this doesn't answer the old session's asks: their extensions have ended.
        this.clearDialogs(false);
        this.clearExtensionUi();
        return;
      case "session": {
        if (ev.name !== undefined) this.set({ sessionName: ev.name });
        if (ev.file === undefined) return;
        if (this.state.sessionFile && ev.file !== this.state.sessionFile) this.dropAsked(); // the other session's
        const refusal = this.setLock(ev.file);
        if (!refusal) {
          this.set({ sessionFile: ev.file });
          return;
        }
        // Pi opened this session by itself: an extension's command or the user's Pi arguments (`--continue`) made it do so.
        void this.stopAgent().then((last) => {
          if (last) this.refuse(ev.file!, refusal); // else another agent has started meanwhile (`resume`)
        });
        return;
      }
      case "model":
        this.set({ model: ev.model });
        return;
      case "thinking_levels":
        this.set({ thinkingLevels: ev.levels });
        return;
      case "thinking":
        this.set({ thinking: ev.level });
        return;
      case "version":
        this.set({ agentVersion: ev.version });
        this.opts.onVersion?.(ev.version);
        return;
      case "exited":
        this.onExit(ev);
        return;
    }
    if (this.timeline.apply(ev)) {
      // An error that the run got over, as by a compaction, isn't how the run ended.
      if (ev.type === "assistant_end") this.lastRunError = ev.stopReason === "error" ? (ev.error ?? "error") : null;
      if (ev.type === "tool_ended") {
        const path = writtenPath(
          this.timeline.items.findLast((it) => it.kind === "tool" && it.toolCallId === ev.callId),
        );
        if (path) void this.workDir.follow(path);
      }
      this.schedule();
    }
  }

  private onNotice(ev: EventOf<"notice">): void {
    if (ev.once === "run") {
      const key = `${ev.source}:${ev.level}`;
      if (this.onceRun.get(key) === this.runSeq) return;
      this.onceRun.set(key, this.runSeq);
    }
    this.notice(ev.level, ev.text, ev.source);
  }

  /** The lanes: the agent's queue, then the follow-ups the host holds, with each one's id, sender and whether it can be taken back. */
  private publishQueue(): void {
    const ev = this.agentQueue;
    // A queued text in a sender's envelope shows without it, its sender in `…From`.
    const shown = (x: string, m?: Origin & { text: string }) =>
      m && hasEnvelope(m) ? { text: m.text, from: m.from, fromPlugin: m.fromPlugin } : parseHcEnvelope(x);
    const steeringEnv = ev.steering.map((x, i) => shown(x, this.unconfirmed.get(ev.steeringIds[i] ?? "")));
    const followUpEnv = [
      ...ev.followUp.map((x, i) => shown(x, this.unconfirmed.get(ev.followUpIds[i] ?? ""))),
      ...this.held.map((h) => shown(h.text, h)),
    ];
    const steering = steeringEnv.map((e) => e.text);
    const followUp = followUpEnv.map((e) => e.text);
    if (!steering.length && !followUp.length) {
      this.set({ queue: { steering: [], followUp: [] } });
      return;
    }
    const steeringIds = ev.steeringIds;
    const followUpIds = [...ev.followUpIds, ...this.held.map((h) => h.id)];
    const fromOf = (id: string | null): string | null =>
      (id && (this.unconfirmed.get(id)?.from ?? this.held.find((h) => h.id === id)?.from)) || null;
    const q: Queue = {
      steering,
      followUp,
      steeringIds,
      followUpIds,
      steeringRemovable: steeringIds.map((id) => this.removable(id)),
      followUpRemovable: followUpIds.map((id) => this.removable(id)),
    };
    const steeringFrom = steeringIds.map((id, i) => fromOf(id) ?? steeringEnv[i]!.from ?? null);
    const followUpFrom = followUpIds.map((id, i) => fromOf(id) ?? followUpEnv[i]!.from ?? null);
    if ([...steeringFrom, ...followUpFrom].some(Boolean)) Object.assign(q, { steeringFrom, followUpFrom });
    const steeringPlugins = steeringEnv.map((e) => e.fromPlugin ?? null);
    const followUpPlugins = followUpEnv.map((e) => e.fromPlugin ?? null);
    if ([...steeringPlugins, ...followUpPlugins].some(Boolean)) Object.assign(q, { steeringPlugins, followUpPlugins });
    const imagesOf = (id: string | null): number =>
      ((id && (this.unconfirmed.get(id) ?? this.held.find((h) => h.id === id))?.images) || []).length;
    const steeringImages = steeringIds.map(imagesOf);
    const followUpImages = followUpIds.map(imagesOf);
    if ([...steeringImages, ...followUpImages].some(Boolean)) Object.assign(q, { steeringImages, followUpImages });
    this.set({ queue: q });
  }

  /** The host can take this queued message back now: one it holds, or one in the agent's queue that the adapter can remove. */
  private removable(id: string | null): boolean {
    if (!id) return false;
    if (this.held.some((h) => h.id === id)) return true;
    return this.unconfirmed.has(id) && this.adapter.alive && this.adapter.canRemoveQueued(id);
  }

  /**
   * The agent's queue is gone: another writer has the session. Its texts go back to
   * the composer, then the held follow-ups, in the order `abort()` restores them.
   */
  private dropQueue(): void {
    const q = this.agentQueue;
    const ids = [...q.steeringIds, ...q.followUpIds];
    const gone = [...q.steering, ...q.followUp].map((text, i) => ({ text, id: ids[i] ?? null }));
    this.giveUp(this.forgetQueue(q, gone));
    this.returnHeld();
    this.publishQueue();
  }

  /** The agent is gone: returns all of its messages that it hasn't echoed, and apart those in its queue that the host didn't send. */
  private dropSent(): { sent: Map<string, Sent>; others: Unsent[] } {
    const sent = new Map(this.unconfirmed);
    this.unconfirmed.clear();
    const { steering, steeringIds, followUp, followUpIds } = this.agentQueue;
    const ids = [...steeringIds, ...followUpIds];
    const others = [...steering, ...followUp].filter((_, i) => !sent.has(ids[i] ?? "")).map((t) => parseHcEnvelope(t));
    this.agentQueue = NO_QUEUE;
    this.publishQueue();
    this.reopen();
    return { sent, others };
  }

  /**
   * The agent's queue `q` is gone, and `gone` were in it, each with the host's id if the adapter knows it. None of them
   * will be echoed, so the host forgets them. One that the agent took before is still echoed, and so is a held
   * follow-up that the host sent as a prompt.
   * The texts go back as they were sent, with their images, and without a sender's envelope, as the queue's lane showed them.
   */
  private forgetQueue(q: EventOf<"queue_changed">, gone: { text: string; id: string | null }[]): Unsent[] {
    const ids = [...q.steeringIds, ...q.followUpIds];
    const queued = [...q.steering, ...q.followUp].map((text, i) => ({ text, id: ids[i] ?? null }));
    // A message that the agent queued right after it gave these back has changed the queue already.
    if (this.agentQueue === q) this.agentQueue = NO_QUEUE;
    // The agent may have taken messages from the front of its queue since it reported `q`: so match from the end.
    const back = [...gone].reverse().map(({ text, id }) => {
      const i = queued.findLastIndex((m) => m.text === text);
      const inQueue = i < 0 ? null : queued.splice(i, 1)[0]!.id;
      const sent = this.forgetSent(id ?? inQueue);
      return sent ? { ...sent, text: parseHcEnvelope(sent.text).text } : parseHcEnvelope(text);
    });
    return back.reverse();
  }

  /** Forgets a message that the agent won't echo any more. The caller ends it. */
  private forgetSent(id: string | null): Sent | undefined {
    const sent = this.unconfirmed.get(id ?? "");
    if (sent) this.unconfirmed.delete(id!);
    if (sent?.answers) this.reopen();
    return sent;
  }

  /** The agent has taken this message into its run, which it may have started for it. */
  private takeSent(id: string): Sent | undefined {
    const sent = this.unconfirmed.get(id);
    if (!sent) return undefined;
    this.unconfirmed.delete(id);
    this.opts.kept.take(sent.kept);
    if (sent.own) {
      this.countRuns(0);
      // Their answers, or what the person wrote instead. The messages that waited for them end with this run.
      this.asked = [];
      this.syncDialogs();
    }
    if (!sent.message) return sent;
    this.opts.messages.take(sent.message);
    // A question that was answered before the message came is no news to its sender.
    for (const d of this.dialogs)
      if (this.dialogRun.get(d.id) === this.runSeq) this.opts.messages.ask(sent.message, d.title);
    return sent;
  }

  private noteRuns(change: Partial<Runs>): void {
    this.runs = { ...this.runs, ...change };
    this.opts.onRuns?.(this.runs);
  }

  private countRuns(n: number): void {
    if (n === this.runsWithoutPerson) return;
    this.runsWithoutPerson = n;
    this.set({ refusesSessions: n >= MAX_RUNS_WITHOUT_PERSON });
    this.opts.onRunsWithoutPerson?.(n);
  }

  /** The held follow-ups go back to the composer, unsent: the run was stopped or failed, or the agent went away. */
  private returnHeld(): void {
    if (!this.held.length) return;
    this.returnToComposer(this.takeHeld());
    this.publishQueue();
  }

  /** Those that wait for an answer stay. */
  private takeHeld(): Held[] {
    const held = this.held.filter((h) => !this.waitsForAnswer(h));
    this.held = this.held.filter((h) => this.waitsForAnswer(h));
    for (const h of held) this.opts.messages.end(h.message, "lost");
    this.opts.kept.change({ drop: held.filter(hasEnvelope).map((h) => h.kept) });
    if (held.some((h) => h.answers)) this.reopen();
    return held;
  }

  /**
   * Unsent messages go back to the composer that they came from (`forComposer`), after any not yet acknowledged. Those of
   * other sessions and plugins don't: there they would look like the person's own text. Nothing goes back twice.
   */
  private returnToComposer(messages: Unsent[]): void {
    const { kept } = this.opts;
    const mine = messages.filter((m) => !m.kept || kept.has(m.kept));
    const texts = mine
      .filter((m) => !hasEnvelope(m) && !m.answers)
      .map(({ text, images, view }) => ({ text, images, view: view ?? null }));
    if (texts.length) this.changeEditorTexts((t) => t.add(texts), mine);
    else kept.change({ drop: mine.map((m) => m.kept) });
  }

  /** Pi is gone, and did not take these. A client that got no answer for its message still has it, and the others get theirs back. */
  private giveUp(messages: (Unsent & { item?: string })[]): void {
    for (const m of messages) {
      this.opts.messages.end(m.message, "lost");
      if (m.item && this.timeline.remove(m.item)) this.schedule();
    }
    const clients = messages.filter((m) => m.message && !this.opts.messages.hasAccepted(m.message));
    this.opts.kept.change({ drop: clients.map((m) => m.kept) });
    this.returnToComposer(messages.filter((m) => !clients.includes(m)));
  }

  /** From now on, the message outlives the host. Throws if it can't be written down. */
  private keep(id: string, { text, images, ...m }: Origin & { text: string; images: string[] }, handed?: Handed): void {
    // First, since nobody may end a message that the next host sends.
    if (hasEnvelope(m)) this.opts.messages.keep(m.message);
    const { kept: _, ...origin } = originOf(m);
    this.opts.kept.put({ id, text, images, ...origin, ...(handed ? { handed } : {}) });
  }

  /**
   * What the chat's last host still had. The person's messages go to the composer, unless Pi has taken them or a client
   * still has them. Those of other sessions and plugins wait for the first agent.
   */
  private takeOver(): void {
    const { kept, messages, adapter, reopened } = this.opts;
    const handed = kept.all.filter((m) => m.handed);
    const took = adapter.sessions.took(handed.map((m) => m.handed!));
    const back: KeptMessage[] = [];
    const over: string[] = [];
    for (const [i, m] of handed.entries()) {
      // With an "unknown", another session's message could run twice. The person sees theirs, and decides.
      if (!m.taken && (took[i] === "no" || (took[i] === "unknown" && !hasEnvelope(m)))) {
        back.push(m);
        continue;
      }
      over.push(m.id);
      messages.take(m.message);
      if (!this.asked.length) messages.end(m.message, "failed"); // else its run goes on with the answer
    }
    back.push(...kept.all.filter((m) => !m.handed));
    const waits = (m: KeptMessage) => hasEnvelope(m) && !reopened && (!m.message || messages.isOpen(m.message));
    for (const m of back.filter(waits)) {
      const { handed: _, ...rest } = m;
      kept.put(rest);
      this.fromLastHost.push({ ...rest, id: randomUUID(), kept: m.id });
    }
    kept.change({ drop: over });
    this.giveUp(back.filter((m) => !waits(m)).map((m) => ({ ...m, kept: m.id })));
  }

  /** Idle with follow-ups held: send the next one as a prompt. One per run; the next waits for this one's run to settle. */
  private drainHeld(): void {
    if (this.busy || this.heldSending || !this.adapter.alive) return;
    const next = this.held.findIndex((h) => !this.waitsForAnswer(h));
    if (next < 0) return;
    // Until `send` answers (it may wait for images before the phase says working), no second one goes.
    this.heldSending = true;
    const h = this.held.splice(next, 1)[0]!;
    this.publishQueue();
    let returned = false;
    const giveBack = () => {
      if (returned || this.ending) return;
      returned = true;
      this.returnToComposer([h]);
    };
    this.send(
      { ...originOf(h), text: h.text, images: h.images, mode: "auto", source: "queued" },
      { onRejected: giveBack },
    )
      .catch((e) => {
        if (!returned) this.notice("error", `Could not send the follow-up: ${errText(e)}`);
        giveBack();
      })
      .finally(() => {
        this.heldSending = false;
        this.drainHeld(); // its run may have settled already
      });
  }

  private onCompaction(ev: EventOf<"compaction">): void {
    if (ev.phase === "start") {
      this.compactionNotice = this.timeline.addNotice(
        "info",
        "compaction",
        ev.reason === "overflow" ? "Context overflow: compacting the conversation…" : "Compacting the conversation…",
      ).id;
      this.set({ phase: "compacting" });
      this.schedule();
      return;
    }
    const text =
      ev.outcome === "done"
        ? `Compacted the conversation: ${Math.round((ev.tokensBefore ?? 0) / 1000)}k → ${Math.round((ev.tokensAfter ?? 0) / 1000)}k tokens.`
        : ev.outcome === "aborted"
          ? "Compaction cancelled."
          : (ev.error ?? "Compaction failed.");
    const level = ev.outcome === "failed" ? "error" : "info";
    if (this.compactionNotice) this.timeline.updateNotice(this.compactionNotice, { text, level, summary: ev.summary });
    else this.timeline.addNotice(level, "compaction", text, undefined, ev.summary);
    this.compactionNotice = null;
    const request = this.compactRequests.find((r) => !r.ended);
    if (request) request.ended = true;
    this.set({ phase: this.runActive ? "working" : "idle" });
    this.refreshStats();
    if (!this.runActive) this.drainHeld();
  }

  private onRetry(ev: EventOf<"retry">): void {
    if (ev.phase === "start") {
      const text = `Retrying (attempt ${ev.attempt}/${ev.maxAttempts ?? "?"}) in ${Math.round(ev.delayMs / 100) / 10} s: ${ev.error}`;
      if (this.retryNotice) this.timeline.updateNotice(this.retryNotice, { text, level: "warning" });
      else this.retryNotice = this.timeline.addNotice("warning", "retry", text).id;
      this.schedule();
      return;
    }
    // Pi may report the failed attempt as an errored message before retrying; a successful retry supersedes it.
    if (ev.success) this.lastRunError = null;
    const text = ev.success
      ? `Retry succeeded (attempt ${ev.attempt ?? "?"}).`
      : `Retry failed: ${ev.error ?? "error"}`;
    if (this.retryNotice) this.timeline.updateNotice(this.retryNotice, { text, level: ev.success ? "info" : "error" });
    else this.timeline.addNotice(ev.success ? "info" : "error", "retry", text);
    this.retryNotice = null;
    this.schedule();
  }

  /** The core follows a run that Pi reports as under way. If Pi never says that the run is over, a probe settles it. */
  private adoptRun(): void {
    if (this.runActive) return;
    this.runActive = true;
    this.noteRuns({ active: true });
    this.countRuns(this.runsWithoutPerson + 1);
    this.adapter.watchRun();
  }

  private onRunStart(): void {
    if (this.runActive) return; // a nested low-level run (retry, follow-up) in the same session-level run
    this.runActive = true;
    this.runAborted = false;
    this.runSeq++;
    this.lastRunError = null;
    this.noteRuns({ active: true });
    // Counted at once, so that a run which the host's end cuts off counts too. The echo of a message of the person sets it back.
    this.countRuns(this.runsWithoutPerson + 1);
    this.clearCommandHint();
    if (this.expectRun > 0) {
      this.expectRun--;
      this.timeline.autonomous = false;
      this.autonomousNotice = null;
    } else {
      this.timeline.autonomous = true;
      this.autonomousCause = null;
      this.autonomousNotice = this.timeline.addNotice("info", "host", "Pi started a run on its own.").id;
    }
    this.set({ phase: "working" });
  }

  private setCause(text: string): void {
    if (!this.autonomousNotice || this.autonomousCause) return;
    this.autonomousCause = text;
    this.timeline.updateNotice(this.autonomousNotice, { text });
  }

  /** A user message's skills: the adapter's, else the ones its text starts with (by the chat's skill commands). */
  private withSkills(text: string, skills?: SkillRef[]): { text: string; skills?: SkillRef[] } {
    if (skills?.length) return { text, skills };
    const lead = this.skillLead(text);
    return lead ? { text: lead.rest, skills: lead.skills } : { text };
  }

  /** The skills `text` starts with, by the chat's skill commands. */
  private skillLead(text: string): SkillLead | null {
    return splitSkills(
      text,
      this.state.commands.filter((c) => c.source === "skill").map((c) => c.name),
    );
  }

  /** The echo of a message: confirms (and enriches) the item `send` showed, adds a queued one's, or adds one from elsewhere. */
  private onUserEcho(ev: EventOf<"user_message">): void {
    const p = ev.clientId ? this.takeSent(ev.clientId) : undefined;
    const shown = p?.item ? this.timeline.get(p.item) : undefined;
    const { text, skills } = this.withSkills(ev.text, ev.skills);
    if (shown?.kind === "user") this.timeline.confirmUser(shown, text, ev.imageBlocks ?? [], ev.ts, skills);
    else {
      // Not one the chat sent: an extension's when the adapter names one as its sender, else a send the chat no longer tracks or one too large to read.
      const item = this.timeline.addUser(
        text,
        ev.images,
        p ? p.source : ev.from ? "extension" : "external",
        p?.from ?? ev.from,
        ev.ts ?? Date.now(),
        ev.imageBlocks ?? [],
        skills,
      );
      if (p?.message) item.message = p.message;
    }
    if (p?.from) this.setCause(`Started by a message from ${p.from}.`);
    else if (!p) this.setCause("Started by an extension message.");
    this.schedule();
  }

  private settle(aborted: boolean): void {
    // A dialog opened inside this run can't outlive it (an aborted hook); cancel it.
    for (const [id, run] of [...this.dialogRun]) {
      if (run === this.runSeq) {
        this.adapter.answer(id, { cancelled: true });
        this.removeDialog(id);
      }
    }
    this.runActive = false;
    this.expectRun = 0;
    this.timeline.autonomous = false;
    this.autonomousNotice = null;
    const stopped = aborted || this.runAborted;
    this.timeline.closeOpen(stopped ? "aborted" : "settled");
    this.endRun(stopped ? "stopped" : this.lastRunError ? "failed" : "done", true);
    if (this.state.phase === "working" || this.state.phase === "starting") this.set({ phase: "idle" });
    this.clearCommandHint();
    this.refreshStats();
    this.workDir.check(); // a worktree removed during the run
    this.git.refresh(); // a repo the run made, or a switch the watcher missed
    this.schedule();
    // Stopped (from elsewhere: our own abort took them already) or failed: the follow-ups wait in the composer.
    if (stopped || this.lastRunError) this.returnHeld();
    this.opts.kept.forgetTaken();
    this.drainHeld();
  }

  // ---------------------------------------------------------------- dialogs (asks)

  private onAsk(ask: Ask): void {
    const id = ask.id;
    const title = stripAnsi(ask.title) || "Pi asks";
    const d: Dialog = { id, method: ask.kind, title };
    if (typeof ask.message === "string") d.message = stripAnsi(ask.message);
    if (Array.isArray(ask.options)) {
      d.options = ask.options.map((o, i) => ({ id: String(i), text: stripAnsi(o) }));
      this.dialogOptions.set(id, ask.options);
    }
    if (typeof ask.placeholder === "string") d.placeholder = stripAnsi(ask.placeholder);
    if (typeof ask.prefill === "string") d.prefill = stripAnsi(ask.prefill);
    if (ask.timeoutAt !== undefined) {
      d.timeoutAt = ask.timeoutAt;
      // The agent resolves it itself at the timeout; drop it then.
      this.dialogTimers.set(
        id,
        setTimeout(() => this.removeDialog(id), Math.max(0, ask.timeoutAt - Date.now())),
      );
    }
    this.dialogs.push(d);
    if (this.runActive) this.dialogRun.set(id, this.runSeq);
    this.clearCommandHint();
    this.syncDialogs();
    if (!this.runActive) return;
    this.noteRuns({ questions: this.runs.questions + 1 });
    this.opts.messages.askRun(title);
  }

  private syncDialogs(): void {
    const open = [...this.asked.filter((q) => q.answer === undefined), ...this.dialogs];
    this.set({ dialog: open[0] ?? null, dialogsPending: open.length });
    this.opts.onQuestions?.([...this.asked, ...this.runDialogs()]);
  }

  /** Those of the run. Pi asks the others again when it starts, or a command asked them, of which the agent knows nothing. */
  private runDialogs(): Dialog[] {
    return this.runActive ? this.dialogs.filter((d) => this.dialogRun.get(d.id) === this.runSeq) : [];
  }

  private removeDialog(id: string): void {
    this.forgetDialogs([id]);
    this.syncDialogs();
  }

  private forgetDialogs(ids: string[]): void {
    for (const id of ids) {
      clearTimeout(this.dialogTimers.get(id));
      this.dialogTimers.delete(id);
      this.dialogRun.delete(id);
      this.dialogOptions.delete(id);
    }
    this.dialogs = this.dialogs.filter((d) => !ids.includes(d.id));
  }

  private clearDialogs(answer: boolean): void {
    for (const d of [...this.dialogs]) {
      if (answer) this.adapter.answer(d.id, { cancelled: true });
      this.removeDialog(d.id);
    }
  }

  // ---------------------------------------------------------------- questions whose program has ended

  /** Pi ends, and the questions of its run stay. False if there are none. */
  private keepQuestions(): boolean {
    const kept = this.runDialogs();
    if (!kept.length) return false;
    this.asked.push(...kept.map(withoutTimeout));
    this.forgetDialogs(kept.map((d) => d.id));
    this.syncDialogs();
    return true;
  }

  /** Pi didn't take the answers, so the person gets the questions again. Does nothing while one still has no answer. */
  private reopen(): void {
    if (this.sendingAnswers || !this.asked.length || this.asked.some((q) => q.answer === undefined)) return;
    this.asked = this.asked.map(({ answer, ...q }) => q);
    this.syncDialogs();
  }

  /** The questions go without an answer, and the run that asked them has ended. */
  private dropAsked(): void {
    if (!this.asked.length) return;
    this.asked = [];
    this.syncDialogs();
    if (!this.runActive) this.endRun("stopped");
  }

  /**
   * The run's messages end with it, unless they wait for an answer: another run, as an extension's, then doesn't end them.
   * `another`: if a question is open, the run that has ended is not the one that asked it, and counts by itself.
   */
  private endRun(end: End, another = false): void {
    const waits = this.asked.length > 0;
    if (!waits) this.opts.messages.endRun(end);
    if (waits ? !another : !this.runs.active) return;
    const { finished, failed } = this.runs;
    this.noteRuns({
      active: waits,
      finished: finished + (end === "done" ? 1 : 0),
      failed: failed + (end === "failed" ? 1 : 0),
    });
  }

  /** As in Pi's queue while the program still ran: only the person's message goes before the answer. */
  private waitsForAnswer(m: Origin): boolean {
    return this.asked.length > 0 && !m.own;
  }

  /** Once the last question has its answer, all go to Pi in one message. */
  private async answerAsked(q: Question, answer: string | null): Promise<Record<string, never>> {
    if (q.method === "select" && answer === OTHER) {
      const { options, ...rest } = q;
      const typed: Question = { ...rest, id: `${q.id}-other`, method: "input" };
      this.asked = this.asked.map((x) => (x === q ? typed : x));
      this.syncDialogs();
      return {};
    }
    q.answer = answer;
    this.syncDialogs();
    if (this.asked.some((x) => x.answer === undefined)) return {};
    this.opts.onOwnMessage?.();
    this.sendingAnswers = true;
    await this.send({ text: answerMessage(this.asked), own: true, answers: true });
    return {};
  }

  /** The chat's title: session name, else the extension title, else the first prompt, else "Pi". On one line, without control characters. */
  chatTitle(): string {
    const first = this.timeline.items.find((i) => i.kind === "user");
    const text = first?.kind === "user" ? oneLine(first.text) || oneLine(typedText("", first.skills)) : "";
    return titleOf(oneLine(this.state.sessionName) || this.state.title, text);
  }

  // ---------------------------------------------------------------- stats & commands

  private refreshStats(): void {
    if (!this.adapter.alive) return;
    if (this.statsBusy) {
      this.statsAgain = true;
      return;
    }
    this.statsBusy = true;
    this.adapter
      .usage()
      .then((u) => {
        this.set({
          usage: {
            contextTokens: u.contextTokens,
            contextWindow: u.contextWindow ?? this.state.model?.contextWindow ?? null,
            percent: u.percent,
            cost: u.cost,
          },
        });
      })
      .catch(() => {})
      .finally(() => {
        this.statsBusy = false;
        if (this.statsAgain) {
          this.statsAgain = false;
          this.refreshStats();
        }
      });
  }

  private refreshCommands(): void {
    if (!this.adapter.alive) return;
    this.commandsRead = this.adapter
      .commands()
      .then((list) => {
        this.agentCommands = list;
        this.set({ commands: this.menu() });
      })
      .catch(() => {});
  }

  private clearCommandHint(): void {
    if (this.commandHint) clearTimeout(this.commandHint);
    this.commandHint = null;
  }

  // ---------------------------------------------------------------- ops

  private requireAgent(): PiAdapter {
    if (!this.adapter.alive) {
      if (this.state.phase === "conflict" && this.state.conflict)
        throw new Error(`${this.conflictText(this.state.conflict)} ${this.conflictWayOut(this.state.conflict)}`);
      throw new Error("Pi is not running. Use /reload to restart it.");
    }
    return this.adapter;
  }

  private get busy(): boolean {
    return this.runActive || this.state.phase === "working" || this.state.phase === "compacting";
  }

  /**
   * `onRejected`: the agent refused the message after it was sent, or exited before it replied (the
   * timeline item is gone again). `send` may have answered without an error by then (`pending`).
   */
  async send(args: SendArgs, opts: SendOptions = {}): Promise<{ disposition: string }> {
    try {
      const answer = await this.handOver(args, opts);
      // A command, which starts no run with the message.
      if (answer.disposition === "handled") {
        this.opts.kept.change({ drop: [args.kept] });
        this.opts.messages.end(args.message, "done");
      }
      return answer;
    } catch (e) {
      // At the host's end, a message of the queue is the next host's.
      if (!this.ending || !args.kept) this.opts.messages.end(args.message, "lost");
      if (args.answers) {
        this.sendingAnswers = false;
        this.reopen();
      }
      throw e;
    }
  }

  /** What speaks against an end of this host now. The registry has it too. */
  needs(): { works: boolean; subagents: number; processes: number } {
    return { works: this.works, ...this.running };
  }

  /** Whether the end of this host would cut something off. A question of a run stays for the next host, so it doesn't count. */
  private get works(): boolean {
    // The host is about to send them, or sends them once the person has answered.
    if (this.held.length || this.heldSending || this.sendingAnswers) return true;
    // Pi asks the questions of its start again.
    if (this.state.phase === "starting") return !this.dialogs.length;
    return this.busy && !this.onlyAsks;
  }

  /** Whether the run does nothing but wait for the person's answers. */
  private get onlyAsks(): boolean {
    const asks = this.runDialogs();
    // At its timeout, the run goes on without the person.
    if (!asks.length || asks.some((d) => d.timeoutAt !== undefined)) return false;
    if (this.unconfirmed.size || this.agentQueue.steering.length || this.agentQueue.followUp.length) return false;
    let tools = 0;
    for (const it of this.timeline.items) {
      if ((it.kind === "assistant" || it.kind === "thinking") && it.streaming) return false;
      if (it.kind === "tool" && (it.status === "pending" || it.status === "running")) tools++;
    }
    return tools > 0 && tools <= asks.length; // else another tool still runs
  }

  private async handOver(args: SendArgs, opts: SendOptions): Promise<{ disposition: string }> {
    const text = String(args.text ?? "");
    const imagePaths = Array.isArray(args.images) ? args.images.map(String) : [];
    if (!text.trim() && !imagePaths.length) throw new Error("Nothing to send");
    const builtins = this.state.commands.filter((c) => c.source === "builtin");
    const builtin = imagePaths.length ? null : parseBuiltin(text, builtins);
    // Here and not only once it runs: a held follow-up's sender has its answer already.
    if (builtin && hasEnvelope(args))
      throw new Error(
        `Only the person can run /${builtin.name}, not ${args.fromPlugin ? "a plugin" : "another session"}.`,
      );
    const waits = this.waitsForAnswer(args) && this.state.phase !== "conflict"; // which refuses the message below
    // A follow-up while working: the host holds it (a command too: it runs after the run) and sends it when the run settles.
    if (waits || (args.mode === "followUp" && this.busy && this.adapter.alive)) {
      const id = randomUUID();
      const held = { text, images: imagePaths, ...originOf(args), kept: args.kept ?? id };
      this.keep(held.kept, held);
      this.held.push({ id, ...held });
      this.publishQueue();
      return { disposition: "queued" };
    }
    if (builtin) {
      await this.runBuiltin(builtin.name, builtin.rest);
      // No run, so no settle sends the next follow-up (a compaction's end does).
      if (builtin.name !== "compact") this.drainHeld();
      return { disposition: "handled" };
    }
    if (this.state.phase === "exited" || (this.state.phase === "error" && !this.adapter.alive)) this.start();
    if (this.state.phase === "starting") await this.whenStarted();
    const agent = this.requireAgent();
    // The agent expands only what stands in front of an envelope, so the host has to know its skills first.
    if (hasEnvelope(args) && /^\s*\//.test(text)) await this.commandsRead;
    let message = text;
    let images: ImageBlock[] = imagePaths.length
      ? (await loadImages(imagePaths)).map((i) => ({ data: i.data, mimeType: i.mimeType }))
      : [];
    if (images.length && this.state.model && !this.state.model.input.includes("image")) {
      message += (message ? "\n\n" : "") + imagePaths.map((p) => `[Image available at: ${p}]`).join("\n");
      images = [];
    }
    const mode = args.mode === "steer" || args.mode === "followUp" ? args.mode : "auto";
    const working = this.busy;
    const source: UserSource = working ? "queued" : (args.source ?? "composer");
    // The message is on the timeline at once (the agent may echo it seconds later, when its turn starts); the echo confirms it.
    const id = randomUUID();
    const sent: Sent = { ...originOf(args), kept: args.kept ?? id, source, text, images: imagePaths };
    // One split: the pills shown and the skills the agent gets.
    let lead = this.skillLead(message);
    if (hasEnvelope(args)) {
      const envelope = hcEnvelope(lead ? lead.rest : message, args);
      if (lead) lead = { ...lead, rest: envelope };
      message = typedText(envelope, lead?.skills);
    }
    // Before Pi can have it: the next host then looks for it in Pi's session, and doesn't send it again.
    const session = this.state.sessionFile;
    this.keep(sent.kept!, sent, {
      text: message,
      ...(lead ? { rest: lead.rest } : {}),
      session,
      at: session ? agent.sessions.size(session) : 0,
    });
    if (!working) {
      const item = this.timeline.addUser(
        lead ? lead.rest : message,
        images.length,
        source,
        args.from,
        Date.now(),
        images,
        lead?.skills,
      );
      if (args.message) item.message = args.message;
      sent.item = item.id;
      this.urgent();
    }
    this.unconfirmed.set(id, sent);
    if (args.answers) this.sendingAnswers = false;
    const counted = !working;
    if (counted) {
      this.expectRun++;
      this.set({ phase: "working" });
    }
    const isCommand = /^\/\S/.test(message);
    if (isCommand) {
      this.clearCommandHint();
      const rev = this.activity;
      this.commandHint = setTimeout(() => {
        if (rev === this.activity && !this.dialogs.length) {
          this.notice(
            "warning",
            `${message.split(/\s/)[0]} hasn't answered. It may need Pi's terminal UI, which a chat doesn't have. Press Esc to stop it.`,
          );
        }
      }, COMMAND_HINT_MS);
    }
    let undone = false;
    const undo = () => {
      if (undone) return;
      undone = true;
      this.unconfirmed.delete(id);
      if (sent.answers) this.reopen();
      if (sent.item && this.timeline.remove(sent.item)) this.schedule();
      if (counted && this.expectRun > 0 && !this.runActive) {
        this.expectRun--;
        if (this.expectRun === 0 && this.state.phase === "working") {
          this.set({ phase: "idle" });
        }
      }
    };
    const handled = () => {
      undo();
      this.opts.kept.change({ drop: [sent.kept] });
    };
    // The chat stops expecting a run as soon as Pi says it handled the command, before a run that the command starts.
    const reply = agent
      .prompt({ id, text: message, ...(lead ? { lead } : {}), images, mode, busy: working, onHandled: handled })
      .then(async (d) => {
        if (isCommand) this.clearCommandHint();
        if (d.disposition === "handled") {
          // The command put Pi on another session (an extension's `ctx.newSession()`): the chat shows that one.
          // If another chat holds that session, the chat has stopped Pi and shows why instead (the "session" event).
          if (d.sessionChanged && this.adapter.alive) {
            await this.afterSessionChange();
            // The command started a run in the new session and didn't wait for it, so Pi still works.
            if (d.streaming && this.adapter.alive) {
              this.adoptRun();
              this.set({ phase: "working" });
            }
          }
          // An extension command answered without a run: no settle will send the next follow-up.
          this.drainHeld();
        }
        return { disposition: String(d.disposition) };
      });
    const exited = (e: unknown) => e instanceof AgentError && e.agentExited;
    // Any other `send` answers `pending` if the agent hasn't replied in SEND_REPLY_WAIT_MS.
    let answeredPending = false;
    let pendingTimer: ReturnType<typeof setTimeout> | undefined;
    const pending = new Promise<{ disposition: string }>((r) => {
      pendingTimer = setTimeout(() => {
        answeredPending = true;
        r({ disposition: "pending" });
      }, SEND_REPLY_WAIT_MS);
    });
    reply.catch((e) => {
      if (isCommand) this.clearCommandHint();
      if (this.ending && exited(e)) return;
      undo();
      opts.onRejected?.();
      // Its client got "pending", and no ID of its own to ask for it: it doesn't have the person's draft any more.
      if (args.own && !args.message && (answeredPending || exited(e))) this.returnToComposer([sent]);
      this.opts.kept.change({ drop: [sent.kept] }); // its client still has it, unless it has just gone back
      if (!exited(e)) {
        this.toast("error", errText(e));
        this.notice("error", `Pi rejected the message: ${errText(e)}`);
      }
    });
    // A client that gave an ID keeps the message until it is answered, so it waits for the agent.
    if (args.message)
      return reply.catch((e) => {
        if (exited(e)) return UNKNOWN;
        throw e;
      });
    // The agent exiting before it replies is reported by the exit notice, not as a failed send.
    const settled = reply
      .catch((e) => {
        if (exited(e)) return { disposition: "pending" };
        throw e;
      })
      .finally(() => clearTimeout(pendingTimer));
    return Promise.race([settled, pending]);
  }

  private async runBuiltin(name: string, rest: string): Promise<void> {
    switch (name) {
      case "compact":
        return this.compact(rest || undefined);
      case "name":
        if (!rest) throw new Error("Usage: /name <name>");
        return this.setName(rest);
      case "reload":
        return this.resume();
      case "model": {
        const m = /^([^/\s]+)\/(\S+)$/.exec(rest);
        if (m) return this.setModel(m[1]!, m[2]!);
        break;
      }
      case "thinking":
        if (rest) return this.setThinking(rest);
        break;
    }
    this.toast("info", `/${name} is a command of the app.`);
  }

  /**
   * Stops the run. The queued messages go back to their composers with the state, not with the answer: an answer
   * gets lost if the connection ends, and the messages would be lost with it.
   */
  async abort(): Promise<Record<string, never>> {
    this.dropAsked();
    // The held follow-ups first: none of them may start a run when this one settles.
    const held = this.takeHeld();
    if (!this.adapter.alive) {
      this.returnToComposer(held);
      this.publishQueue();
      return {};
    }
    // Its ids before `clear_queue`: the agent may report the emptied queue before it answers.
    const queue = this.agentQueue;
    const gen = this.generation;
    const cleared = await this.adapter.clearQueue();
    // If Pi was stopped meanwhile, stopAgent() has the messages that were in the queue.
    const gone = gen === this.generation ? this.forgetQueue(queue, cleared) : [];
    for (const m of gone) this.opts.messages.end(m.message, "lost");
    this.returnToComposer([...gone, ...held]);
    this.publishQueue();
    // Before the dialogs' cancels: a tool that waits on one then knows that the run was stopped, not its question skipped.
    if (this.busy || this.expectRun > 0) {
      this.runAborted = true;
      this.adapter.abort();
    }
    this.clearDialogs(true);
    return {};
  }

  // ---------------------------------------------------------------- the queue's rows

  /** Takes a queued message out of its lane: a held follow-up, or one the agent lets go of. Its text and images are returned. */
  private async takeQueued(id: string): Promise<Origin & { text: string; images: string[] }> {
    if (!id) throw new Error("Which message? Pass `message`: its id from state.queue");
    const i = this.held.findIndex((h) => h.id === id);
    if (i >= 0) {
      const [h] = this.held.splice(i, 1);
      this.publishQueue();
      return h!;
    }
    const q = this.agentQueue;
    const sent = this.unconfirmed.get(id);
    if (!sent || ![...q.steeringIds, ...q.followUpIds].includes(id))
      throw new Error("That message is no longer queued");
    if (!this.adapter.alive || !this.adapter.canRemoveQueued(id)) {
      throw new Error("Pi can't take back a message it already has: it gets it at its next step.");
    }
    if (!(await this.adapter.removeQueued(id))) throw new Error("Too late: Pi already took that message.");
    // Pi has ended meanwhile, and its queue with it: the message has ended as lost, and its text is in the composer already.
    if (!this.unconfirmed.delete(id)) throw new Error("That message is no longer queued");
    this.publishQueue();
    return sent;
  }

  /** queue_remove: the row's ×. */
  async queueRemove(id: string): Promise<Record<string, never>> {
    const m = await this.takeQueued(id);
    this.opts.kept.change({ drop: [m.kept] });
    this.opts.messages.end(m.message, "lost");
    if (m.answers) this.reopen();
    return {};
  }

  /** queue_edit: the message leaves the queue and goes to the composer of `view`, which asked. Sending it again queues it again. */
  async queueEdit(id: string, view?: string): Promise<Record<string, never>> {
    const queued = this.held.find((h) => h.id === id) ?? this.unconfirmed.get(id);
    if (hasEnvelope(queued))
      throw new Error(
        `${queued?.fromPlugin ? "A plugin" : "Another session"} sent this message, so you can only move or remove it.`,
      );
    if (queued?.answers) throw new Error("Remove this message to answer the question again.");
    const m = await this.takeQueued(id);
    this.opts.messages.end(m.message, "lost");
    this.returnToComposer([{ ...m, view: view ?? m.view }]);
    return {};
  }

  /** queue_move: the row's ⇄. A follow-up becomes a steer now; a steer the agent gives back waits for the run's end. */
  async queueMove(id: string, to: string): Promise<Record<string, never>> {
    if (to !== "steer" && to !== "followUp") throw new Error('queue_move needs `to`: "steer" or "followUp"');
    const inLane =
      to === "steer"
        ? this.agentQueue.steeringIds.includes(id)
        : this.held.some((h) => h.id === id) || this.agentQueue.followUpIds.includes(id);
    if (inLane) return {};
    const m = await this.takeQueued(id);
    const args = { ...originOf(m), text: m.text, images: m.images };
    // It has left its lane: rejected, it goes back to the composer, as a held follow-up does (drainHeld).
    const onRejected = () => {
      if (!this.ending) this.returnToComposer([m]);
    };
    // As a follow-up, it is held while working, and sent now if the run just ended.
    await this.send({ ...args, mode: to }, { onRejected }).catch((e) => {
      onRejected(); // also if it did not get as far as Pi
      throw e;
    });
    return {};
  }

  dialogAnswer(args: {
    dialog?: string;
    option?: unknown;
    value?: unknown;
    confirmed?: unknown;
    cancelled?: unknown;
  }): Record<string, never> | Promise<Record<string, never>> {
    const id = String(args.dialog ?? "");
    const q = this.asked.find((x) => x.id === id && x.answer === undefined);
    const d = q ?? this.dialogs.find((x) => x.id === id);
    if (!d) throw new Error("That dialog is no longer open");
    const agent = q ? null : this.requireAgent();
    let resp: AskAnswer;
    if (args.cancelled === true) resp = { cancelled: true };
    else if (d.method === "confirm") {
      if (typeof args.confirmed !== "boolean") throw new Error("confirm needs `confirmed: true|false`");
      resp = { confirmed: args.confirmed };
    } else if (d.method === "select") {
      const i = (d.options ?? []).findIndex((o) => o.id === args.option);
      if (i < 0) throw new Error("select needs `option`: an id from the dialog's `options`");
      resp = { value: this.dialogOptions.get(id)?.[i] ?? d.options![i]!.text };
    } else {
      if (typeof args.value !== "string") throw new Error(`${d.method} needs a string \`value\``);
      resp = { value: args.value };
    }
    if (q) {
      const text = "value" in resp ? resp.value : "confirmed" in resp ? (resp.confirmed ? "Yes" : "No") : "";
      return this.answerAsked(q, text.trim() || null);
    }
    agent!.answer(id, resp);
    this.removeDialog(id);
    return {};
  }

  ackEditorText(view: string): Record<string, never> {
    this.flush(); // the confirmation clears all of the view's text, so the view must have all of it
    this.changeEditorTexts((t) => t.ack(view));
    return {};
  }

  async models(): Promise<{ models: AgentModel[] }> {
    await this.afterStart();
    return { models: await this.requireAgent().listModels() };
  }

  async setModel(provider: string, id: string): Promise<void> {
    await this.afterStart();
    await this.requireAgent().setModel(provider, id);
    this.refreshStats();
  }

  async setThinking(level: string): Promise<void> {
    await this.afterStart();
    await this.requireAgent().setThinking(level);
  }

  async compact(instructions?: string): Promise<void> {
    await this.afterStart();
    const agent = this.requireAgent();
    if (this.runActive) throw new Error("Wait until Pi is done, or press Esc, before compacting.");
    // The agent may answer after the next compaction has started. The flag tells whether this request's compaction has ended.
    const request = { ended: false };
    this.compactRequests.push(request);
    agent
      .compact(instructions)
      .catch((e) => {
        if (request.ended) return;
        if (this.state.phase === "compacting") this.set({ phase: "idle" });
        this.drainHeld();
        this.toast("error", `Compaction failed: ${errText(e)}`);
        if (!this.compactionNotice) this.notice("error", `Compaction failed: ${errText(e)}`);
      })
      .finally(() => this.compactRequests.splice(this.compactRequests.indexOf(request), 1));
  }

  private async afterSessionChange(): Promise<void> {
    let events: NormalizedEvent[] = [];
    try {
      events = await this.requireAgent().history();
    } catch {}
    const t = this.newTimeline();
    t.load(this.historyWithSkills(events));
    this.replaceTimeline(t);
    if (!this.adapter.alive) return; // onExit(), or the request that stopped the agent, sets the phase
    this.changeEditorTexts((t) => t.clearExtensions());
    this.set({ usage: null, phase: "idle" });
    this.refreshCommands();
    this.refreshStats();
  }

  async setName(name: string): Promise<void> {
    await this.afterStart();
    await this.requireAgent().setName(name);
  }

  /** The sessions of this folder or of all folders (sessions.ts), for the app's list. */
  async sessions(a: Rec, view?: string): Promise<SessionList> {
    return this.catalog.list(a.scope === "all" ? "all" : "cwd", {
      query: typeof a.query === "string" ? a.query : "",
      refresh: a.refresh === true,
      view,
    });
  }

  async filesOp(query: string, limit?: number): Promise<{ files: string[] }> {
    return { files: await this.files.search(String(query ?? ""), typeof limit === "number" ? limit : 50) };
  }

  /** A click on a path in an answer that isn't a file as written: the files that it can mean. */
  async findFile(path: string): Promise<{ files: string[]; partial: boolean }> {
    const touched = this.timeline.items.flatMap((it) => touchedPath(it) ?? []).map((p) => agentPath(this.opts.cwd, p));
    return this.files.find(path, touched);
  }

  /** detach_image: the chip's ✕. A held or queued message that lists the image keeps it (a guard for other clients: protocol.md "Attachments"). */
  detachImage(path: string): Record<string, never> {
    if (![...this.held, ...this.unconfirmed.values()].some((m) => m.images.includes(path)))
      this.opts.attachments.remove(path);
    return {};
  }

  uploadImage(a: Rec): Uploaded {
    return this.opts.attachments.upload({
      image: String(a.image ?? ""),
      bytes: a.bytes,
      offset: a.offset,
      data: String(a.data ?? ""),
    });
  }

  /** A piece of an image of the timeline, by its item and position, or of an attachment by its name: a client cannot name any other file. */
  readImage(a: Rec): { data: string; bytes: number; type: string } {
    const offset = Number.isInteger(a.offset) && a.offset > 0 ? a.offset : 0;
    if (typeof a.attachment === "string")
      return readPiece(this.opts.attachments.named(a.attachment), offset, PIECE_BYTES);
    const it = this.timeline.get(String(a.item ?? ""));
    const files = (it?.kind === "tool" || it?.kind === "user" ? it.imageFiles : null) ?? [];
    const file = Number.isInteger(a.index) ? files[a.index] : undefined;
    if (!file) throw new Error("No such image in the timeline");
    return readPiece(file.path, offset, PIECE_BYTES);
  }

  toolOutput(a: Rec): { text: string } {
    const it = this.timeline.get(String(a.item ?? ""));
    if (it?.kind !== "tool") throw new Error("No such tool item");
    return { text: this.timeline.fullOutput.get(it.id) ?? it.output };
  }

  /** The page of items just before `before`, for a client that scrolls up. */
  history(a: Rec): Page {
    const at = this.timeline.items.findIndex((it) => it.id === a.before);
    if (at < 0) throw new Error("history needs `before`: the id of an item");
    const limit = typeof a.limit === "number" && a.limit >= 1 ? Math.floor(a.limit) : HISTORY_ITEMS;
    return this.page(at - 1, Math.min(limit, MAX_HISTORY_ITEMS));
  }

  /** Starts Pi again on the chat's session, which also checks again whether another process holds it. */
  async resume(): Promise<void> {
    this.start();
    await this.whenStarted();
  }

  async shutdown(): Promise<void> {
    for (const s of this.sinks) s.bye("shutdown");
    await this.stopAgent(true);
    this.opts.onShutdown?.();
  }

  /** The `op` dispatcher used by the server. `view`: the chat view that asks. */
  async op(name: string, a: Rec, view?: string): Promise<unknown> {
    if (name === "needs") {
      const now = this.needs();
      return { ...now, works: now.works || this.requests > 0 };
    }
    this.requests++;
    try {
      return await this.runOp(name, a, view);
    } finally {
      this.requests--;
    }
  }

  private async runOp(name: string, a: Rec, view?: string): Promise<unknown> {
    const otherSender = name === "send" && (a.source === "external" || typeof a.from === "string");
    if (view && !AUTOMATIC.has(name) && !otherSender) this.editorTexts.asked(view);
    switch (name) {
      case "send": {
        const from = typeof a.from === "string" ? a.from : undefined;
        const fromSession = sessionRef(a.fromSession, from);
        const fromPlugin = pluginRef(a.fromPlugin, from);
        const own = a.source !== "external" && !from; // the person's draft, not another sender's message
        const text = String(a.text ?? "");
        const images = Array.isArray(a.images) ? a.images.map(String) : [];
        const message = typeof a.message === "string" && a.message ? a.message : undefined;
        // Not under the message's ID, so that its sender can send it again once the person has written.
        if ((fromSession || fromPlugin) && this.state.refusesSessions && !(message && this.opts.messages.has(message)))
          throw new Error(
            `This session had ${MAX_RUNS_WITHOUT_PERSON} runs in a row without a message of the person. It takes messages of other sessions and plugins again once the person has written to it.`,
          );
        const send = () => {
          if (own) {
            this.opts.onOwnMessage?.();
            this.countRuns(0);
          }
          return this.send({
            text: a.text,
            images,
            mode: a.mode,
            source: own ? "composer" : "external",
            own,
            from,
            fromSession,
            fromPlugin,
            view: own ? view : undefined,
            message,
          });
        };
        return message ? this.opts.messages.once(message, send) : send();
      }
      case "abort":
        return this.abort();
      // `message`, not `id`: `id` is the request's own.
      case "queue_remove":
        return this.queueRemove(String(a.message ?? ""));
      case "queue_edit":
        return this.queueEdit(String(a.message ?? ""), view);
      case "queue_move":
        return this.queueMove(String(a.message ?? ""), String(a.to ?? ""));
      case "dialog_answer":
        return this.dialogAnswer(a);
      case "ack_editor_text":
        return view ? this.ackEditorText(view) : {};
      case "models":
        return this.models();
      case "set_favorite": {
        const { provider, modelId, favorite } = a;
        if (!provider || !modelId) throw new Error("set_favorite needs `provider` and `modelId`");
        if (typeof favorite !== "boolean") throw new Error("`favorite` must be true or false");
        await this.afterStart();
        return { models: await this.requireAgent().setFavorite({ provider, modelId, favorite }) };
      }
      case "set_model": {
        // `id` is the request's own id, so the model id is `modelId` (or `model: "provider/id"`).
        let provider = String(a.provider ?? "");
        let modelId = String(a.modelId ?? "");
        const m = typeof a.model === "string" ? /^([^/]+)\/(.+)$/.exec(a.model) : null;
        if (m) [provider, modelId] = [m[1]!, m[2]!];
        if (!provider || !modelId) throw new Error("set_model needs `provider` and `modelId`");
        await this.setModel(provider, modelId);
        return {};
      }
      case "set_thinking":
        await this.setThinking(String(a.level ?? ""));
        return {};
      case "compact":
        await this.compact(typeof a.instructions === "string" && a.instructions ? a.instructions : undefined);
        return {};
      case "set_name":
        await this.setName(String(a.name ?? ""));
        return {};
      case "sessions":
        return this.sessions(a, view);
      case "files":
        return this.filesOp(a.query, a.limit);
      case "find_file":
        return this.findFile(String(a.path ?? ""));
      case "attach_image":
        return this.opts.attachments.fromFile(String(a.path ?? ""));
      case "upload_image":
        return this.uploadImage(a);
      case "read_image":
        return this.readImage(a);
      case "detach_image":
        return this.detachImage(String(a.path ?? ""));
      case "history":
        return this.history(a);
      case "tool_output":
        return this.toolOutput(a);
      case "resume":
        await this.resume();
        return {};
      case "shutdown":
        setImmediate(() => void this.shutdown());
        return {};
    }
    throw new Error(`Unknown op: ${name}`);
  }
}
