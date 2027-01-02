import { useEffect, useRef, useState } from "react";
import { useTheme } from "../plugins/registry.ts";
import { Screen } from "./screen.ts";

/**
 * Shows a terminal, in which the person can type, and fills the element around it, which needs a height. It begins with
 * the last part of the terminal's output. `terminal`: its `id`. `focus`: it takes the keyboard as it appears.
 * The window shows each terminal in one place: if there are two, the last one has it.
 */
export function TerminalView({ terminal, focus = false }: { terminal: string; focus?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const [screen, setScreen] = useState<Screen | null>(null);
  const theme = useTheme();

  useEffect(() => {
    if (!box.current) return;
    const shown = new Screen(terminal, box.current);
    setScreen(shown);
    return () => shown.end();
  }, [terminal]);

  useEffect(() => {
    if (focus) screen?.focus();
  }, [screen, focus]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: the theme changes the variables that `takeColors` reads
  useEffect(() => {
    if (!screen) return;
    const take = () => screen.takeColors();
    take();
    const dark = matchMedia("(prefers-color-scheme: dark)");
    dark.addEventListener("change", take);
    return () => dark.removeEventListener("change", take);
  }, [screen, theme]);

  return <div className="terminal-view" ref={box} />;
}
