// Electron loads this before the app. It writes to files what would leave the app, since nobody could close an error
// box in a test, and a browser that the app starts keeps the app from ending.

const { appendFileSync } = require("node:fs");
const { join } = require("node:path");
const { dialog, shell } = require("electron");

const note = (file, value) => appendFileSync(join(process.env.HOME, file), `${JSON.stringify(value)}\n`);

dialog.showErrorBox = (title, text) => note("dialogs.jsonl", { title, text });
shell.openExternal = async (url) => note("links.jsonl", url);
