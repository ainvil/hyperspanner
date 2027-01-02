/** The text box of the session on screen, for what gives the keyboard back to it. */
export const composerField = () => document.querySelector<HTMLElement>(".composer-text");

/** Gives the keyboard back to the main area: to the page of a machine, or to the chat if none covers it. */
export const focusMain = (): void =>
  (document.querySelector<HTMLElement>(".machine-title") ?? composerField())?.focus();
