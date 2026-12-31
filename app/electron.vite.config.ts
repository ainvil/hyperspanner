import react from "@vitejs/plugin-react";
import { defineConfig } from "electron-vite";

export default defineConfig({
  main: {},
  // A preload script in Electron's sandbox has to be CommonJS.
  preload: { build: { rollupOptions: { output: { format: "cjs", entryFileNames: "[name].cjs" } } } },
  // The app holds the code of these packages, so it carries their licences too.
  renderer: { plugins: [react()], build: { license: { fileName: "licenses.md" } } },
});
