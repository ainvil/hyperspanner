import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { Client } from "../../src/main/client.ts";
import type { LinkEvents } from "../../src/main/link.ts";
import type { AppEvent, Message } from "../../src/shared/api.ts";
import { random } from "./random.ts";

// biome-ignore lint/suspicious/noExplicitAny: records of every kind
type Rec = Record<string, any>;

/** A runner with the hosts of two sessions, which answer as the protocols say. The test moves each record along. */
class Machine {
  /** What pi got, by session. */
  got: Record<string, string[]> = { one: [], two: [] };
  running: Record<string, boolean> = { one: true, two: true };
  version = 1;
  hostVersion = 1;
  up = false;
  private events: LinkEvents | undefined;
  private toApp: object[] = [];
  private toRunner: Rec[] = [];
  private attached = new Set<string>();
  private greeted = new Set<string>();
  private answers = new Map<string, object>();

  link = (events: LinkEvents) => {
    this.events = events;
    return { start: () => {}, stop: () => {}, send: (rec: object) => void (this.up && this.toRunner.push(rec)) };
  };

  connect(): void {
    this.up = true;
    this.toApp = [{ rec: { t: "welcome", v: this.version } }];
    this.list();
  }

  /** The records that are on their way get lost. */
  cut(): void {
    this.up = false;
    this.toApp = [];
    this.toRunner = [];
    this.attached.clear();
    this.greeted.clear();
    this.events?.down("cut");
  }

  list(): void {
    const sessions = Object.entries(this.running).map(([id, running]) => ({ id, folder: "/x", open: true, running }));
    if (this.up) this.toApp.push({ rec: { t: "sessions", sessions } });
  }

  end(session: string): void {
    this.running[session] = false;
    this.greeted.delete(session);
    if (this.attached.delete(session)) this.toApp.push({ rec: { t: "detached", session } });
    this.list();
  }

  /** Moves one record along. False if there is none. */
  step(fromApp: boolean): boolean {
    if (!fromApp) {
      const rec = this.toApp.shift();
      if (rec) this.events?.record(rec);
      return !!rec;
    }
    const line = this.toRunner.shift();
    if (line) line.session ? this.host(line.session, line.rec) : this.runner(line.rec);
    return !!line;
  }

  private runner(rec: Rec): void {
    const ok = rec.op !== "attach" || this.running[rec.session];
    if (rec.op === "detach" || rec.op === "attach") this.greeted.delete(rec.session);
    if (rec.op === "detach") this.attached.delete(rec.session);
    if (rec.op === "attach" && ok) this.attached.add(rec.session);
    this.toApp.push({ rec: { t: "res", id: rec.id, ok, error: "no host" } });
  }

  private host(session: string, rec: Rec): void {
    if (!this.attached.has(session)) return void this.toApp.push({ rec: { t: "detached", session } });
    const reply = (r: object) => this.toApp.push({ session, rec: r });
    if (rec.t === "hello") {
      if (rec.v !== this.hostVersion) {
        reply({ t: "refused", reason: "another version" });
        this.attached.delete(session);
        return void this.toApp.push({ rec: { t: "detached", session } });
      }
      this.greeted.add(session);
      reply({ t: "welcome", host: { pid: 1, startedAt: 1 } });
      return void reply({ t: "snapshot", seq: 1, state: {}, items: [], hasOlder: false });
    }
    if (!this.greeted.has(session)) throw new Error("a request before hello");
    if (rec.op !== "send") return void reply({ t: "res", id: rec.id, ok: true, data: { op: rec.op } });
    let answer = this.answers.get(rec.message);
    if (!answer) {
      this.got[session]?.push(rec.text);
      if (rec.text === "bad") answer = { ok: false, error: "Pi says no" };
      else answer = { ok: true, data: { disposition: rec.text === "lost" ? "unknown" : "started" } };
      this.answers.set(rec.message, answer);
    }
    reply({ t: "res", id: rec.id, ...answer });
  }
}

let dir: string;
beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), "hs-client-"));
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
  rmSync(dir, { recursive: true });
});

function setUp(machine = new Machine()) {
  const events: AppEvent[] = [];
  const file = join(dir, "outbox.json");
  const client = new Client(file, machine.link, (e) => events.push(e), "the install command");
  const outbox = (): Message[] => (existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : []);
  /** Until nothing is on its way, and no timer brings anything new. */
  const settle = async () => {
    for (let quiet = 0; quiet < 3; ) {
      const moved = machine.step(true) || machine.step(false);
      await vi.advanceTimersByTimeAsync(moved ? 0 : 1000);
      quiet = moved ? 0 : quiet + 1;
    }
  };
  return { machine, client, events, outbox, file, settle };
}

