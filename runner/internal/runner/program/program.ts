// The module `hyperspanner/program`, which the server part of a plugin imports from.

/** The entry function of the server part, which its file exports as the default. It runs once after each start. */
export type Program = () => void | Promise<void>;
