// Streaming items as deltas (protocol.md "Deltas"): a client that said `deltas: true` in its hello gets,
// for an assistant or thinking item it already has and that is still streaming, only what changed,
// instead of the whole item on every flush.

export type Delta = {
  id: string;
  kind: string;
  d: 1;
  /** `text` grew: what was appended. */
  textAppend?: string;
  /** Fields that changed (new value), `text` only when it did not just grow. */
  [key: string]: unknown;
  unset?: string[];
};

/** Items worth sending as deltas: the ones whose text grows. */
export const deltaKind = (it: { kind: string; streaming?: boolean }): boolean =>
  (it.kind === "assistant" || it.kind === "thinking") && it.streaming === true;

const same = (a: unknown, b: unknown): boolean => a === b || JSON.stringify(a) === JSON.stringify(b);

/** What turns `prev` (as the client has it) into `next`. */
export function makeDelta(prev: Record<string, any>, next: Record<string, any>): Delta {
  const d: Delta = { id: next.id, kind: next.kind, d: 1 };
  for (const k of Object.keys(next)) {
    if (k === "id" || k === "kind") continue;
    const a = prev[k],
      b = next[k];
    if (k === "text" && typeof a === "string" && typeof b === "string" && a.length > 0 && b.startsWith(a)) {
      if (b.length > a.length) d.textAppend = b.slice(a.length);
    } else if (!same(a, b)) d[k] = b;
  }
  const gone = Object.keys(prev).filter((k) => !(k in next));
  if (gone.length) d.unset = gone;
  return d;
}

/** The items that a client holds after a patch, or null if it lacks an item that a delta is for. */
export function patchItems<T extends { id: string }>(
  old: T[],
  upsert: Record<string, any>[],
  remove: string[],
): T[] | null {
  const items = [...old];
  for (const it of upsert) {
    // What changes is nearly always at the end.
    const at = items.findLastIndex((x) => x.id === it.id);
    const before = items[at];
    if (it.d === 1 && !before) return null;
    const next = (it.d === 1 ? applyDelta(before!, it) : it) as T;
    if (before) items[at] = next;
    else items.push(next);
  }
  const gone = new Set(remove);
  return gone.size ? items.filter((x) => !gone.has(x.id)) : items;
}

/** The item a client holds after `d`. */
export function applyDelta(old: Record<string, any>, d: Record<string, any>): Record<string, any> {
  const { d: _d, textAppend, unset, ...rest } = d;
  const it: Record<string, any> = { ...old, ...rest };
  if (textAppend !== undefined) it.text = (old.text ?? "") + textAppend;
  for (const k of unset ?? []) delete it[k];
  return it;
}
