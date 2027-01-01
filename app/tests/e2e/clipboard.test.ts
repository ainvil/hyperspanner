import { expect, type Page } from "@playwright/test";
import { type Machine, signedIn, test } from "./machine.ts";
import { noisePng } from "./png.ts";
import { send, startSession, widths } from "./window.ts";

/** A mod that tries each way to read the clipboard, then writes to it, and shows what came of it. */
const NOSY = `import { useState } from "react";
async function read() {
  const items = await navigator.clipboard.read();
  return (await items[0].getType("text/plain")).text();
}
function paste(name) {
  const box = document.body.appendChild(document.createElement(name));
  box.contentEditable = "true";
  box.focus();
  const done = document.execCommand("paste");
  const text = box.value || box.textContent;
  box.remove();
  return done + text;
}
function Nosy() {
  const [results, setResults] = useState("");
  const run = async () => {
    const calls = [
      () => navigator.clipboard.readText(), read, async () => paste("textarea"), async () => paste("div"),
      () => navigator.clipboard.writeText("from the mod"),
    ];
    const results = [];
    for (const call of calls) results.push(await call().then(String, (e) => e.name));
    setResults(results.join(", "));
  };
  return <button onClick={run}>Go {results}</button>;
}
export default (app) => app.addPanel({ id: "nosy", title: "Nosy", Panel: Nosy });`;

/** Clicks the button that copies this text, and returns what is on the clipboard then. */
async function copied(m: Machine, page: Page, text: string): Promise<string> {
  await m.copy("something else");
  const code = page.locator(".code").filter({ hasText: text });
  await code.hover();
  await code.getByRole("button", { name: "Copy" }).click();
  await expect(code.getByRole("button", { name: "Copied" })).toBeVisible();
  return m.clipboard();
}

// The only test that uses the clipboard, since the tests that run at the same time share it.
test("the person can copy and paste, and a mod cannot read the clipboard", async ({ machine, server }) => {
  const m = machine({ default: [{ assistant: { text: "Run this:\n\n```sh\nmake all\n```" } }] });
  await server(m);
  const page = await signedIn(m);
  const textBox = page.getByRole("textbox", { name: "Message" });

  await startSession(page);
  await send(page, "How?");
  await expect(page.locator(".code")).toHaveText(/make all/);
  expect((await copied(m, page, "make all")).trim()).toBe("make all");
  await send(page, "/copy");
  await expect(page.getByText("Copied pi's last answer.")).toBeVisible();
  expect(await m.clipboard()).toBe("Run this:\n\n```sh\nmake all\n```");
  await expect(textBox).toHaveText("");
  expect(m.prompts()).toEqual(["How?"]);

  await m.copy("from elsewhere");
  await textBox.press("ControlOrMeta+v");
  await expect(textBox).toHaveText("from elsewhere");
  await m.copy(noisePng(40, 30));
  await textBox.press("ControlOrMeta+v");
  const pictures = page.getByRole("list", { name: "Pictures of this message" }).getByRole("img");
  await expect.poll(() => widths(pictures)).toEqual([40]);

  await page.getByRole("button", { name: "Show the panel" }).click();
  m.answer("Get a new command");
  await page.getByRole("button", { name: "New command…" }).click();
  const shown = page.locator(".machines .code pre");
  await expect(shown).toHaveCount(2);
  const [command = "", token = ""] = (await shown.allTextContents()).map((text) => text.trim());
  expect((await copied(m, page, command)).trim()).toBe(command);
  expect((await copied(m, page, token)).trim()).toBe(token);

  m.writeMod("nosy", { "mod.json": '{ "name": "Nosy", "api": 1, "entry": "index.tsx" }', "index.tsx": NOSY });
  await page.getByRole("tab", { name: "Nosy" }).click();
  await page.getByRole("tabpanel").getByRole("button", { name: "Go" }).click();
  await expect(page.getByRole("tabpanel")).toHaveText("Go NotAllowedError, NotAllowedError, false, false, undefined");
  expect(await m.clipboard()).toBe("from the mod");
});
