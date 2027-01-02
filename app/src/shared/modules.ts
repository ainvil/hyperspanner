// The addresses of the modules that the page loads at run time.

/** The files in src/renderer/plugins/modules/ and the module `hyperspanner`, by the name that a plugin imports. */
export const MODULES = {
  react: "plugins/modules/react.ts",
  "react/jsx-runtime": "plugins/modules/jsx-runtime.ts",
  hyperspanner: "plugins/hyperspanner.ts",
};

/** Where the build puts such a module. A plugin can only find it under a name that stays. */
export const builtModule = (name: string) => `modules/${name.replaceAll("/", "-")}.js`;

const importMap = (address: (name: string, file: string) => string) =>
  JSON.stringify({
    imports: Object.fromEntries(Object.entries(MODULES).map(([name, file]) => [name, address(name, file)])),
  });

/** With this, a plugin's `react` is the app's own. */
export const IMPORT_MAP = importMap((name) => `/${builtModule(name)}`);
/** The same while `electron-vite dev` serves the page. */
export const DEV_IMPORT_MAP = importMap((_name, file) => `/${file}`);

const PLUGIN_URL = /^app:\/\/hyperspanner\/plugins\/([^/]+)\/([0-9a-f]+)\.js(\?|$)/;

/** `load`: another number for each time that the page loads a plugin, since it runs a module of one address only once. */
export const pluginUrl = (id: string, hash: string, load: number) =>
  `app://hyperspanner/plugins/${encodeURIComponent(id)}/${hash}.js?${load}`;

export function parsePluginUrl(url: string): { id: string; hash: string } | null {
  const [, id, hash] = PLUGIN_URL.exec(url) ?? [];
  return id && hash ? { id: decodeURIComponent(id), hash } : null;
}