test("random cuts, crashes, restarts of the app and changes of the session: pi gets each message once", {
  timeout: 60_000,
}, async () => {
  for (let seed = 0; seed < 100; seed++) {
    const below = random(seed);
    const machine = new Machine();
    let { client, settle, outbox, file } = setUp(machine);
    const sent: Record<string, string[]> = { one: [], two: [] };
    const session = () => (below(2) ? "one" : "two");
    for (let step = 0; step < 120; step++) {
      const what = below(24);
      if (what === 0 && machine.up) machine.cut();
      else if (what <= 2 && !machine.up) machine.connect();
      else if (what === 3) client.select(session());
      else if (what === 4) {
        const to = session();
        sent[to]?.push(`${step}`);
        client.send(to, `${step}`);
      } else if (what === 5) machine.end(session());
      else if (what === 6) {
        machine.running = { one: true, two: true };
        machine.list();
      } else if (what === 7) client.windowReady();
      else if (what === 8) {
        if (machine.up) machine.cut();
        ({ client, settle } = setUp(machine));
      } else machine.step(below(2) === 0);
      await vi.advanceTimersByTimeAsync(below(4) * 200);
    }
    machine.running = { one: true, two: true };
    if (machine.up) machine.list();
    else machine.connect();
    await settle();
    expect(outbox(), `seed ${seed}`).toEqual([]);
    expect(machine.got, `seed ${seed}`).toEqual(sent);
    rmSync(file, { force: true });
  }
});

test("a message that failed or may be lost stays until the person decides, and goes out with a new ID", async () => {
  const { machine, client, outbox, settle } = setUp();
  machine.connect();
  await settle();
  client.send("one", "bad");
  client.send("one", "lost");
  await settle();
  expect(outbox()).toMatchObject([{ state: "failed", error: "Pi says no" }, { state: "unknown" }]);
  machine.cut();
  machine.connect();
  await settle();
  expect(machine.got.one).toEqual(["bad", "lost"]);
  const [bad, lost] = outbox();
  client.discard(bad?.id ?? "");
  client.sendAgain(lost?.id ?? "");
  await settle();
  expect(machine.got.one).toEqual(["bad", "lost", "lost"]);
  expect(outbox()).toHaveLength(1);
});

test("a request to the runner without an answer goes out again on the next connection", async () => {
  const { machine, client, settle } = setUp();
  let done = false;
  void client.sessionOp("start", "new", "/x").then(() => {
    done = true;
  });
  machine.connect();
  machine.step(false);
  machine.cut();
  await settle();
  expect(done).toBe(false);
  machine.connect();
  await settle();
  expect(done).toBe(true);
});

test("a host of another version is named once, until it has ended", async () => {
  const { machine, client, events, settle } = setUp();
  machine.hostVersion = 2;
  machine.connect();
  client.select("one");
  await settle();
  const refused = () => events.filter((e) => e.type === "host" && e.rec.t === "refused").length;
  expect(refused()).toBe(1);
  machine.end("one");
  await settle();
  machine.hostVersion = 1;
  machine.running.one = true;
  machine.list();
  await settle();
  expect(refused()).toBe(1);
  await expect(Promise.all([client.hostOp("one", "models"), settle()])).resolves.toEqual([{ op: "models" }, undefined]);
});

test("a runner of another version gets nothing", async () => {
  const { machine, client, events, settle } = setUp();
  machine.version = 2;
  client.send("one", "hello");
  machine.connect();
  await settle();
  expect(events).toContainEqual({
    type: "connection",
    connection: { state: "wrong-version", runner: 2, app: 1, install: "the install command" },
  });
  expect(machine.got.one).toEqual([]);
});

test("a host's request fails if the connection ends", async () => {
  const { machine, client, settle } = setUp();
  machine.connect();
  client.select("one");
  await settle();
  const history = client.hostOp("one", "history");
  machine.cut();
  await expect(history).rejects.toThrow("The connection to the session ended");
  expect(() => client.hostOp("one", "history")).toThrow("not connected");
});

test("an outbox that cannot be read is put aside", () => {
  writeFileSync(join(dir, "outbox.json"), "{");
  const { client } = setUp();
  expect(readFileSync(client.outbox.unreadable ?? "", "utf8")).toBe("{");
});

test("a message that the host would drop for its size is refused at once", () => {
  const { client, outbox } = setUp();
  expect(() => client.send("one", "\n".repeat(5 * 1024 * 1024))).toThrow("too large");
  expect(outbox()).toEqual([]);
});
