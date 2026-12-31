// The addresses of the modules that the page loads at run time.

/** The files in src/renderer/mods/modules/ and the module `hyperspanner`, by the name that a mod imports. */
export const MODULES = {
  react: "mods/modules/react.ts",
  "react/jsx-runtime": "mods/modules/jsx-runtime.ts",
  hyperspanner: "mods/hyperspanner.ts",
};

/** Where the build puts such a module. A mod can only find it under a name that stays. */
export const builtModule = (name: string) => `modules/${name.replaceAll("/", "-")}.js`;

const importMap = (address: (name: string, file: string) => string) =>
  JSON.stringify({
    imports: Object.fromEntries(Object.entries(MODULES).map(([name, file]) => [name, address(name, file)])),
  });

/** With this, a mod's `react` is the app's own. */
export const IMPORT_MAP = importMap((name) => `/${builtModule(name)}`);
/** The same while `electron-vite dev` serves the page. */
export const DEV_IMPORT_MAP = importMap((_name, file) => `/${file}`);

const MOD_URL = /^app:\/\/hyperspanner\/mods\/([^/]+)\/([0-9a-f]+)\.js(\?|$)/;

/** `load`: another number for each time that the page loads a mod, since it runs a module of one address only once. */
export const modUrl = (id: string, hash: string, load: number) =>
  `app://hyperspanner/mods/${encodeURIComponent(id)}/${hash}.js?${load}`;

export function parseModUrl(url: string): { id: string; hash: string } | null {
  const [, id, hash] = MOD_URL.exec(url) ?? [];
  return id && hash ? { id: decodeURIComponent(id), hash } : null;
}
