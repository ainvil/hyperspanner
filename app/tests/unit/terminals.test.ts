import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { LinkEvents } from "../../src/main/link.ts";
import { Machines } from "../../src/main/machines.ts";
import type { AppEvent, TerminalRecord } from "../../src/shared/api.ts";
import { random } from "./random.ts";

// biome-ignore lint/suspicious/noExplicitAny: records of every kind
type Rec = Record<string, any>;

/** A runner with terminals, which answers as runner/docs/protocol.md says. The test moves each record along. */
class Runner {
  up = false;
  terminals = ["one", "two"];
  /** The number of each terminal's current connection to the app. */
  attached = new Map<string, number>();
  /** What the terminals got. */
  input: string[] = [];
  asked: Rec[] = [];
  /** A runner from before the terminals. */
  old = false;
  private connections = 0;
  private events: LinkEvents | undefined;
  private toApp: object[] = [];
  private toRunner: Rec[] = [];

  link = (events: LinkEvents) => {
    this.events = events;
    return {
      start: () => {},
      stop: () => {},
      hurry: () => {},
      send: (rec: object) => void (this.up && this.toRunner.push(rec)),
    };
  };

  connect(): void {
    this.up = true;
    this.toApp = [{ rec: { t: "welcome", v: 2 } }, { rec: { t: "sessions", sessions: [] } }];
    this.list();
  }

  cut(state: "connecting" | "asleep" = "connecting"): void {
    this.up = false;
    this.toApp = [];
    this.toRunner = [];
    this.attached.clear();
    if (state === "asleep") this.terminals = [];
    this.events?.down(state === "asleep" ? { state } : { state, error: "cut" });
  }

  get wakes(): boolean {
    return this.events?.wakes() ?? false;
  }

  list(): void {
    if (this.old) return;
    const created = "2027-01-01T10:00:00Z";
    const terminals = this.terminals.map((id) => ({ id, folder: "/home/a", created }));
    this.toApp.push({ rec: { t: "terminals", terminals } });
  }

  /** The connection to the terminal's process ends. `ends`: the process too. */
  lose(id: string, ends: boolean): void {
    if (ends) this.terminals = this.terminals.filter((other) => other !== id);
    if (ends) this.list();
    if (this.attached.delete(id)) this.toApp.push({ rec: { t: "detached", terminal: id } });
  }

  step(fromApp: boolean): boolean {
    if (!fromApp) {
      const rec = this.toApp.shift();
      if (rec) this.events?.record(rec);
      return !!rec;
    }
    const line = this.toRunner.shift();
    if (!line) return false;
    const { terminal, rec } = line;
    if (terminal) {
      if (!this.attached.has(terminal)) this.toApp.push({ rec: { t: "detached", terminal } });
      else if (rec.t === "input") this.input.push(rec.text);
      return true;
    }
    this.asked.push(rec);
    const there = this.terminals.includes(rec.terminal);
    let ok = !this.old;
    if (rec.op === "open_terminal" && ok && !there) this.terminals.push(rec.terminal);
    if (rec.op === "open_terminal") this.list();
    if (rec.op === "detach_terminal") this.attached.delete(rec.terminal);
    if (rec.op === "attach_terminal") {
      ok = there;
      const connection = ++this.connections;
      if (ok) this.attached.set(rec.terminal, connection);
      const data = Buffer.from(String(connection)).toString("base64");
      if (ok) this.toApp.push({ terminal: rec.terminal, rec: { t: "output", reset: true, data } });
    }
    this.toApp.push({ rec: { t: "res", id: rec.id, ok, error: "there is no such session" } });
    return true;
  }
}

let dir: string;
beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), "hs-terminals-"));
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
  rmSync(dir, { recursive: true });
});

function setUp(runner = new Runner()) {
  const events: AppEvent[] = [];
  const emit = (event: AppEvent) => void events.push(event);
  const none = async () => ({ sessions: [], archived: [] });
  const machines = new Machines(join(dir, "outbox.json"), (_id, e) => runner.link(e), emit, "https://hs.example", none);
  const settle = async () => {
    for (let quiet = 0; quiet < 3; ) {
      const moved = runner.step(true) || runner.step(false);
      await vi.advanceTimersByTimeAsync(moved ? 0 : 1000);
      quiet = moved ? 0 : quiet + 1;
    }
  };
  const update = () => machines.update([{ id: "m", name: "m" }]);
  return { runner, machines, events, settle, update };
}

