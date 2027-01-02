import { Autocomplete } from "@base-ui/react/autocomplete";
import { Dialog } from "@base-ui/react/dialog";
import { useEffect, useRef, useState } from "react";
import type { SavedList, SavedSession } from "../../shared/api.ts";
import { machineProblem } from "../ConnectionBar.tsx";
import { openSession, report, select, setResuming, startSession, useApp } from "../store.ts";
import { MachineSelect, useChosenMachine } from "./MachineSelect.tsx";
import { folderName, savedTime } from "./names.ts";

/** The list of all of pi's sessions on one machine. The person searches it, and opens one. */
export function Resume() {
  const open = useApp((s) => s.resuming);
  // Where the keyboard goes when the list closes: to the button if the person opened the list with it and chose nothing,
  // and else to the chat.
  const toButton = useRef(false);
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(open) => {
        if (open) toButton.current = true;
        setResuming(open);
      }}
    >
      <Dialog.Trigger className="button">Resume…</Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="backdrop" />
        <Dialog.Popup
          className="dialog resume"
          finalFocus={() => {
            const button = toButton.current;
            toButton.current = false; // the command /resume opens the list without the button
            return (!button && document.querySelector<HTMLElement>(".composer-text, .stopped button")) || true;
          }}
        >
          <Dialog.Title className="dialog-title">Resume a session</Dialog.Title>
          <SavedSessions
            onResumed={() => {
              toButton.current = false;
              setResuming(false);
            }}
          />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function SavedSessions({ onResumed }: { onResumed: () => void }) {
  const [query, setQuery] = useState("");
  const [machine, setMachine] = useChosenMachine();
  const { answer, error } = useSavedSessions(machine?.id, query);
  const list = answer?.list;
  const connected = machine?.connection.state === "connected";
  const sessions = useApp((s) => s.sessions);
  /** The session that goes on in this file. Two machines can have files with the same path. */
  const sessionOf = (saved: SavedSession) => sessions?.find((s) => s.machine === machine?.id && s.file === saved.path);
  const [starting, setStarting] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const shown = useRef(true);
  const asked = useRef(machine?.id);
  asked.current = machine?.id;
  useEffect(() => {
    shown.current = true;
    return () => {
      shown.current = false;
    };
  }, []);

  const resume = async (saved: SavedSession) => {
    if (starting || !connected) return;
    setStarting(saved.path);
    setFailed(null);
    const known = sessionOf(saved);
    const wanted = () => shown.current && asked.current === machine.id;
    try {
      if (!known) await startSession(saved.cwd ?? "", machine.id, saved.path, wanted);
      else if (!known.running) await openSession(known.id);
      if (!wanted()) return; // the person went on with something else
      if (known) select(known.id);
      onResumed();
    } catch (e) {
      if (!wanted()) return report(e);
      setFailed((e as Error).message);
      setStarting(null);
    }
  };

  // Enter is for what the typed words find, also if that is still on its way.
  const entered = useRef<string | null>(null);
  const settled = answer?.query === query && !answer.list.loading;
  const choose = (machine: string) => {
    setMachine(machine);
    entered.current = null;
    setStarting(null);
    setFailed(null);
  };
  // biome-ignore lint/correctness/useExhaustiveDependencies(resume): a new function each time
  useEffect(() => {
    if (!settled || entered.current !== query) return;
    entered.current = null;
    const first = list?.sessions[0];
    if (first) void resume(first);
  }, [settled, query, list]);

  const problem = failed ?? error;
  const search = (
    <Autocomplete.Root
      inline
      open
      mode="none"
      items={list?.sessions ?? []}
      autoHighlight="always"
      keepHighlight
      itemToStringValue={(s: SavedSession) => s.path}
      value={query}
      onValueChange={(value, { reason }) => {
        if (reason === "item-press") return; // the item's text is not a search
        setQuery(value);
        entered.current = null;
        setFailed(null);
      }}
    >
      <Autocomplete.Input
        className="input"
        placeholder="Search by words from the title, the messages or the folder"
        aria-label="Search the sessions"
        spellCheck={false}
        autoFocus
        onKeyDown={(e) => {
          if (e.key !== "Enter" || answer?.query === query) return;
          e.preventBaseUIHandler(); // it would open a row of the search before
          if (query.trim()) entered.current = query;
        }}
      />
      {problem && (
        <p className="error" role="alert">
          {problem}
        </p>
      )}
      <Autocomplete.List className="saved-sessions">
        {(saved: SavedSession) => (
          <Autocomplete.Item
            key={saved.path}
            value={saved}
            className="saved-session"
            onClick={() => void resume(saved)}
            aria-busy={starting === saved.path || undefined}
          >
            <span className="saved-title">{saved.name || saved.firstMessage || "No text"}</span>
            <span className="saved-time">{savedTime(saved.modified)}</span>
            {saved.match && (
              <span className="saved-match">
                {saved.match.map((part, i) =>
                  // biome-ignore lint/suspicious/noArrayIndexKey: the parts of a text have no other name
                  part.hit ? <mark key={i}>{part.text}</mark> : part.text,
                )}
              </span>
            )}
            <span className="saved-folder" title={saved.cwd ?? undefined}>
              {folderName(saved.cwd ?? "")}
            </span>
            <span className="saved-state">
              {starting === saved.path ? "Opening…" : sessionOf(saved) ? "In your list" : ""}
            </span>
          </Autocomplete.Item>
        )}
      </Autocomplete.List>
      <p className="saved-status" role="status">
        {connected ? list && statusOf(list, query) : machine && machineProblem(machine)}
        {connected && !list && !error && "Reading the sessions…"}
        {machine?.connection.state === "asleep" && (
          <button
            type="button"
            className="button small"
            onClick={() => void window.hyperspanner.startMachine(machine.id).catch(report)}
          >
            Wake it now
          </button>
        )}
      </p>
    </Autocomplete.Root>
  );
  return (
    <>
      <MachineSelect machine={machine} onChoose={choose} />
      {search}
    </>
  );
}

