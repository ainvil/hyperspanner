// The text for the composer (`editorText`, protocol.md "Text for the composer"): which chat view gets which text.

/** What goes back to the composer: a text with the paths of its images, and the chat view whose message it was (null: no view's). `extension`: an extension wrote it, not the person. */
export type Returned = { text: string; images?: string[]; view: string | null; extension?: true };
/** What a view has to put into its composer. `editorText` is null if no text waits. */
export type ForComposer = { editorText: string | null; editorImages: string[] };

/**
 * Each text goes to one chat view, and stays there until the view confirms it or is no longer connected.
 * It goes to the view that it came from. If that one isn't connected, it goes to the connected view that sent
 * the last request. While no view is connected, the text waits for the next one.
 */
export class EditorTexts {
  private texts: Returned[];
  /** The connected views, the one that sent the last request at the end. */
  private views: string[] = [];
  /** How many connections each view has: a view can connect again before the host notices that its old link is gone. */
  private links = new Map<string, number>();
  /** The view that sent the last request, connected or not. */
  private last: string | null = null;

  /** `kept`: what the chat's last host still had. */
  constructor(kept: Returned[] = []) {
    this.texts = kept;
  }

  /** The texts of the person, which the chat's next host needs. */
  get own(): Returned[] {
    return this.texts.filter((t) => !t.extension);
  }

  connected(view: string): void {
    const links = this.links.get(view) ?? 0;
    this.links.set(view, links + 1);
    if (links) return;
    if (view === this.last) this.views.push(view);
    else this.views.unshift(view);
    this.reassign();
  }

  disconnected(view: string): void {
    const links = (this.links.get(view) ?? 0) - 1;
    if (links > 0) {
      this.links.set(view, links);
      return;
    }
    this.links.delete(view);
    this.views = this.views.filter((v) => v !== view);
    this.reassign();
  }

  /** The person at this view asked for something. */
  asked(view: string): void {
    this.last = view;
    if (this.links.has(view)) this.views = [...this.views.filter((v) => v !== view), view];
  }

  add(texts: Returned[]): void {
    const some = texts.filter((t) => t.text || t.images?.length);
    this.texts.push(...some.map((t) => ({ ...t, view: t.view ?? this.current() })));
    this.reassign();
  }

  /** An extension's text: it replaces the last one of an extension that still waits for the view that sent the last request. */
  replace(text: string | null): void {
    const view = this.current();
    this.texts = this.texts.filter((t) => t.view !== view || !t.extension);
    if (text) this.add([{ text, view, extension: true }]);
  }

  /** The view has put its text into the composer. */
  ack(view: string): void {
    this.texts = this.texts.filter((t) => t.view !== view);
  }

  /** The extensions' texts go with their session. */
  clearExtensions(): void {
    this.texts = this.own;
  }

  for(view: string): ForComposer {
    const mine = this.texts.filter((t) => t.view === view);
    const texts = mine.map((t) => t.text).filter(Boolean);
    return { editorText: texts.join("\n\n") || null, editorImages: mine.flatMap((t) => t.images ?? []) };
  }

  private current(): string | null {
    return this.views.at(-1) ?? this.last;
  }

  /** Texts whose view isn't connected go to another one, after the texts which that one already has: a client adds only what is new at the end. */
  private reassign(): void {
    if (!this.views.length) return;
    const here = (t: Returned) => t.view !== null && this.links.has(t.view);
    const moved = this.texts.filter((t) => !here(t)).map((t) => ({ ...t, view: this.current() }));
    if (moved.length) this.texts = [...this.texts.filter(here), ...moved];
  }
}
