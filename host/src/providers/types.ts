// What the host core and Pi's adapter (pi/adapter.ts) tell each other.
//
// The adapter spawns and talks to Pi, turns Pi's records into NormalizedEvents,
// and carries out commands. The core owns everything a user sees: phase and
// settle, items, coalescing, images on disk, the registry, session locks and
// the built-in slash commands.
import type { NoticeItem, StopReason, ToolDetail, Usage, UserSource } from "../timeline.ts";

export type { StopReason, ToolDetail, Usage, UserSource };

/** Base64 image content, as it arrives from the agent. The core saves it to a file. */
export type ImageBlock = { data: string; mimeType: string };

/**
 * A skill a user message invokes (skill.ts). `command`: what the person
 * types to run it again, without the slash (Pi "skill:name"). `path`: its
 * SKILL.md. `body`: what the agent got, when known.
 */
export type SkillRef = { name: string; command: string; path?: string; body?: string };

/**
 * The skills a message starts with, split once by the core (skill.ts)
 * from the chat's skill commands: in order, each once, then `rest`. The
 * adapter only says them Pi's way (its blocks).
 */
export type SkillLead = { skills: SkillRef[]; rest: string };

export type ModelInfo = {
  provider: string;
  id: string;
  name: string;
  reasoning: boolean;
  contextWindow: number | null;
  input: string[];
};

// ---------------------------------------------------------------- asks

/**
 * An extension's dialog.
 * The core strips the ANSI from its texts before the chat gets them.
 * A select answers `value`: the option as it is in `options`, with its ANSI.
 * A confirm answers `confirmed`, an input and an editor `value`.
 * At `timeoutAt`, the agent resolves the ask itself, and the core drops it.
 */
export type Ask = {
  id: string;
  kind: "select" | "confirm" | "input" | "editor";
  title: string;
  message?: string;
  options?: string[];
  placeholder?: string;
  prefill?: string;
  timeoutAt?: number;
};

/** The core validates an answer against its ask before passing it on. */
export type AskAnswer = { cancelled: true } | { confirmed: boolean } | { value: string };

// ---------------------------------------------------------------- events

/** A block of a finished assistant message, at its content index. */
export type AssistantBlock =
  | { type: "text"; text: string }
  | { type: "thinking"; text: string }
  | { type: "toolCall"; callId: string; name: string; args: unknown };

/** `ts`: when it happened (history replay); live events use the time they arrive. */
type Common = { ts?: number };

