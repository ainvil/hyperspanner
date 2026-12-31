import { join } from "node:path";
import react from "@vitejs/plugin-react";
import { defineConfig } from "electron-vite";

/** The module that mods import from. The app's own cards do too. */
export const alias = { hyperspanner: join(import.meta.dirname, "src/renderer/mods/hyperspanner.ts") };

export default defineConfig({
  main: {},
  // A preload script in Electron's sandbox has to be CommonJS.
  preload: { build: { rollupOptions: { output: { format: "cjs", entryFileNames: "[name].cjs" } } } },
  renderer: { plugins: [react()], resolve: { alias } },
});
