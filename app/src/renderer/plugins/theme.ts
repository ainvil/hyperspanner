import { useLayoutEffect } from "react";
import { useTheme } from "./registry.ts";

/** Gives the window the colours of the plugins' theme, in place of those in styles/base.css. */
export function useThemeColors(): void {
  const theme = useTheme();
  useLayoutEffect(() => {
    const { style } = document.documentElement;
    const names = Object.keys(theme?.colors ?? {}).map((name) => `--${name}`);
    for (const [name, color] of Object.entries(theme?.colors ?? {})) style.setProperty(`--${name}`, color);
    return () => {
      for (const name of names) style.removeProperty(name);
    };
  }, [theme]);
}
