// What the tests do and see in the app's window.

import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page } from "@playwright/test";

export async function startSession(page: Page, folder = "~/project"): Promise<void> {
  await page.getByRole("button", { name: "New session" }).click();
  await page.getByLabel("Folder on the machine").fill(folder);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  await expect(status(page)).toHaveText("Ready");
}

/** The state of the open session, in its header. */
export const status = (page: Page) => page.locator(".chat-status");

/** The ID of the open session. */
export const sessionId = (page: Page) => page.evaluate(() => localStorage.getItem("selected session") ?? "");

export async function send(page: Page, text: string): Promise<void> {
  await page.getByRole("textbox", { name: "Message" }).fill(text);
  await page.keyboard.press("Enter");
}

/** Each item on screen as its kind and text, in the order of the screen: the list reuses its elements in any order. */
export async function timeline(page: Page): Promise<string[]> {
  return page.locator(".item").evaluateAll((items) =>
    items
      .map((it) => ({
        top: it.getBoundingClientRect().top,
        text: `${(it as HTMLElement).dataset.kind}: ${it.textContent}`,
      }))
      .sort((a, b) => a.top - b.top)
      .map((it) => it.text),
  );
}

export async function expectTimeline(page: Page, items: string[], timeout?: number): Promise<void> {
  await expect.poll(() => timeline(page), { timeout }).toEqual(items);
}

/** Where the tests put screenshots, if the person who runs them asks for some. */
export async function screenshot(page: Page, name: string): Promise<void> {
  const folder = process.env.SCREENSHOTS;
  if (!folder) return;
  mkdirSync(folder, { recursive: true });
  await page.screenshot({ path: join(folder, `${name}.png`) });
}
