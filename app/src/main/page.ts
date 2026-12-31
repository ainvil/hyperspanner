import { createHash } from "node:crypto";
import { join, normalize } from "node:path";
import { pathToFileURL } from "node:url";
import { net, protocol } from "electron";
import { IMPORT_MAP, parseModUrl } from "../shared/modules.ts";

const ROOT = join(import.meta.dirname, "../renderer");

/** While `electron-vite dev` runs, its server has the page. */
export const PAGE = process.env.ELECTRON_RENDERER_URL ?? "app://hyperspanner/index.html";

/** A scheme of the app's own, since a page from `file://` can read other files. It has to be known before the app is ready. */
export function registerPageScheme(): void {
  protocol.registerSchemesAsPrivileged([
    { scheme: "app", privileges: { standard: true, secure: true, corsEnabled: true } },
  ]);
}

const mapHash = createHash("sha256").update(IMPORT_MAP).digest("base64");

/**
 * The page shows text from pi, which must not be able to load or run anything. Tiptap and Base UI add styles. Of the
 * scripts in the page itself, only the import map counts.
 */
const POLICY = `default-src 'self'; script-src 'self' 'sha256-${mapHash}'; style-src 'self' 'unsafe-inline'`;

/** `modCode`: the code of a mod's build, at an address of `modUrl`. */
export function servePage(modCode: (mod: string, hash: string) => Promise<Buffer>): void {
  protocol.handle("app", async (request) => {
    const mod = parseModUrl(request.url);
    if (mod) {
      // The page of `electron-vite dev` has another origin.
      const headers = { "Content-Type": "text/javascript; charset=utf-8", "Access-Control-Allow-Origin": "*" };
      return modCode(mod.id, mod.hash).then(
        (code) => new Response(new Uint8Array(code), { headers }),
        (e: Error) => new Response(e.message, { status: 404, headers: { ...headers, "Content-Type": "text/plain" } }),
      );
    }
    const path = normalize(decodeURIComponent(new URL(request.url).pathname)); // it starts with /, so no `..` is left
    const file = await net.fetch(pathToFileURL(join(ROOT, path)).href);
    const headers = new Headers(file.headers);
    headers.set("Content-Security-Policy", POLICY);
    return new Response(file.body, { status: file.status, headers });
  });
}
