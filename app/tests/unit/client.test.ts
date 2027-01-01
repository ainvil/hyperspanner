import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { PIECE_BYTES } from "../../../host/src/imagelimits.ts";
import { PROTOCOL_VERSION } from "../../../host/src/version.ts";
import type { LinkEvents } from "../../src/main/link.ts";
import { Machines } from "../../src/main/machines.ts";
import { setAside } from "../../src/main/outbox.ts";
import type { AppEvent, Message } from "../../src/shared/api.ts";
import { random } from "./random.ts";

// biome-ignore lint/suspicious/noExplicitAny: records of every kind
type Rec = Record<string, any>;

/** A runner with the hosts of two sessions, which answer as the protocols say. The test moves each record along. */
class Machine {
  /** What pi got, by session. */
  got: Record<string, string[]> = { one: [], two: [] };
  running: Record<string, boolean> = { one: true, two: true };
  version = 2;
  hostVersion = PROTOCOL_VERSION;
  /** The session that started each. */
  startedBy: Record<string, { machine: string; session: string }> = {};
  /** What a host's snapshot and its `history` have. */
  items: () => object[] = () => [];
  /** When each session was made, if the runner says so. */
  created: Record<string, string> = {};
  /** What a host says about another program that has its session open. */
  conflict: { chat: string; terminal: null; pid: number } | null = null;
  /** What the runner says would be lost by archiving a session. */
  lost: object[] = [];
  /** The `lose` of each request to remove a session that it got. */
  removed: unknown[] = [];
  /** The `lose` of each request to archive that it got. */
  archived: unknown[] = [];
  linked = false;
  up = false;
  private events: LinkEvents | undefined;
  private toApp: object[] = [];
  private toRunner: Rec[] = [];
  private attached = new Set<string>();
  private greeted = new Set<string>();
  private answers = new Map<string, object>();
  /** The pictures that the hosts have, whole or in part, by session and name. */
  private uploads = new Map<string, Buffer>();
  /** The message with pictures that a host is reading, by session. */
  private reading = new Map<string, string>();
  /** The pieces of pictures without an answer in the app, with their sessions. */
  private pieces = new Map<string, string>();
  mostPieces = 0;
  /** A picture of the timeline of session "one". */
  picture = Buffer.alloc(0);
  refusesPictures = false;

  link = (events: LinkEvents) => {
    this.events = events;
    const start = () => {
      this.linked = true;
    };
    const stop = () => {
      this.linked = false;
    };
    return { start, stop, send: (rec: object) => void (this.up && this.toRunner.push(rec)) };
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
    this.reading.clear();
    this.pieces.clear();
    this.events?.down({ state: "connecting", error: "cut" });
  }

  list(): void {
    const sessions = Object.entries(this.running).map(([id, running]) => ({
      id,
      folder: "/x",
      open: true,
      running,
      created: this.created[id],
      startedBy: this.startedBy[id] ?? null,
    }));
    if (this.up) this.toApp.push({ rec: { t: "sessions", sessions } });
  }

  end(session: string): void {
    this.running[session] = false;
    this.greeted.delete(session);
    if (this.attached.delete(session)) this.toApp.push({ rec: { t: "detached", session } });
    this.list();
  }

  /** A record that a host sends by itself. */
  say(session: string, rec: object): void {
    this.toApp.push({ session, rec });
  }

  /** Moves one record along. False if there is none. */
  step(fromApp: boolean): boolean {
    if (!fromApp) {
      const rec = this.toApp.shift() as Rec | undefined;
      if (rec?.session && rec.rec.t === "res") {
        this.pieces.delete(rec.rec.id);
        if (this.reading.get(rec.session) === rec.rec.id) this.reading.delete(rec.session);
      }
      if (rec) this.events?.record(rec);
      return !!rec;
    }
    for (const { session, rec } of this.toRunner)
      if (rec.op === "upload_image" || rec.op === "read_image") this.pieces.set(rec.id, session);
    this.mostPieces = Math.max(this.mostPieces, this.pieces.size);
    // The app does not wait for the answer of a session that it has left, so there can be one for each.
    if (new Set(this.pieces.values()).size < this.pieces.size) throw new Error("two pieces at a time");
    const line = this.toRunner.shift();
    if (line) line.session ? this.host(line.session, line.rec) : this.runner(line.rec);
    return !!line;
  }