const records = (events: AppEvent[], terminal: string): TerminalRecord[] =>
  events.flatMap((e) => (e.type === "terminal" && e.terminal === terminal ? [e.rec] : []));

test("random cuts, ends and changes of the window: each view gets the output from the beginning, and no other terminal is attached", async () => {
  for (let seed = 1; seed <= 200; seed++) {
    const pick = random(seed);
    const { runner, machines, events, settle, update } = setUp();
    /** The terminals in the window, and how many events there were when it began to show each. */
    const shown = new Map<string, number>();
    if (pick(2)) update();
    for (let i = 0; i < 60; i++) {
      const name = ["one", "two"][pick(2)] as string;
      const what = pick(12);
      if (what === 0) update();
      else if (what === 1) runner.up ? runner.cut() : runner.connect();
      else if (what === 2) runner.lose(name, pick(4) === 0);
      else if (what === 3 && shown.delete(name)) machines.showTerminal(`m/${name}`, false);
      else if (what === 4) {
        // Another view can take over, and then the window does not say that the first one has gone.
        machines.showTerminal(`m/${name}`, true);
        shown.set(name, events.length);
      } else {
        runner.step(pick(2) === 0);
        await vi.advanceTimersByTimeAsync(pick(5) ? 0 : 400);
      }
    }
    update();
    if (!runner.up) runner.connect();
    await settle();
    const expected = runner.terminals.filter((id) => shown.has(id));
    expect([...runner.attached.keys()].sort(), `seed ${seed}`).toEqual(expected.sort());
    for (const id of expected) {
      const last = records(events.slice(shown.get(id)), `m/${id}`).at(-1);
      const text = last?.t === "output" && Buffer.from(last.data).toString();
      expect(text, `seed ${seed}`).toBe(String(runner.attached.get(id)));
    }
  }
});

test("what the person types without a connection is lost, and a long text arrives whole", async () => {
  const { runner, machines, settle, update } = setUp();
  update();
  machines.showTerminal("m/one", true);
  machines.toTerminal("m/one", { t: "input", text: "early" });
  runner.connect();
  await settle();
  const text = `${"x".repeat(32 * 1024 - 1)}${"😀".repeat(40_000)}`;
  machines.toTerminal("m/one", { t: "input", text });
  await settle();
  expect(runner.input.length).toBeGreaterThan(1);
  for (const part of runner.input) expect(Buffer.from(part).toString()).toBe(part); // no half of a character
  expect(runner.input.join("")).toBe(text);
  runner.cut();
  machines.toTerminal("m/one", { t: "input", text: "late" });
  runner.connect();
  await settle();
  expect(runner.input.join("")).toBe(text);
});

test("opening a terminal wakes the machine, once, and its sleep ends all of them", async () => {
  const { runner, machines, events, settle, update } = setUp();
  update();
  runner.connect();
  await settle();
  runner.cut("asleep");
  const list = () => events.findLast((e) => e.type === "terminals");
  expect(list()).toEqual({ type: "terminals", terminals: { m: [] } });
  expect(runner.wakes).toBe(false);
  const opened = machines.openTerminal({ machine: "m", folder: "~" });
  expect(runner.wakes).toBe(true);
  runner.connect();
  runner.step(false); // the request goes out, and the connection ends before the answer
  runner.step(true);
  runner.cut();
  runner.connect();
  await settle();
  const id = await opened;
  expect(runner.terminals).toEqual([id.replace("m/", "")]);
  expect(list()).toMatchObject({ terminals: { m: [{ id, machine: "m" }] } });
  expect(runner.wakes).toBe(false);
});

test("a runner from before the terminals says so in words for the person", async () => {
  const runner = new Runner();
  runner.old = true;
  const { machines, settle, update } = setUp(runner);
  update();
  runner.connect();
  const opened = machines.openTerminal({ machine: "m", folder: "~" });
  const failed = expect(opened).rejects.toThrow("The runner on this machine has no terminals yet.");
  await settle();
  await failed;
});
