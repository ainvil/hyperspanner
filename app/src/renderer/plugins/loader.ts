// Loads the plugins in the server's list, and loads one again when it has another build.

import type { Plugin } from "../../shared/api.ts";
import { pluginUrl } from "../../shared/modules.ts";
import type { Entry } from "./api.ts";
import { clearProblem, messageOf, pluginFrames, pluginOf, setProblem } from "./problems.ts";
import { checkApi, loadPlugin } from "./registry.ts";

/** The plugin's own error, in one that names the plugin. */
const causeOf = (e: unknown) => (e instanceof Error ? e.cause : e);

/** What runs of a plugin. */
type Running = { name: string; hash: string; remove(): void };

export class PluginLoader {
  private importModule: (url: string) => Promise<{ default?: unknown }>;
  private list: Plugin[] = [];
  private running = new Map<string, Running>();
  /** The builds that the app has loaded or tried to, by plugin. */
  private wanted = new Map<string, string>();
  private loads = 0;

  constructor(importModule: (url: string) => Promise<{ default?: unknown }>) {
    this.importModule = importModule;
  }

  /** Takes the server's list. */
  update(plugins: Plugin[]): void {
    for (const { id } of this.list)
      if (!plugins.some((plugin) => plugin.id === id)) {
        clearProblem(id, "build");
        clearProblem(id, "run");
        this.wanted.delete(id);
        this.remove(id);
      }
    this.list = plugins;
    for (const plugin of plugins) {
      if (plugin.error !== null && !plugin.off) {
        const stays = plugin.hash ? " Its last working version stays." : "";
        setProblem(plugin.id, "build", `The plugin “${plugin.name}” could not be built.${stays}`, plugin.error);
      } else clearProblem(plugin.id, "build");
      if (plugin.hash && plugin.hash !== this.wanted.get(plugin.id)) {
        this.wanted.set(plugin.id, plugin.hash);
        void this.load(plugin, plugin.hash);
      }
      // The plugin is off, or has lost its app part and goes on with the one for the server.
      if (plugin.hash === null && this.wanted.delete(plugin.id)) {
        clearProblem(plugin.id, "run");
        this.remove(plugin.id);
      }
    }
  }

  private async load(plugin: Plugin, hash: string): Promise<void> {
    let entry: Entry;
    try {
      checkApi(plugin);
      entry = await this.entryOf(plugin, hash);
    } catch (e) {
      // The old version still runs.
      if (this.wanted.get(plugin.id) !== hash) return;
      const stays = this.running.has(plugin.id) ? " Its last working version stays." : "";
      setProblem(plugin.id, "run", messageOf(e) + stays, pluginFrames(causeOf(e)));
      return;
    }
    if (this.wanted.get(plugin.id) !== hash) return; // saved again meanwhile, or removed
    clearProblem(plugin.id, "run");
    this.remove(plugin.id);
    try {
      this.running.set(plugin.id, {
        name: plugin.name,
        hash,
        remove: loadPlugin(plugin, entry, { id: plugin.id, installed: Date.parse(plugin.created) }),
      });
    } catch (e) {
      setProblem(plugin.id, "run", messageOf(e), pluginFrames(causeOf(e)));
    }
  }

  private async entryOf(plugin: Plugin, hash: string): Promise<Entry> {
    try {
      const module = await this.importModule(pluginUrl(plugin.id, hash, ++this.loads));
      if (typeof module.default !== "function") throw new Error("its entry file has no function as its default export");
      return module.default as Entry;
    } catch (e) {
      throw new Error(`The plugin “${plugin.name}” could not load: ${messageOf(e)}.`, { cause: e });
    }
  }

  private remove(id: string): void {
    const running = this.running.get(id);
    this.running.delete(id);
    try {
      running?.remove();
    } catch (e) {
      const text = `The plugin “${running?.name}” could not clean up its last version: ${messageOf(e)}`;
      setProblem(id, "run", text, pluginFrames(e));
    }
  }

  /** An error that nothing caught, such as in an event handler or a timer. It may be none of a plugin's. */
  uncaught(error: unknown, file?: string): void {
    const build = pluginOf(error, file);
    const running = build && this.running.get(build.id);
    // A version that is gone can have left a timer. The person cannot do more about that one.
    if (!running || running.hash !== build.hash) return;
    setProblem(build.id, "run", `The plugin “${running.name}” had an error: ${messageOf(error)}`, pluginFrames(error));
  }
}
