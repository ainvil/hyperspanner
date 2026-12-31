import { expect, test } from "vitest";
import { makeDelta } from "../../../host/src/delta.ts";
import { addOlder, applyRecord, type Chat, EMPTY } from "../../src/renderer/chat.ts";
import type { ClientState, HostRecord, Item } from "../../src/shared/api.ts";
import { random } from "./random.ts";

const item = (id: string, text = id): Item => ({ id, kind: "assistant", ts: 0, text, streaming: true });
const state = (historyPending = false) => ({ phase: "idle", historyPending }) as ClientState;
const welcome = (pid: number): HostRecord => ({ t: "welcome", host: { pid, startedAt: 1 } });
const snapshot = (items: Item[], hasOlder = false, historyPending = false): HostRecord => ({
  t: "snapshot",
  seq: 1,
  state: state(historyPending),
  items,
  hasOlder,
});
const patch = (seq: number, upsert: object[], remove: string[] = [], change = {}): HostRecord => ({
  t: "patch",
  seq,
  state: change,
  upsert: upsert as Record<string, unknown>[],
  remove,
});
const apply = (chat: Chat, ...recs: HostRecord[]) =>
  recs.reduce<Chat>((c, rec) => {
    const next = applyRecord(c, rec);
    if (!next) throw new Error(`a gap before ${JSON.stringify(rec)}`);
    return next;
  }, chat);
const ids = (chat: Chat) => chat.items.map((it) => it.id);

test("after a reconnect, the older items stay if the snapshot reaches them", () => {
  const chat = apply(EMPTY, welcome(1), snapshot([item("c"), item("d")], true));
  const paged = addOlder(chat, "c", { items: [item("a"), item("b")], hasOlder: false });
  const again = apply(paged, welcome(1), snapshot([item("d"), item("e")], true));
  expect(ids(again)).toEqual(["a", "b", "c", "d", "e"]);
  expect(again.hasOlder).toBe(false);
  const gap = apply(paged, welcome(1), snapshot([item("x"), item("y")], true));
  expect(ids(gap)).toEqual(["x", "y"]);
  expect(gap.hasOlder).toBe(true);
});

test("another host's items replace all, since the same ID can mean another item there", () => {
  const chat = apply(EMPTY, welcome(1), snapshot([item("a"), item("b")]));
  const next = apply(chat, welcome(2), snapshot([item("b", "of the second host")], true));
  expect(next.items).toEqual([item("b", "of the second host")]);
});

test("the conversation stays on screen while a new host reads its history", () => {
  const chat = apply(EMPTY, welcome(1), snapshot([item("a"), item("b")]));
  const reading = apply(chat, welcome(2), snapshot([], false, true), patch(2, [item("a", "a notice")]));
  expect(reading.items).toEqual([item("a"), item("b")]);
  expect(ids(apply(reading, { ...snapshot([item("c")]), seq: 3 } as HostRecord))).toEqual(["c"]);
  // It could not read it: the notice is all that there is.
  const failed = apply(reading, patch(3, [], [], { historyPending: false }));
  expect(failed.items).toEqual([item("a", "a notice")]);
});

test("a record that is missing shows", () => {
  const chat = apply(EMPTY, welcome(1), snapshot([item("a")]));
  expect(applyRecord(chat, patch(3, []))).toBeNull();
  expect(applyRecord(chat, patch(2, [{ id: "b", kind: "assistant", d: 1, textAppend: "x" }]))).toBeNull();
});

test("random changes, reconnects and pages: the app has the end of the host's timeline without a gap", () => {
  for (let seed = 0; seed < 300; seed++) {
    const below = random(seed);
    const page = 1 + below(6);
    let host: Item[] = [];
    let sent = new Map<string, Item>();
    let seq = 0;
    let next = 0;
    let chat = EMPTY;
    let connected = false;
    for (let step = 0; step < 80; step++) {
      const what = below(10);
      if (what === 0) connected = false;
      else if (what === 1) {
        connected = true;
        const items = host.slice(-page);
        sent = new Map(items.map((it) => [it.id, it]));
        seq = 1;
        chat = apply(chat, welcome(1), snapshot(items, host.length > page));
      } else if (what === 2 && connected && chat.items[0] && chat.hasOlder) {
        const at = host.findIndex((it) => it.id === chat.items[0]?.id);
        const from = Math.max(0, at - page);
        chat = addOlder(chat, chat.items[0].id, { items: host.slice(from, at), hasOlder: from > 0 });
      } else {
        const last = host.at(-1);
        let upsert: Item | undefined;
        let remove: string[] = [];
        if (last && what === 3) {
          host = host.slice(0, -1);
          remove = [last.id];
        } else if (last && what < 7) {
          upsert = { ...last, text: `${(last as { text: string }).text}+` } as Item;
          host = [...host.slice(0, -1), upsert];
        } else {
          upsert = item(`i${next++}`);
          host = [...host, upsert];
        }
        if (!connected) continue;
        const before = upsert && sent.get(upsert.id);
        if (upsert) sent.set(upsert.id, upsert);
        chat = apply(chat, patch(++seq, upsert ? [before ? makeDelta(before, upsert) : upsert] : [], remove));
      }
      if (!connected) continue;
      const n = chat.items.length;
      expect(chat.items, `seed ${seed}, step ${step}`).toEqual(n ? host.slice(-n) : []);
      if (!chat.hasOlder) expect(n, `seed ${seed}, step ${step}`).toBe(host.length);
    }
  }
});
