// Electron loads this before the app. It writes to files what would leave the app, since nobody could close an error
// box in a test, and a browser that the app starts keeps the app from ending. A question gets the answer that the test
// has written to the file `answer`, the text of a button, or else a no.

const { appendFileSync, existsSync, readFileSync } = require("node:fs");
const { join } = require("node:path");
const { dialog, shell } = require("electron");

const note = (file, value) => appendFileSync(join(process.env.HOME, file), `${JSON.stringify(value)}\n`);

dialog.showErrorBox = (title, text) => note("dialogs.jsonl", { title, text });
dialog.showMessageBox = async (...args) => {
  const { message, detail, buttons, cancelId } = args.at(-1);
  note("questions.jsonl", { message, detail });
  const file = join(process.env.HOME, "answer");
  return { response: existsSync(file) ? buttons.indexOf(readFileSync(file, "utf8")) : cancelId };
};
shell.openExternal = async (url) => note("links.jsonl", url);