  private runner(rec: Rec): void {
    if (rec.op === "archive") {
      this.archived.push(rec.lose);
      const refused = this.lost.length > 0 && !rec.lose;
      const data = { warnings: ["w"], ...(refused && { lost: this.lost }) };
      return void this.toApp.push({ rec: { t: "res", id: rec.id, ok: !refused, error: "lost work", data } });
    }
    if (rec.op === "remove") this.removed.push(rec.lose);
    const ok = rec.op !== "attach" || this.running[rec.session];
    if (rec.op === "detach" || rec.op === "attach") this.greeted.delete(rec.session);
    if (rec.op === "detach") this.attached.delete(rec.session);
    if (rec.op === "attach" && ok) this.attached.add(rec.session);
    this.toApp.push({ rec: { t: "res", id: rec.id, ok, error: "no host" } });
  }

  private host(session: string, rec: Rec): void {
    if (!this.attached.has(session)) this.pieces.delete(rec.id); // it gets no answer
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
      return void reply({
        t: "snapshot",
        seq: 1,
        state: { conflict: this.conflict },
        items: this.items(),
        hasOlder: false,
      });
    }
    if (!this.greeted.has(session)) throw new Error("a request before hello");
    if (rec.op === "upload_image") {
      if (this.refusesPictures) return void reply({ t: "res", id: rec.id, ok: false, error: "Not a picture" });
      const name = `${session} ${rec.image}`;
      let have = this.uploads.get(name) ?? Buffer.alloc(0);
      if (rec.offset === have.length) have = Buffer.concat([have, Buffer.from(rec.data, "base64")]);
      this.uploads.set(name, have);
      const whole = have.length === rec.bytes ? { path: name } : {};
      return void reply({ t: "res", id: rec.id, ok: true, data: { received: have.length, ...whole } });
    }
    if (rec.op === "read_image") {
      const data = this.picture.toString("base64", rec.offset, rec.offset + PIECE_BYTES);
      return void reply({
        t: "res",
        id: rec.id,
        ok: true,
        data: { data, bytes: this.picture.length, type: "image/png" },
      });
    }
    if (rec.op === "history")
      return void reply({ t: "res", id: rec.id, ok: true, data: { items: this.items(), hasOlder: false } });
    if (rec.op !== "send") return void reply({ t: "res", id: rec.id, ok: true, data: { op: rec.op } });
    let answer = this.answers.get(rec.message);
    if (!answer) {
      if (this.reading.has(session)) throw new Error("a message overtook the pictures of another");
      if (rec.images.length) this.reading.set(session, rec.id);
      const pictures = rec.images.map((path: string) => ` ${this.uploads.get(path)?.at(-1)}`);
      this.got[session]?.push(`${rec.text}${rec.mode ? ` ${rec.mode}` : ""}${pictures.join("")}`);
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

/** An app with the machine "m1", and with "m2" if the test gives a second one. */
function setUp(machine = new Machine(), second?: Machine) {
  const events: AppEvent[] = [];
  const file = join(dir, "outbox.json");
  const all: Record<string, Machine> = { m1: machine, ...(second && { m2: second }) };
  const link = (id: string, events: LinkEvents) => (all[id] as Machine).link(events);
  const client = new Machines(file, link, (e) => events.push(e), "https://hs.example");
  client.update(Object.keys(all).map((id) => ({ id, name: id })));
  const outbox = (): Message[] => (existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : []);
  /** Until nothing is on its way, and no timer brings anything new. */
  const settle = async () => {
    for (let quiet = 0; quiet < 3; ) {
      const moved = Object.values(all).some((m) => m.step(true) || m.step(false));
      await vi.advanceTimersByTimeAsync(moved ? 0 : 1000);
      quiet = moved ? 0 : quiet + 1;
    }
  };
  /** The IDs in the newest list of sessions. */
  const listed = () => {
    const list = events.findLast((e) => e.type === "sessions");
    return list?.type === "sessions" ? list.sessions.map((s) => s.id) : null;
  };
  return { machine, client, events, outbox, file, settle, listed };
}

test("random cuts, crashes, restarts of the app and changes of the session, with two machines that have the same session IDs: pi gets each message once, and no request stays open", {
  timeout: 60_000,
}, async () => {
  for (let seed = 0; seed < 100; seed++) {
    const below = random(seed);
    const [first, second] = [new Machine(), new Machine()];
    let { client, settle, outbox, file } = setUp(first, second);
    const sent: Record<string, string[]> = { "m1/one": [], "m1/two": [], "m2/one": [], "m2/two": [] };
    let open = new Set<number>();
    const local = () => (below(2) ? "one" : "two");
    const session = () => `${below(2) ? "m1" : "m2"}/${local()}`;
    for (let step = 0; step < 120; step++) {
      const what = below(24);
      const machine = below(2) ? first : second;
      if (what === 0 && machine.up) machine.cut();
      else if (what <= 2 && !machine.up) machine.connect();
      else if (what === 3) client.select(session());
      else if (what === 4) {
        const to = session();
        const followUp = below(3) === 0;
        // Pictures of one to three pieces, which end in a byte that names them.
        const pictures = Array.from({ length: below(4) ? 0 : 1 + below(2) }, (_, i) => {
          const bytes = new Uint8Array(1 + below(3 * PIECE_BYTES));
          bytes[bytes.length - 1] = (step + i) % 256;
          return { type: "image/png", bytes };
        });
        const names = pictures.map((p) => ` ${p.bytes.at(-1)}`);
        sent[to]?.push(`${step}${followUp ? " followUp" : ""}${names.join("")}`);
        client.send(to, { text: `${step}`, followUp, pictures });
      } else if (what === 5) machine.end(local());
      else if (what === 6) {
        machine.running = { one: true, two: true };
        machine.list();
      } else if (what === 7) client.windowReady();
      else if (what === 8) {
        for (const m of [first, second]) if (m.up) m.cut();
        ({ client, settle } = setUp(first, second));
        open = new Set();
      } else if (what === 9) {
        const requests = open.add(step);
        const done = () => requests.delete(step);
        void (async () => client.hostOp(session(), "models"))().then(done, done);
      } else machine.step(below(2) === 0);
      await vi.advanceTimersByTimeAsync(below(4) * 200);
    }
    for (const machine of [first, second]) {
      machine.running = { one: true, two: true };
      if (machine.up) machine.list();
      else machine.connect();
    }
    await settle();
    expect(outbox(), `seed ${seed}`).toEqual([]);
    expect([...open], `seed ${seed}`).toEqual([]);
    const got = {
      "m1/one": first.got.one,
      "m1/two": first.got.two,
      "m2/one": second.got.one,
      "m2/two": second.got.two,
    };
    expect(got, `seed ${seed}`).toEqual(sent);
    if (existsSync(join(dir, "outbox-pictures")))
      expect(readdirSync(join(dir, "outbox-pictures")), `seed ${seed}`).toEqual([]);
    rmSync(file, { force: true });
  }
});

test("a message that failed or may be lost stays until the person decides, and goes out with a new ID", async () => {
  const { machine, client, outbox, settle } = setUp();
  machine.connect();
  await settle();
  client.send("m1/one", { text: "bad" });
  client.send("m1/one", { text: "lost" });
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
  void client.startSession("m1", "/x").then(() => {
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
  machine.hostVersion = PROTOCOL_VERSION + 1;
  machine.connect();
  client.select("m1/one");
  await settle();
  const refused = () => events.filter((e) => e.type === "host" && e.rec.t === "refused").length;
  expect(refused()).toBe(1);
  machine.end("one");
  await settle();
  machine.hostVersion = PROTOCOL_VERSION;
  machine.running.one = true;
  machine.list();
  await settle();
  expect(refused()).toBe(1);
  await expect(Promise.all([client.hostOp("m1/one", "models"), settle()])).resolves.toEqual([
    { op: "models" },
    undefined,
  ]);
});

test("a runner of another version gets nothing until it has updated itself, and the other machine works", async () => {
  const second = new Machine();
  const { machine, client, events, settle, listed } = setUp(new Machine(), second);
  machine.version = 1;
  client.send("m1/one", { text: "hello" });
  client.send("m2/one", { text: "hi" });
  machine.connect();
  second.connect();
  await settle();
  const connection = {
    state: "wrong-version",
    version: 1,
    app: 2,
    appInstallCommand: "curl -fsSL 'https://hs.example/install.sh' | sh",
    runnerInstallCommand: "curl -fsSL 'https://hs.example/install-runner.sh' | sh",
  };
  expect(events.findLast((e) => e.type === "machines")).toEqual({
    type: "machines",
    machines: [
      { id: "m1", name: "m1", connection },
      { id: "m2", name: "m2", connection: { state: "connected" } },
    ],
  });
  expect([machine.got.one, second.got.one]).toEqual([[], ["hi"]]);
  expect(listed()).toEqual(["m2/one", "m2/two"]);
  machine.cut();
  machine.version = 2;
  machine.connect();
  await settle();
  expect(machine.got.one).toEqual(["hello"]);
});

test("a host's request fails if the connection ends", async () => {
  const { machine, client, settle } = setUp();
  machine.connect();
  client.select("m1/one");
  await settle();
  const history = client.hostOp("m1/one", "history");
  machine.cut();
  await expect(history).rejects.toThrow("The connection to the session ended");
  await expect(client.hostOp("m1/one", "history")).rejects.toThrow("not connected");
});

test("a request waits while the app attaches to the selected session, and gets its answer if the person moves on", async () => {
  // After each number of records, the attachment is at another stage.
  for (let records = 0; records < 8; records++) {
    const { machine, client, settle } = setUp();
    machine.connect();
    client.select("m1/one");
    await settle();
    client.select("m1/two");
    client.select("m1/one"); // the app is still letting go of it
    for (let i = 0; i < records; i++) {
      machine.step(true) || machine.step(false);
      await vi.advanceTimersByTimeAsync(0);
    }
    const answer = client.hostOp("m1/one", "dialog_answer");
    client.select("m1/two");
    await expect(Promise.all([answer, settle()]), `${records} records`).resolves.toEqual([
      { op: "dialog_answer" },
      undefined,
    ]);
    await expect(client.hostOp("m1/one", "models"), "the app has let go of it").rejects.toThrow("not connected");
  }
});

test("a request that waits fails if the app cannot attach", async () => {
  const fails = async (stop: (machine: Machine) => void, leave: boolean) => {
    const { machine, client, settle } = setUp();
    machine.connect();
    client.select("m1/one");
    if (leave) {
      await settle();
      client.select("m1/two");
      client.select("m1/one");
    } else machine.step(false);
    machine.step(false);
    const answer = expect(client.hostOp("m1/one", "dialog_answer")).rejects.toThrow(
      "The connection to the session ended",
    );
    stop(machine);
    await Promise.all([answer, settle()]);
  };
  for (const leave of [false, true]) {
    await fails((m) => m.cut(), leave);
    await fails((m) => m.end("one"), leave);
    await fails((m) => {
      m.hostVersion = PROTOCOL_VERSION + 1;
    }, leave);
  }
});

test("an outbox that cannot be read is put aside", () => {
  writeFileSync(join(dir, "outbox.json"), "{");
  const { client } = setUp();
  expect(readFileSync(client.outbox.unreadable ?? "", "utf8")).toBe("{");
});

test("an outbox that the app does not use any more is moved aside if it has messages", () => {
  const file = join(dir, "outbox.json");
  expect(setAside(file)).toBeNull();
  writeFileSync(file, "[]");
  expect(setAside(file)).toBeNull();
  writeFileSync(file, '[{"id": "a"}]');
  expect(readFileSync(setAside(file) ?? "", "utf8")).toBe('[{"id": "a"}]');
  expect(existsSync(file)).toBe(false);
});

test("a message that the host would drop for its size is refused at once", () => {
  const { client, outbox } = setUp();
  expect(() => client.send("m1/one", { text: "\n".repeat(5 * 1024 * 1024) })).toThrow("too large");
  expect(outbox()).toEqual([]);
});

test("a picture of the timeline comes in pieces, and is asked for once", async () => {
  const { machine, client, settle } = setUp();
  machine.picture = Buffer.from(Array.from({ length: 3 * PIECE_BYTES + 7 }, (_, i) => i % 251));
  machine.connect();
  const ref = { session: "m1/one", host: "1 1", item: "t1", index: "0" };
  await expect(client.picture(ref)).rejects.toThrow("not connected");
  client.select("m1/one");
  await settle();
  const second = { ...ref, index: "1" };
  const [picture] = await Promise.all([client.picture(ref), client.picture(ref), client.picture(second), settle()]);
  expect(picture.bytes.equals(machine.picture)).toBe(true);
  expect(machine.mostPieces).toBe(1);
  machine.cut();
  expect((await client.picture(ref)).bytes.length).toBe(machine.picture.length);
  machine.connect();
  await settle();
  // An item of another process can have the same ID.
  const other = expect(client.picture({ ...ref, host: "2 2" })).rejects.toThrow("has ended");
  await Promise.all([other, settle()]);
});

test("a picture that the host refuses fails its message, and the next one goes out", async () => {
  const { machine, client, outbox, settle } = setUp();
  expect(() =>
    client.send("m1/one", { text: "", pictures: [{ type: "image/tiff", bytes: new Uint8Array(1) }] }),
  ).toThrow();
  machine.refusesPictures = true;
  machine.connect();
  client.send("m1/one", { text: "look", pictures: [{ type: "image/png", bytes: new Uint8Array(1) }] });
  client.send("m1/one", { text: "next" });
  await settle();
  expect(machine.got.one).toEqual(["next"]);
  expect(outbox()).toMatchObject([{ text: "look", state: "failed", error: "Not a picture" }]);
  machine.refusesPictures = false;
  client.sendAgain(outbox()[0]?.id ?? "");
  await settle();
  expect(machine.got.one).toEqual(["next", "look 0"]);
});

test("the sessions of all machines are in one list, in the order in which they were made", async () => {
  const second = new Machine();
  const { machine, settle, listed, client } = setUp(new Machine(), second);
  // Go leaves out the zeros at the end of a second, so the texts are not in the order of the times.
  machine.created = { one: "2027-01-01T12:00:00Z", two: "2027-01-01T12:00:00.5Z" };
  second.created = { one: "2027-01-01T13:00:00.25+01:00", two: "2027-01-01T12:00:00.123456789Z" };
  machine.connect();
  await settle();
  expect(listed()).toEqual(["m1/one", "m1/two"]);
  second.connect();
  await settle();
  expect(listed()).toEqual(["m1/one", "m2/two", "m2/one", "m1/two"]);
  // A machine that is cut off keeps its place. One whose runner does not send the time yet comes first.
  machine.cut();
  second.created = {};
  second.list();
  await settle();
  expect(listed()).toEqual(["m2/one", "m2/two", "m1/one", "m1/two"]);
  client.windowReady();
  expect(listed()).toEqual(["m2/one", "m2/two", "m1/one", "m1/two"]);
});

test("a message from before the app had several machines goes to the first one only, also if that is off", async () => {
  const second = new Machine();
  const old = { id: "a", session: "one", text: "old", state: "waiting" };
  writeFileSync(join(dir, "outbox.json"), JSON.stringify([old]));
  const { machine, client, outbox, settle } = setUp(new Machine(), second);
  second.connect();
  client.select("m2/one");
  await settle();
  expect(second.got.one).toEqual([]);
  expect(outbox()).toEqual([{ ...old, session: "m1/one" }]);
  machine.connect();
  await settle();
  expect([machine.got.one, second.got.one, outbox()]).toEqual([["old"], [], []]);
});

test("a machine that the person removes takes its sessions along, and its messages go to no other machine", async () => {
  const second = new Machine();
  const { machine, client, outbox, settle, listed } = setUp(new Machine(), second);
  second.connect();
  const start = expect(client.startSession("m1", "/x")).rejects.toThrow("The machine was removed.");
  client.send("m1/one", { text: "hello" });
  await settle();
  machine.connect();
  machine.step(false);
  client.update([{ id: "m2", name: "second" }]);
  await start;
  expect([machine.linked, second.linked]).toEqual([false, true]);
  await settle();
  expect(listed()).toEqual(["m2/one", "m2/two"]);
  expect([machine.got.one, second.got.one]).toEqual([[], []]);
  expect(outbox()).toMatchObject([{ session: "m1/one", state: "waiting" }]);
  expect(() => client.send("m1/one", { text: "again" })).toThrow("not on one of your machines");
  await expect(client.hostOp("m1/one", "models")).rejects.toThrow("not on one of your machines");
});

test("a session that another one of its machine has open names that one", async () => {
  const { machine, client, events, settle } = setUp();
  machine.conflict = { chat: "two", terminal: null, pid: 7 };
  machine.connect();
  client.select("m1/one");
  await settle();
  const snapshot = events.find((e) => e.type === "host" && e.rec.t === "snapshot");
  expect(snapshot).toMatchObject({ session: "m1/one", rec: { state: { conflict: { chat: "m1/two", pid: 7 } } } });
});

test("a session that a machine names has its ID in the app, in the list and in each record with items", async () => {
  const second = new Machine();
  const { machine, client, events, settle } = setUp(new Machine(), second);
  second.startedBy = { one: { machine: "", session: "two" }, two: { machine: "m1", session: "one" } };
  second.items = () => [
    { id: "u", kind: "user", fromSession: { machine: "", session: "two" } },
    { id: "v", kind: "user" },
    { id: "x", kind: "tool", detail: { type: "generic", session: { machine: "m1", session: "one" } } },
  ];
  const named = [
    { id: "u", kind: "user", fromSession: "m2/two" },
    { id: "v", kind: "user" },
    { id: "x", kind: "tool", detail: { type: "generic", session: "m1/one" } },
  ];
  machine.connect();
  second.connect();
  client.select("m2/one");
  await settle();
  const list = events.findLast((e) => e.type === "sessions");
  expect(list?.sessions.map(({ id, startedBy }) => [id, startedBy])).toEqual([
    ["m1/one", null],
    ["m1/two", null],
    ["m2/one", "m2/two"],
    ["m2/two", "m1/one"],
  ]);
  const last = () => events.findLast((e) => e.type === "host")?.rec;
  expect(last()).toMatchObject({ t: "snapshot", items: named });
  second.say("one", { t: "patch", seq: 2, state: {}, upsert: second.items(), remove: [] });
  await settle();
  expect(last()).toMatchObject({ t: "patch", upsert: named });
  const [page] = await Promise.all([client.hostOp("m2/one", "history", { before: "u" }), settle()]);
  expect(page).toEqual({ items: named, hasOlder: false });
});

test("a yes to losing work holds only on the connection on which the person gave it", async () => {
  const { machine, client, settle } = setUp();
  machine.connect();
  await settle();
  expect(client.session("m1/one")).toMatchObject({ id: "m1/one", running: true });
  machine.lost = [{ path: "/w", changes: ["?? a"], commits: [], problem: "" }];
  const refused = { lost: machine.lost, warnings: ["w"] };
  const archive = async (lose: boolean, meanwhile = () => {}) => {
    machine.archived = [];
    const answer = client.archive("m1/one", lose);
    meanwhile();
    await settle();
    return [await answer, machine.archived];
  };
  expect(await archive(false)).toEqual([refused, [undefined]]);
  expect(await archive(true)).toEqual([{ warnings: ["w"] }, [true]]);
  const again = () => {
    machine.cut();
    machine.connect();
  };
  expect(await archive(true, again)).toEqual([refused, [undefined]]);
  // Given while there is no connection, it goes out later.
  machine.cut();
  expect(await archive(true, () => machine.connect())).toEqual([refused, [undefined]]);

  // The same holds for deleting an archived session.
  for (const meanwhile of [() => {}, again]) {
    const deleted = client.deleteArchived("m1/old");
    meanwhile();
    await settle();
    await deleted;
  }
  machine.cut();
  const late = client.deleteArchived("m1/old");
  machine.connect();
  await settle();
  await late;
  expect(machine.removed).toEqual([true, undefined, undefined]);
});
