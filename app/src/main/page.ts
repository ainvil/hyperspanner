import { createHash } from "node:crypto";
import { join, normalize } from "node:path";
import { pathToFileURL } from "node:url";
import { net, protocol } from "electron";
import { IMAGE_TYPES } from "../../../host/src/imagelimits.ts";
import { IMPORT_MAP, parsePluginUrl } from "../shared/modules.ts";
import { PAGE_ORIGIN, PICTURE_PATH, type PictureRef } from "../shared/pictures.ts";
import type { PictureData } from "./outbox.ts";

const ROOT = join(import.meta.dirname, "../renderer");

/** While `electron-vite dev` runs, its server has the page. */
export const PAGE = process.env.ELECTRON_RENDERER_URL ?? `${PAGE_ORIGIN}/index.html`;

/** A scheme of the app's own, since a page from `file://` can read other files. It has to be known before the app is ready. */
export function registerPageScheme(): void {
  protocol.registerSchemesAsPrivileged([
    { scheme: "app", privileges: { standard: true, secure: true, corsEnabled: true } },
  ]);
}

const mapHash = createHash("sha256").update(IMPORT_MAP).digest("base64");

/**
 * The page shows text from pi, which must not be able to load or run anything. Tiptap and Base UI add styles, and the
 * text box shows the pictures that it holds from `blob:`. Of the scripts in the page itself, only the import map counts.
 */
const POLICY = [
  "default-src 'self'",
  `script-src 'self' 'sha256-${mapHash}'`,
  "style-src 'self' 'unsafe-inline'",
  `img-src ${PAGE_ORIGIN} blob:`,
].join("; ");

type Sources = {
  /** What an address of `pictureUrl` stands for. */
  picture(ref: PictureRef): Promise<PictureData>;
  /** The code of a plugin's build, at an address of `pluginUrl`. */
  pluginCode(plugin: string, hash: string): Promise<Buffer>;
};

export function servePage({ picture, pluginCode }: Sources): void {
  protocol.handle("app", async (request) => {
    const plugin = parsePluginUrl(request.url);
    if (plugin) {
      // The page of `electron-vite dev` has another origin.
      const headers = { "Content-Type": "text/javascript; charset=utf-8", "Access-Control-Allow-Origin": "*" };
      return pluginCode(plugin.id, plugin.hash).then(
        (code) => new Response(new Uint8Array(code), { headers }),
        (e: Error) => new Response(e.message, { status: 404, headers: { ...headers, "Content-Type": "text/plain" } }),
      );
    }
    const url = new URL(request.url);
    if (url.pathname === PICTURE_PATH) {
      try {
        const { type, bytes } = await picture(Object.fromEntries(url.searchParams) as PictureRef);
        if (type in IMAGE_TYPES) return new Response(new Uint8Array(bytes), { headers: { "Content-Type": type } });
      } catch (e) {
        console.error("A picture could not be read:", Object.fromEntries(url.searchParams), e);
      }
      return new Response(null, { status: 404 });
    }
    const path = normalize(decodeURIComponent(url.pathname)); // it starts with /, so no `..` is left
    const file = await net.fetch(pathToFileURL(join(ROOT, path)).href);
    const headers = new Headers(file.headers);
    headers.set("Content-Security-Policy", POLICY);
    return new Response(file.body, { status: file.status, headers });
  });
}
