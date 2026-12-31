import { join, normalize } from "node:path";
import { pathToFileURL } from "node:url";
import { net, protocol } from "electron";

const ROOT = join(import.meta.dirname, "../renderer");

/** While `electron-vite dev` runs, its server has the page. */
export const PAGE = process.env.ELECTRON_RENDERER_URL ?? "app://hyperspanner/index.html";

/** A scheme of the app's own, since a page from `file://` can read other files. It has to be known before the app is ready. */
export function registerPageScheme(): void {
  protocol.registerSchemesAsPrivileged([{ scheme: "app", privileges: { standard: true, secure: true } }]);
}

/** The page shows text from pi, which must not be able to load or run anything. Tiptap and Base UI add styles. */
const POLICY = "default-src 'self'; style-src 'self' 'unsafe-inline'";

export function servePage(): void {
  protocol.handle("app", async (request) => {
    const path = normalize(decodeURIComponent(new URL(request.url).pathname)); // it starts with /, so no `..` is left
    const file = await net.fetch(pathToFileURL(join(ROOT, path)).href);
    const headers = new Headers(file.headers);
    headers.set("Content-Security-Policy", POLICY);
    return new Response(file.body, { status: file.status, headers });
  });
}
