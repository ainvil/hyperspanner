import { join } from "node:path";
import react from "@vitejs/plugin-react";
import { defineConfig } from "electron-vite";
import type { Plugin } from "vite";
import { builtModule, DEV_IMPORT_MAP, IMPORT_MAP, MODULES } from "./src/shared/modules.ts";

const RENDERER = join(import.meta.dirname, "src/renderer");

/** The module that plugins import from. The app's own cards do too. */
export const alias = { hyperspanner: join(RENDERER, MODULES.hyperspanner) };

/** Tells the page where a plugin's imports lead (src/shared/modules.ts). */
const importMap: Plugin = {
  name: "import-map",
  transformIndexHtml: (_html, { server }) => [
    { tag: "script", attrs: { type: "importmap" }, children: server ? DEV_IMPORT_MAP : IMPORT_MAP },
  ],
};

const modules = Object.fromEntries(Object.entries(MODULES).map(([name, file]) => [name, join(RENDERER, file)]));

/** The app holds the code of these packages, so it carries their licences too. */
const license = { fileName: "licenses.md" };

export default defineConfig({
  main: {
    build: {
      license,
      rollupOptions: {
        input: ["index", "ssh-command"].map((name) => join(import.meta.dirname, `src/main/${name}.ts`)),
      },
    },
    define: { APP_VERSION: JSON.stringify(process.env.HYPERSPANNER_VERSION ?? "dev") },
  },
  // A preload script in Electron's sandbox has to be CommonJS.
  preload: { build: { rollupOptions: { output: { format: "cjs", entryFileNames: "[name].cjs" } } } },
  renderer: {
    plugins: [react(), importMap],
    resolve: { alias },
    build: {
      license,
      rollupOptions: {
        input: { index: join(RENDERER, "index.html"), ...modules },
        preserveEntrySignatures: "strict", // the modules keep their exports, which nothing in the build imports
        output: {
          entryFileNames: ({ name }) => (name in modules ? builtModule(name) : "assets/[name]-[hash].js"),
        },
      },
    },
  },
});