export type NormalizedEvent = Common &
  // ---- run
  /** A run began. The core decides whether it was prompted or autonomous. */
  (
    | { type: "run_started" }
    /** The run is over: nothing is running or queued. */
    | { type: "run_settled"; aborted: boolean }
    /** The agent will never echo these messages of the host (`prompt`'s `id`s), such as one whose run was stopped first. */
    | { type: "messages_dropped"; ids: string[] }
    /** Why an autonomous run started ("Started by …"); shown once per run. */
    | { type: "run_cause"; text: string }
    /** One model turn inside the run ended (the core refreshes usage). */
    | { type: "turn_end" }
    /** `steeringIds`/`followUpIds`, aligned with the texts: the host's message id of each (`prompt`'s `id`), null = not the host's. */
    | {
        type: "queue_changed";
        steering: string[];
        followUp: string[];
        steeringIds: (string | null)[];
        followUpIds: (string | null)[];
      }
    /**
     * The agent did something. Emit one per agent record that isn't UI-only
     * (dialogs, statuses, notifications): the core's hung-command hint counts them.
     */
    | { type: "heartbeat" }

    // ---- messages
    /**
     * A user message the agent accepted. `clientId` is the host's message id
     * (`prompt`'s `id`) when it is the echo of one the host sent: the core
     * confirms that message's item. Without `clientId` or `source` an extension
     * sent it: `from` says so ("an extension": a card, not the person's).
     * With both, the echo was too large to read: the core only learns that
     * the agent has taken the message.
     * `skills`: the skills it invokes, in order, when the adapter knows them;
     * `text` is then only what the person wrote after them. Without them the
     * core checks `text` itself.
     */
    | {
        type: "user_message";
        text: string;
        images: number;
        imageBlocks?: ImageBlock[];
        source?: UserSource;
        from?: string;
        clientId?: string;
        skills?: SkillRef[];
      }
    /** Custom (extension) message, shown as its own item. */
    | { type: "custom"; customType: string; text: string }
    | { type: "assistant_start" }
    | { type: "assistant_block_start"; index: number; kind: "text" | "thinking" }
    | { type: "assistant_delta"; index: number; kind: "text" | "thinking"; delta: string }
    /** `text`, when given, replaces what streamed. */
    | { type: "assistant_block_end"; index: number; kind: "text" | "thinking"; text?: string }
    /**
     * One assistant message (one model call) is complete. `content` is
     * authoritative, indexed like the deltas (null = a block with nothing to
     * show). `model` is "provider/id".
     */
    | {
        type: "assistant_end";
        content: (AssistantBlock | null)[];
        stopReason?: StopReason;
        error?: string;
        model?: string;
        usage?: Usage;
        durationMs?: number;
      }

    // ---- tools
    /** A tool call is being written by the model (`index` = its content index). */
    | { type: "tool_call_start"; index: number; callId: string; name: string }
    | { type: "tool_call_delta"; index: number; delta: string }
    /** The call is complete; not running yet. */
    | { type: "tool_call"; index?: number; callId: string; name: string; args: unknown }
    | { type: "tool_started"; callId: string; name: string; args?: unknown }
    /** `output` is the whole output so far, not a delta. */
    | { type: "tool_progress"; callId: string; name: string; args?: unknown; output?: string }
    /**
     * `result` is the agent's native result, read by the tool classifier
     * (exit codes, diffs). `lostBytes`: the result was too large to receive.
     */
    | {
        type: "tool_ended";
        callId: string;
        name: string;
        args?: unknown;
        isError: boolean;
        output: string;
        images?: ImageBlock[];
        result?: unknown;
        durationMs?: number;
        lostBytes?: number;
      }

    // ---- asks
    | { type: "ask"; ask: Ask }

    // ---- decoration
    /** `text: null` removes it. */
    | { type: "status"; key: string; text: string | null }
    | {
        type: "widget";
        key: string;
        placement: "aboveEditor" | "belowEditor";
        lines: string[] | null;
      }
    | { type: "title"; text: string | null }
    /** How many subagents and background processes of the session run now. */
    | { type: "running"; subagents: number; processes: number }
    /** The old session's extensions have ended: every status, every widget, the title and every open ask go. What the new session's have set and asked comes after it. */
    | { type: "extension_ui_cleared" }
    | { type: "editor_text"; text: string | null }
    /** `once: "run"`: at most one such notice per run. `summary`: Markdown that the notice opens to. */
    | {
        type: "notice";
        level: NoticeItem["level"];
        source: NoticeItem["source"];
        text: string;
        summary?: string;
        once?: "run";
      }

    // ---- session
    /** Omitted fields are unchanged. `file` is what the session lock uses. */
    | { type: "session"; file?: string | null; name?: string | null }
    | { type: "model"; model: ModelInfo }
    /** The model's thinking levels, lowest first; [] = it has none. */
    | { type: "thinking_levels"; levels: string[] }
    | { type: "thinking"; level: string }
    | { type: "version"; version: string | null }
    | { type: "compaction"; phase: "start"; reason: "manual" | "overflow" | "auto" }
    /** `summary`: what the agent wrote in place of the older messages, as Markdown. The agent's `error` is a message for the user that says the compaction failed, as "Compaction failed: Nothing to compact". */
    | {
        type: "compaction";
        phase: "end";
        outcome: "done" | "aborted" | "failed";
        tokensBefore?: number;
        tokensAfter?: number;
        summary?: string;
        error?: string;
      }
    | { type: "retry"; phase: "start"; attempt: number; maxAttempts: number | null; delayMs: number; error: string }
    | { type: "retry"; phase: "end"; success: boolean; attempt: number | null; error?: string }

    // ---- lifecycle
    /** The agent process is gone. Reported once; not after `dispose`. */
    | {
        type: "exited";
        code: number | null;
        signal: string | null;
        stderrTail: string;
        spawnError?: string;
        command: string;
      }
  );

export type EventOf<T extends NormalizedEvent["type"]> = Extract<NormalizedEvent, { type: T }>;

