// The screens of terminals, which xterm.js draws.

import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { type ITheme, Terminal as Xterm } from "@xterm/xterm";
import type { TerminalInput, TerminalRecord } from "../../shared/api.ts";

/** The screen that shows each terminal. If a second one in the window shows the same terminal, it takes over. */
const screens = new Map<string, Screen>();

/** Brings a record of the terminal to its screen. */
export function toScreen(terminal: string, rec: TerminalRecord): void {
  screens.get(terminal)?.take(rec);
}

/**
 * What xterm.js answers to a program: where the cursor is, what the terminal can do and has set, its size, or a colour.
 * The text that the person types comes from the same event, and must never get lost.
 */
// biome-ignore lint/suspicious/noControlCharactersInRegex: each answer begins with the character ESC
const ANSWER = /^\x1b(\[[?>]?[\d;]*(\$y|[Rcnt])|[P\]])/;

/** What a person does in a terminal to use it. */
const USES = ["focusin", "pointerdown", "keydown"];

/** The wait after a change of the panel's size, since a program draws itself anew for each size. */
const RESIZED_MS = 100;

/** The colours of the theme (`THEME_COLORS`) for what a program can name. */
const COLORS: Partial<Record<keyof ITheme, string>> = {
  background: "canvas",
  foreground: "ink",
  cursor: "petrol",
  cursorAccent: "canvas",
  selectionBackground: "line",
  black: "raised",
  red: "red",
  green: "green",
  yellow: "amber",
  blue: "code-function",
  magenta: "code-keyword",
  cyan: "petrol",
  white: "ink",
  brightBlack: "quiet",
  brightRed: "red",
  brightGreen: "green",
  brightYellow: "amber",
  brightBlue: "code-function",
  brightMagenta: "code-keyword",
  brightCyan: "petrol",
  brightWhite: "ink",
};

export class Screen {
  private readonly terminal: string;
  private readonly box: HTMLElement;
  private readonly xterm: Xterm;
  private readonly fit = new FitAddon();
  private readonly observer: ResizeObserver;
  private resized: ReturnType<typeof setTimeout> | undefined;
  /** The size that the terminal has, or null until it has said so. */
  private size: { cols: number; rows: number } | null = null;
  /**
   * The terminal has to take the size of this screen. Another app can show the same terminal, and the one that the person
   * used last gives the size. All others show it in that size too.
   */
  private claims = true;
  /** What xterm.js reads now is `seen`, so the questions in it get no answer from here. */
  private seen = false;
  private ended = false;

  constructor(terminal: string, box: HTMLElement) {
    this.terminal = terminal;
    this.box = box;
    const { fontFamily, fontSize } = getComputedStyle(box);
    // The text of a link can say anything, so its address shows first. The main process opens it in the browser.
    const links = {
      hover: (_event: MouseEvent, address: string) => {
        box.title = address;
      },
      leave: () => box.removeAttribute("title"),
      activate: (event: MouseEvent, address: string) => {
        if (event.button === 0) void window.hyperspanner.openTerminalLink(terminal, address);
      },
    };
    this.xterm = new Xterm({
      fontFamily,
      fontSize: Number.parseFloat(fontSize),
      scrollback: 5000,
      minimumContrastRatio: 4.5, // a program's own colours can be meant for the other mode
      linkHandler: links, // for those that a program marks with the sequence OSC 8
    });
    this.xterm.loadAddon(this.fit);
    this.xterm.loadAddon(new WebLinksAddon(links.activate, links)); // for addresses in plain text
    this.takeColors();
    this.xterm.open(box);
    this.xterm.onData((text) => {
      if (!this.seen || !ANSWER.test(text)) this.send({ t: "input", text });
    });
    for (const event of USES) box.addEventListener(event, this.claim, true);
    box.addEventListener("paste", this.paste, true);
    this.observer = new ResizeObserver(() => {
      clearTimeout(this.resized);
      this.resized = setTimeout(this.claim, RESIZED_MS);
    });
    this.observer.observe(box);
    screens.set(terminal, this);
    void window.hyperspanner.showTerminal(terminal, true);
  }

  end(): void {
    this.ended = true;
    this.observer.disconnect();
    clearTimeout(this.resized);
    for (const event of USES) this.box.removeEventListener(event, this.claim, true);
    this.box.removeEventListener("paste", this.paste, true);
    this.xterm.dispose();
    if (screens.get(this.terminal) !== this) return;
    screens.delete(this.terminal);
    void window.hyperspanner.showTerminal(this.terminal, false);
  }

  focus(): void {
    this.xterm.focus();
  }

  /** Takes the colours of the window as they are now. */
  takeColors(): void {
    // Only an element with the colour says what `light-dark()` in a variable comes to.
    const probe = this.box.appendChild(document.createElement("span"));
    const color = (name: string) => {
      probe.style.color = `var(--${name})`;
      return getComputedStyle(probe).color;
    };
    this.xterm.options.theme = Object.fromEntries(Object.entries(COLORS).map(([use, name]) => [use, color(name)]));
    probe.remove();
  }

  take(rec: TerminalRecord): void {
    // xterm.js reads what it gets later, so all else that changes the screen has to wait for its turn.
    if (rec.t === "size") {
      this.size = { cols: rec.cols, rows: rec.rows };
      this.xterm.write("", () => this.xterm.resize(rec.cols, rec.rows));
      if (this.claims) this.claim();
      return;
    }
    if (rec.reset) this.xterm.write("\x1bc"); // the sequence that resets a terminal
    this.xterm.write("", () => {
      this.seen = rec.seen === true;
    });
    this.xterm.write(rec.data, () => {
      this.seen = false;
      this.send({ t: "ack", bytes: rec.data.length });
    });
  }

  private claim = (): void => {
    const own = this.fit.proposeDimensions();
    this.claims = own !== undefined && (own.cols !== this.size?.cols || own.rows !== this.size?.rows);
    // Without a connection, this gets lost. The terminal says its size again once there is one.
    if (own && this.claims) this.send({ t: "size", ...own });
  };

  /** Text from a page can hold the sequence that ends a paste, and the shell would run what follows as typed. */
  private paste = (e: ClipboardEvent): void => {
    e.preventDefault();
    e.stopPropagation();
    this.xterm.paste((e.clipboardData?.getData("text/plain") ?? "").replaceAll("\x1b", ""));
  };

  private send(rec: TerminalInput): void {
    if (!this.ended) void window.hyperspanner.toTerminal(this.terminal, rec);
  }
}
