// The colours of code. Diffs use the same highlighter and theme, whose colours are the CSS variables of styles/code.css.

import {
  type DiffsHighlighter,
  type DiffsStreamTokenizer,
  getFiletypeFromFileName,
  getHighlighterIfLoaded,
  getSharedHighlighter,
  registerCustomCSSVariableTheme,
  type SupportedLanguages,
  type ThemedToken,
} from "@pierre/diffs";
import { useEffect, useMemo, useState } from "react";

export const THEME = "hyperspanner";
registerCustomCSSVariableTheme(THEME, {});

/** Longer code stays plain: colouring it would hold up the window. */
const LONGEST = 100_000;

const load = (language: string) =>
  getSharedHighlighter({ themes: [THEME], langs: [language as SupportedLanguages], preferredHighlighter: "shiki-js" });
void load("text"); // so that the first diff does not wait for it

export const languageOf = (path: string): string => getFiletypeFromFileName(path);

type Token = Pick<ThemedToken, "content" | "color" | "fontStyle">;
export type Line = Token[];

/** Colours code that may still grow: it goes over new lines only, and keeps the array of a line that has not changed. */
export class Highlighted {
  private readonly tokenizer;
  private code = "";
  private done: Line[] = [];
  private last: Line = [];

  constructor(highlighter: DiffsHighlighter, language: string) {
    this.tokenizer = highlighter.createStreamTokenizer({
      theme: THEME,
      lang: language,
      tokenizeMaxLineLength: 1000,
      tokenizeTimeLimit: 0, // with a limit, a slow machine colours only the start of a line
    });
  }

  read(code: string): Line[] {
    if (!code.startsWith(this.code)) {
      this.tokenizer.clear();
      this.done = [];
      this.code = "";
    }
    if (code !== this.code || !code) {
      // Shiki's tokenizer answers at once. Its type also covers other highlighters.
      const next = this.tokenizer.enqueue(code.slice(this.code.length)) as Awaited<
        ReturnType<DiffsStreamTokenizer["enqueue"]>
      >;
      let line: Line = [];
      for (const token of next.stable) {
        if (token.content !== "\n") line.push(token);
        else {
          this.done.push(line);
          line = [];
        }
      }
      this.last = next.unstable;
      this.code = code;
    }
    return [...this.done, this.last];
  }
}

const plain = (code: string): Line[] => code.split("\n").map((content) => [{ content }]);

/** The lines of the code, plain until the highlighter knows the language, or if there is none for it. */
export function useHighlighted(code: string, language: string): Line[] {
  const wanted = code.length > LONGEST ? "text" : language;
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    let here = true;
    load(wanted).then(
      () => here && setLoaded(wanted),
      () => {}, // a language that the highlighter does not have
    );
    return () => {
      here = false;
    };
  }, [wanted]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: once the language has loaded, there is a highlighter
  const highlighted = useMemo(() => {
    const highlighter = getHighlighterIfLoaded({ theme: THEME, lang: wanted as SupportedLanguages });
    return wanted !== "text" && highlighter ? new Highlighted(highlighter, wanted) : null;
  }, [wanted, loaded]);
  return useMemo(() => highlighted?.read(code) ?? plain(code), [highlighted, code]);
}
