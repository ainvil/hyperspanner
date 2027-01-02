// What the chat offers if pi lacks a login, if its login or the provider fails, and if it does not answer a stop.

import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, screenshot, send, startSession, status } from "./window.ts";

/** The text of pi 1.12.0 without any login. */
const NO_LOGIN =
  "No API key found for the selected model.\n\nUse /login to log into a provider via OAuth or API key. See:\n  /x/docs/providers.md\n  /x/docs/models.md";
const answer = (status: number, type: string, message: string) =>
  `${status} ${JSON.stringify({ type: "error", error: { type, message }, request_id: "req_011CieVb3" })}`;
const fails = (match: string, errorMessage: string) => ({
  match,
  steps: [{ assistant: { text: "", stopReason: "error", errorMessage } }],
});

const wayOut = (page: Page) => page.locator(".way-out");
const toast = (page: Page) => page.getByRole("log").locator(".toast");

/** In light and in dark. */
async function screenshots(page: Page, name: string): Promise<void> {
  if (!process.env.SCREENSHOTS) return;
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    await screenshot(page, `${name}-${colorScheme}`);
  }
}

test("without a login, the chat says once how to sign in, opens a terminal, and sends the message again", async ({
  machine,
}) => {
  const m = machine({ rejectPrompts: ".", rejectError: NO_LOGIN });
  const page = await m.open();
  await startSession(page);
  await send(page, "Fix the tests");
  await expect(wayOut(page)).toHaveText(
    /^Pi has no login on “.+”\. Open a terminal there, run pi, and sign in with \/login\. Then use \/reload here and send your message again\.Open a terminal$/,
  );
  await expectTimeline(page, ["pending: Fix the testsNot sent: Pi has no login on this machine.Send againDiscard"]);
  await expect(toast(page)).toHaveCount(0);
  await screenshots(page, "no-login");

  await wayOut(page).getByRole("button", { name: "Open a terminal" }).click();
  await expect(page.locator(".xterm-rows")).toContainText("$");
  await expect(page.locator(".xterm-helper-textarea")).toBeFocused();
  await screenshots(page, "no-login-terminal");

  writeFileSync(join(m.home, "scenario.json"), "{}"); // the person signs in there
  await send(page, "/reload");
  await expect(wayOut(page)).toHaveCount(0);
  await expect(status(page)).toHaveText("Ready");
  await page.getByRole("button", { name: "Send again" }).click();
  await expectTimeline(page, ["user: Fix the tests", "assistant: ok: Fix the tests"]);

  await page.getByRole("textbox", { name: "Message" }).fill("/login");
  await page.keyboard.press("Enter");
  await expect(wayOut(page)).toContainText("Open a terminal there, run pi, and sign in with /login.");
  await expectTimeline(page, ["user: Fix the tests", "assistant: ok: Fix the tests"]);
});

test("an error of the provider shows as a sentence, with the whole answer behind a click", async ({ machine }) => {
  const limit = answer(429, "rate_limit_error", "This request would exceed your account’s rate limit");
  const m = machine({
    prompts: [fails("limit", limit), fails("expired", answer(401, "authentication_error", "invalid x-api-key"))],
  });
  const page = await m.open();
  await startSession(page);
  await send(page, "limit");
  const sentence = "The limit of the provider is reached: This request would exceed your account’s rate limit.";
  await expectTimeline(page, ["user: limit", `assistant: ${sentence}Whole error`]);
  await expect(wayOut(page)).toHaveCount(0);
  await page.getByText("Whole error").click();
  await expect(page.locator(".raw-error .code")).toContainText(limit);

  await send(page, "expired");
  await expect(page.getByText("The provider did not accept pi's login, which may have expired.")).toBeVisible();
  await expect(wayOut(page)).toContainText("does not work any more. Open a terminal there");
  await expect(toast(page)).toHaveCount(0);
  await screenshots(page, "provider-errors");
});

test("if pi does not answer a stop, the chat says so and restarts it", async ({ machine }) => {
  const m = machine({
    default: [{ assistant: { text: "Working.", tools: [{ name: "bash", args: {} }] } }, { hang: true }],
  });
  const page = await m.open();
  await startSession(page);
  await send(page, "work");
  await expect(page.getByText("Working.")).toBeVisible();
  process.kill(m.piPid(), "SIGSTOP");
  await page.getByRole("button", { name: "Stop" }).click();
  await expect(wayOut(page)).toContainText("Pi has not answered the stop for ten seconds.");
  await screenshots(page, "no-answer");

  // The chat says why a restart failed, and no short message repeats it.
  writeFileSync(join(m.home, "scenario.json"), JSON.stringify({ startup: [{ crash: 3 }] }));
  await page.getByRole("button", { name: "Restart pi" }).click();
  await expect(page.locator(".chat-error")).toBeVisible();
  await expect(wayOut(page)).toHaveCount(0);
  await page.waitForTimeout(500);
  await expect(toast(page)).toHaveCount(0);

  writeFileSync(join(m.home, "scenario.json"), "{}");
  await send(page, "/reload");
  await expect(status(page)).toHaveText("Ready");
  await expect(page.locator(".chat-error")).toHaveCount(0);
});

test("a short message covers no button, and the person can close it", async ({ machine }) => {
  const page = await machine({}).open();
  await startSession(page);
  const show = () => send(page, "/new now"); // the command takes nothing
  const covered = () =>
    page.evaluate(() => {
      const message = document.querySelector(".toast")?.getBoundingClientRect();
      if (!message) return ["no message"];
      return [...document.querySelectorAll("button, select, [role=textbox]")].flatMap((el) => {
        const box = el.getBoundingClientRect();
        const apart =
          box.top >= message.bottom ||
          box.bottom <= message.top ||
          box.left >= message.right ||
          box.right <= message.left;
        return apart || el.closest(".toasts") || !box.width ? [] : [el.textContent];
      });
    });
  await show();
  await expect(toast(page)).toContainText("Nothing can follow /new.");
  expect(await covered()).toEqual([]);
  await page.getByRole("button", { name: "Show the panel" }).click();
  await page.setViewportSize({ width: 700, height: 500 }); // the panel lies over the chat
  expect(await covered()).toEqual([]);
  await screenshots(page, "short-message-narrow");
  await page.setViewportSize({ width: 1200, height: 800 });
  await screenshots(page, "short-message");
  await page.getByRole("button", { name: "Close this message" }).click();
  await expect(toast(page)).toHaveCount(0);
});