const number = new Intl.NumberFormat();

function statusOf({ sessions, total, loading }: SavedList, query: string): string {
  if (loading) return `Reading the sessions: ${number.format(loading.done)} of ${number.format(loading.total)}`;
  if (total === 0) return query.trim() ? "No session has all of these words." : "Pi has no saved sessions yet.";
  if (total > sessions.length)
    return `The first ${sessions.length} of ${number.format(total)} sessions. Add a word to narrow them down.`;
  return total === 1 ? "1 session" : `${number.format(total)} sessions`;
}

/** A person who types asks at each key: this waits for a short pause. */
const TYPING_MS = 80;
/** While the machine still reads the sessions, the app asks again for what it has. */
const AGAIN_MS = 300;

type Answer = { machine: string; query: string; list: SavedList };

/** `answer`: the last one of this machine. */
function useSavedSessions(machine: string | undefined, query: string): { answer: Answer | null; error: string | null } {
  const [answer, setAnswer] = useState<Answer | null>(null);
  const [error, setError] = useState<string | null>(null);
  const opened = useRef(false);

  useEffect(() => {
    opened.current = false;
    setError(null);
    if (machine) return () => void window.hyperspanner.closeSavedSessions(machine);
  }, [machine]);

  useEffect(() => {
    let current = true;
    let timer: ReturnType<typeof setTimeout>;
    const ask = async () => {
      if (!machine) return;
      const refresh = !opened.current;
      opened.current = true;
      try {
        const list = await window.hyperspanner.savedSessions(machine, query, refresh);
        if (!current) return;
        setAnswer({ machine, query, list });
        setError(null);
        if (list.loading) timer = setTimeout(ask, AGAIN_MS);
      } catch (e) {
        if (current) setError((e as Error).message);
      }
    };
    timer = setTimeout(ask, opened.current ? TYPING_MS : 0);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [machine, query]);
  return { answer: answer?.machine === machine ? answer : null, error };
}
