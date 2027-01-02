// The keys of commands. A key is text in one form, such as `Ctrl+Shift+K`, so that two of them can be compared.

const MAC = navigator.platform.startsWith("Mac");

const MODIFIERS: Record<string, string> = { mod: MAC ? "Meta" : "Ctrl", ctrl: "Ctrl", alt: "Alt", shift: "Shift" };
const ORDER = ["Ctrl", "Alt", "Shift", "Meta"];
const NAMED = ["Enter", "Tab", "Space", "Backspace", "Delete", "Home", "End", "PageUp", "PageDown"];
const ARROWS = ["ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight"];
const FUNCTION_KEYS = Array.from({ length: 12 }, (_, i) => `F${i + 1}`);

const joined = (modifiers: string[], key: string) => [...ORDER.filter((m) => modifiers.includes(m)), key].join("+");

/** Reads the key of a command, such as `Mod+Shift+K`. */
export function parseKey(text: string): string {
  const parts = String(text).split("+");
  const last = parts.pop() ?? "";
  const key = /^[a-z0-9]$/i.test(last)
    ? last.toUpperCase()
    : [...NAMED, ...ARROWS, ...FUNCTION_KEYS].find((name) => name.toLowerCase() === last.toLowerCase());
  const modifiers = parts.map((part) => MODIFIERS[part.toLowerCase()]);
  if (!key || !modifiers.every((m) => m !== undefined))
    throw new Error(`"${text}" is not a key such as "Mod+Shift+K" or "F5"`);
  if (modifiers.length === 1 && modifiers[0] === MODIFIERS.mod && "ACVX".includes(key))
    throw new Error(`the key "${text}" is for selecting and copying text`);
  // The person could not type with it.
  if (!FUNCTION_KEYS.includes(key) && modifiers.every((m) => m === "Shift"))
    throw new Error(`the key "${text}" needs Mod, Ctrl or Alt`);
  return joined(modifiers, key);
}

/** The key that the person pressed, in the same form. */
export function pressedKey(e: Pick<KeyboardEvent, "key" | "code" | "ctrlKey" | "altKey" | "shiftKey" | "metaKey">) {
  const held = { Ctrl: e.ctrlKey, Alt: e.altKey, Shift: e.shiftKey, Meta: e.metaKey };
  const modifiers = ORDER.filter((m) => held[m as keyof typeof held]);
  // The key's place counts where it types something else: a digit with Shift, a letter with Alt or on a keyboard of
  // another script. On a Dvorak keyboard, the place of a comma is that of another keyboard's letter.
  const [, digit] = /^Digit(.)$/.exec(e.code) ?? [];
  const [, letter] = (e.altKey || !/^[ -~]+$/.test(e.key) ? /^Key(.)$/ : /^$/).exec(e.code) ?? [];
  const key = /^[a-z0-9]$/i.test(e.key) ? e.key.toUpperCase() : (digit ?? letter ?? (e.key === " " ? "Space" : e.key));
  return joined(modifiers, key);
}

const SYMBOLS: Record<string, string> = { Ctrl: "⌃", Alt: "⌥", Shift: "⇧", Meta: "⌘" };

/** The key as the person's system writes it. */
export function keyLabel(key: string): string {
  if (!MAC) return key;
  return key
    .split("+")
    .map((part) => SYMBOLS[part] ?? part)
    .join("");
}
