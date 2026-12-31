// Loads the mods in the runner's list, and loads one again when it has another build.

import type { Mod } from "../../shared/api.ts";
import { modUrl } from "../../shared/modules.ts";
import type { Entry } from "./api.ts";
import { clearProblem, messageOf, modFrames, modOf, setProblem } from "./problems.ts";
import { checkApi, loadMod } from "./registry.ts";

/** The mod's own error, in one that names the mod. */
const causeOf = (e: unknown) => (e instanceof Error ? e.cause : e);

/** What runs of a mod. */
type Running = { name: string; hash: string; remove(): void };

export class ModLoader {
  private importModule: (url: string) => Promise<{ default?: unknown }>;
  private list: Mod[] = [];
  private running = new Map<string, Running>();
  /** The builds that the app has loaded or tried to, by mod. */
  private wanted = new Map<string, string>();
  private loads = 0;

  constructor(importModule: (url: string) => Promise<{ default?: unknown }>) {
    this.importModule = importModule;
  }

  /** Takes the runner's list. */
  update(mods: Mod[]): void {
    for (const { id } of this.list)
      if (!mods.some((mod) => mod.id === id)) {
        clearProblem(id, "build");
        clearProblem(id, "run");
        this.wanted.delete(id);
        this.remove(id);
      }
    this.list = mods;
    for (const mod of mods) {
      if (mod.error !== null) {
        const stays = mod.hash || this.running.has(mod.id) ? " Its last working version stays." : "";
        setProblem(mod.id, "build", `The mod “${mod.name}” could not be built.${stays}`, mod.error);
      } else clearProblem(mod.id, "build");
      // Without a build, a version that the app has from an earlier runner stays.
      if (mod.hash && mod.hash !== this.wanted.get(mod.id)) {
        this.wanted.set(mod.id, mod.hash);
        void this.load(mod, mod.hash);
      }
    }
  }

  private async load(mod: Mod, hash: string): Promise<void> {
    let entry: Entry;
    try {
      checkApi(mod);
      entry = await this.entryOf(mod, hash);
    } catch (e) {
      // The old version still runs.
      if (this.wanted.get(mod.id) !== hash) return;
      const stays = this.running.has(mod.id) ? " Its last working version stays." : "";
      setProblem(mod.id, "run", messageOf(e) + stays, modFrames(causeOf(e)));
      return;
    }
    if (this.wanted.get(mod.id) !== hash) return; // saved again meanwhile, or removed
    clearProblem(mod.id, "run");
    this.remove(mod.id);
    try {
      this.running.set(mod.id, { name: mod.name, hash, remove: loadMod(mod, entry, mod.id) });
    } catch (e) {
      setProblem(mod.id, "run", messageOf(e), modFrames(causeOf(e)));
    }
  }

  private async entryOf(mod: Mod, hash: string): Promise<Entry> {
    try {
      const module = await this.importModule(modUrl(mod.id, hash, ++this.loads));
      if (typeof module.default !== "function") throw new Error("its entry file has no function as its default export");
      return module.default as Entry;
    } catch (e) {
      throw new Error(`The mod “${mod.name}” could not load: ${messageOf(e)}.`, { cause: e });
    }
  }

  private remove(id: string): void {
    const running = this.running.get(id);
    this.running.delete(id);
    try {
      running?.remove();
    } catch (e) {
      const text = `The mod “${running?.name}” could not clean up its last version: ${messageOf(e)}`;
      setProblem(id, "run", text, modFrames(e));
    }
  }

  /** An error that nothing caught, such as in an event handler or a timer. It may be none of a mod's. */
  uncaught(error: unknown, file?: string): void {
    const build = modOf(error, file);
    const running = build && this.running.get(build.id);
    // A version that is gone can have left a timer. The person cannot do more about that one.
    if (!running || running.hash !== build.hash) return;
    setProblem(build.id, "run", `The mod “${running.name}” had an error: ${messageOf(error)}`, modFrames(error));
  }
}
