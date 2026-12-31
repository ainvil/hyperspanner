import { join, normalize } from "node:path";
import { pathToFileURL } from "node:url";
import { net, protocol } from "electron";
import { IMAGE_TYPES } from "../../../host/src/imagelimits.ts";
import { PAGE_ORIGIN, PICTURE_PATH, type PictureRef } from "../shared/pictures.ts";
import type { PictureData } from "./outbox.ts";

const ROOT = join(import.meta.dirname, "../renderer");

/** While `electron-vite dev` runs, its server has the page. */
export const PAGE = process.env.ELECTRON_RENDERER_URL ?? `${PAGE_ORIGIN}/index.html`;

/** A scheme of the app's own, since a page from `file://` can read other files. It has to be known before the app is ready. */
export function registerPageScheme(): void {
  protocol.registerSchemesAsPrivileged([{ scheme: "app", privileges: { standard: true, secure: true } }]);
}

/**
 * The page shows text from pi, which must not be able to load or run anything. Tiptap and Base UI add styles, and the
 * text box shows the pictures that it holds from `blob:`.
 */
const POLICY = `default-src 'self'; style-src 'self' 'unsafe-inline'; img-src ${PAGE_ORIGIN} blob:`;

/** `picture`: what an address of `pictureUrl` stands for. */
export function servePage(picture: (ref: PictureRef) => Promise<PictureData>): void {
  protocol.handle("app", async (request) => {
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