// ---------------------------------------------------------------- commands

export type PromptMode = "auto" | "steer" | "followUp";

/**
 * What `prompt` sends. `id`: the host's id for this message; the adapter puts
 * it on the message's echo (`user_message.clientId`) and queue entries. `text`:
 * the message as typed (its skills as leading `/command`s). `lead`: those
 * skills and the rest, when it starts with any; the adapter sends them from
 * this, never by splitting `text` again. `onHandled`: the adapter calls it
 * when the agent answers "handled", before it emits any event that came
 * after that answer. So a run that the command starts reaches the core as
 * a run the host did not start.
 */
export type Prompt = {
  id: string;
  text: string;
  lead?: SkillLead;
  images: ImageBlock[];
  mode: PromptMode;
  busy: boolean;
  onHandled?: () => void;
};

/**
 * "started": a run begins; "handled": the agent answered without a run (a
 * local command); "queued": it waits for the current run.
 */
export type Disposition = "started" | "handled" | "queued" | (string & {});

export type AgentCommand = { name: string; description: string; source: "extension" | "prompt" | "skill" };
export type AgentModel = { provider: string; id: string; name: string; reasoning: boolean; enabled: boolean };
/** A saved session. `cwd`: the folder it ran in (null when the agent doesn't say). */
export type SessionInfo = {
  path: string;
  name: string | null;
  firstMessage: string;
  modified: number;
  messageCount: number;
  cwd: string | null;
};
/** What a session's file holds. `messages`: the person's (as typed) and the agent's texts, oldest first, which /resume searches. */
export type SessionContent = { info: SessionInfo; messages: string[] };
/** Which sessions /resume lists: this chat's folder, or every folder (Pi's Tab in its own picker). */
export type SessionScope = "cwd" | "all";
/**
 * Where /resume's sessions come from (the core lists and searches them: sessions.ts):
 * session files, which the core reads with `describe` (synchronous, one file at a
 * time; it keeps the result until the file's size or mtime changes, or the list has gone unused for a while). `current`: the
 * session open now, null before one.
 */
export type SessionSource = {
  files(current: string | null, scope: SessionScope): string[];
  describe(path: string): SessionContent | null;
  /** How many bytes the session has so far, for `Handed`. */
  size(path: string): number;
  /** Whether the agent has taken each of these messages, oldest first. The agent that got them has ended. */
  took(handed: Handed[]): Took[];
};
/** A message that went to the agent: its text, what follows its skills, and the session with the size that it had then. */
export type Handed = { text: string; rest?: string; session: string | null; at: number };
/** "unknown": there is no session to look in, or it has a message with another text, which can be this one. */
export type Took = "yes" | "no" | "unknown";
export type UsageInfo = {
  contextTokens: number | null;
  contextWindow: number | null;
  percent: number | null;
  cost: number | null;
};

/** Errors from commands. `agentExited`: the agent went away before answering (the exit is reported separately). */
export class AgentError extends Error {
  agentExited: boolean;
  constructor(message: string, agentExited = false) {
    super(message);
    this.agentExited = agentExited;
  }
}

/** What the core lets the adapter see. Bound to one `start`: events from an older process are dropped. */
export interface AdapterHost {
  emit(ev: NormalizedEvent): void;
  log(msg: string): void;
  /** A run is active (run_started seen, not settled). */
  readonly running: boolean;
  /** The core's phase is "working" (a run is active or one is expected). */
  readonly working: boolean;
}

export type StartInfo = {
  /** Pi is mid-run already (an extension started a run as Pi started). */
  streaming: boolean;
  /** The session has messages to load with `history()`. */
  hasHistory: boolean;
};

/** The folder of a plugin with skills, extensions and prompts for the agent, in the layout of a pi package. */
export type AgentPart = { plugin: string; folder: string };

export type AdapterOptions = {
  cwd: string;
  /** Where the agent can find this chat's host. */
  registry: { chat: string; stateDir: string };
  /** The runner's program, which gives the agent the tools that manage other sessions. Without it, the agent has none. */
  runner?: string;
  /** The agent's command (`pi`, or a test double). */
  command: string;
  /** Extra arguments for the agent (after `--` on the host's command line). */
  args: string[];
};
