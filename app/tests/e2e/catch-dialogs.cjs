// Electron loads this before the app. It writes an error box to a file, since nobody could close the box in a test.

const { appendFileSync } = require("node:fs");
const { join } = require("node:path");
const { dialog } = require("electron");

dialog.showErrorBox = (title, text) =>
  appendFileSync(join(process.env.HOME, "dialogs.jsonl"), `${JSON.stringify({ title, text })}\n`);
