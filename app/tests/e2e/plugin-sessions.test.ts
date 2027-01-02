// What a plugin does with sessions, and how the app shows that.

import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { screenshot, send, status } from "./window.ts";

/** Lists the sessions, and has a button for each thing that the plugin does by itself. */
const TRIAGE = {
  "plugin.json": JSON.stringify({ name: "Morning triage", api: 2, app: "index.tsx" }),
  "index.tsx": `import { type Entry, listMachines, useSessions } from "hyperspanner";
import { useState } from "react";

export default ((app) => {
  function Triage() {
    const sessions = useSessions();
    const [answer, setAnswer] = useState("");
    const start = async () => {
      const [machine] = await listMachines();
      await app.startSession({ machine: machine!.id, folder: "~/project", title: "Overnight failures", message: "Look at the logs" });
    };
    const read = async (id: string) => {
      const { items } = await app.readSession(id);
      setAnswer(items.map((i) => i.kind + " " + (i.fromPlugin ?? "-") + ": " + i.text).join(" | "));
    };
    return (
      <>
        <button type="button" onClick={start}>Triage now</button>
        <ul aria-label="All sessions">
          {sessions?.map((s) => (
            <li key={s.id}>
              {s.title ?? "New session"}, {s.phase}, {s.asks ? "asks" : "quiet"}, by {s.startedByPlugin ?? "nobody else"}
              <button type="button" onClick={() => app.sendMessage(s.id, "Any news?")}>Ask</button>
              <button type="button" onClick={() => read(s.id)}>Read</button>
              <button type="button" onClick={() => app.archiveSession(s.id)}>Archive</button>
            </li>
          ))}
        </ul>
        <p role="status" aria-label="Answer">{answer}</p>
      </>
    );
  }
  app.addPanel({ id: "triage", title: "Triage", Panel: Triage });
}) satisfies Entry;
`,
};
const SCENARIO = {
  prompts: [{ match: "delete", steps: [{ dialog: { method: "confirm", title: "Delete it?" } }] }],
  default: [{ assistant: { text: "Fine." } }],
};

const row = (page: Page, title: string) =>
  page
    .getByRole("navigation")
    .getByRole("listitem")
    .filter({ has: page.locator(".session-title", { hasText: title }) });

test("a plugin lists the sessions, and the app names the plugin that started one or wrote to it", async ({
  machine,
}) => {
  const m = machine(SCENARIO);
  const page = await m.open();
  await m.makeSession("mine");
  await page.getByRole("navigation").locator(".session").first().click();
  await send(page, "delete the old logs");
  await m.linkPlugin("triage", TRIAGE);
  const listed = page.getByRole("list", { name: "All sessions" }).getByRole("listitem");
  await expect(listed).toHaveText([/^delete the old logs, working, asks, by nobody else/]);
  await listed.getByRole("button", { name: "Ask" }).click();
  await expect(page.getByRole("list", { name: "Queued messages" })).toContainText(
    "From the plugin “Morning triage”: Any news?",
  );

  await page.getByRole("button", { name: "Triage now" }).click();
  await expect(listed).toHaveText([/^delete the old logs/, /^Overnight failures, idle, quiet, by triage/]);
  // The session on screen stays.
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("delete the old logs");
  const started = row(page, "Overnight failures");
  await expect(started).toContainText("Started by the plugin “Morning triage”");
  await started.locator(".session").click();
  await expect(page.locator(".chat-header")).toContainText("Started by the plugin “Morning triage”");
  const messages = page.getByRole("region", { name: "Message of a plugin" });
  await expect(messages).toHaveText([/^From the plugin “Morning triage”\s*Look at the logs$/]);

  // The person's own message looks as ever, also if the plugin writes too.
  await send(page, "Thanks");
  await expect(status(page)).toHaveText("Ready");
  await listed.nth(1).getByRole("button", { name: "Ask" }).click();
  await expect(messages).toHaveCount(2);
  await expect(messages.nth(1)).toContainText("Any news?");
  await expect(page.locator(".user-text")).toHaveText(["Thanks"]);
  await expect(status(page)).toHaveText("Ready");
  await screenshot(page, "plugin-session");
  await listed.nth(1).getByRole("button", { name: "Read" }).click();
  await expect(page.getByRole("status", { name: "Answer" })).toHaveText(
    "user triage: Look at the logs | assistant -: Fine. | user -: Thanks | assistant -: Fine. | user triage: Any news? | assistant -: Fine.",
  );

  // A plugin that is gone has only its ID.
  await m.removePlugin("triage");
  await expect(started).toContainText("Started by the plugin “triage”");
});
