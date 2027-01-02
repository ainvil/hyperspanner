// What the tests do and see in the app's window.

import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";

/** `project`: what the person picks there, which the dialog only asks if they have projects. */
export async function startSession(
  page: Page,
  folder = "~/project",
  machine?: string,
  project?: string,
): Promise<void> {
  await page.getByRole("button", { name: "New session", exact: true }).click();
  if (project) await page.getByRole("dialog").getByLabel("Project", { exact: true }).selectOption({ label: project });
  if (machine) await page.getByRole("dialog").getByLabel("Machine", { exact: true }).selectOption({ label: machine });
  await page.getByLabel("Folder on the machine").fill(folder);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  await expect(status(page)).toHaveText("Ready");
}

export const openPanel = (page: Page) => page.getByRole("button", { name: "Show the panel" }).click();
/** The machines in the sidebar. */
export const machines = (page: Page) =>
  page.getByRole("region", { name: "Machines", exact: true }).getByRole("listitem");
/** The page of the machine on screen. */
export const machinePage = (page: Page) => page.getByRole("region", { name: /^Machine / });
/** Opens the page of the machine with this name, or of the only one. */
export async function openMachine(page: Page, name?: string): Promise<Locator> {
  const named = name === undefined ? {} : { has: page.getByText(name, { exact: true }) };
  await machines(page).filter(named).getByRole("button").click();
  await expect(machinePage(page).getByRole("region", { name: "Overview" })).toBeVisible();
  return machinePage(page);
}

/** The sessions in the list. */
export const sessions = (page: Page) => page.getByRole("navigation").locator(".session");

/** The state of the open session, in its header. */
export const status = (page: Page) => page.locator(".chat-status");

/** The ID that the open session has on its machine. */
export const sessionId = (page: Page) =>
  page.evaluate(() => localStorage.getItem("selected session")?.split("/")[1] ?? "");

/** Above the chat, while the app cannot reach the server, or the machine of the session on screen. */
export const noConnection = (page: Page) => page.locator(".connection").getByText("No connection to");

export async function send(page: Page, text: string): Promise<void> {
  await page.getByRole("textbox", { name: "Message" }).fill(text);
  await page.keyboard.press("Enter");
}

/** Pastes or drops a file into the text box, as the system would hand it over. */
export async function give(page: Page, how: "paste" | "drop", name: string, type: string, file: Buffer): Promise<void> {
  const box = page.getByRole("textbox", { name: "Message" });
  await box.evaluate(
    (el, { how, name, type, data }) => {
      const files = new DataTransfer();
      files.items.add(new File([Uint8Array.from(atob(data), (c) => c.charCodeAt(0))], name, { type }));
      const options = { bubbles: true, cancelable: true };
      if (how === "paste") el.dispatchEvent(new ClipboardEvent("paste", { ...options, clipboardData: files }));
      else el.dispatchEvent(new DragEvent("drop", { ...options, dataTransfer: files }));
    },
    { how, name, type, data: file.toString("base64") },
  );
}

/** The widths in pixels of the pictures that the locator finds, 0 for one that is not loaded. */
export function widths(pictures: Locator): Promise<number[]> {
  return pictures.evaluateAll((all) => all.map((img) => (img as HTMLImageElement).naturalWidth));
}

/**
 * Each item on screen as its kind and text, in the order of the screen: the list reuses its elements in any order.
 * The state of a tool call is left out, since the time that it took differs from run to run.
 */
export async function timeline(page: Page): Promise<string[]> {
  return page.locator(".item").evaluateAll((items) =>
    items
      .map((it) => {
        const copy = it.cloneNode(true) as HTMLElement;
        for (const state of copy.querySelectorAll(".card-state")) state.remove();
        return { top: it.getBoundingClientRect().top, text: `${copy.dataset.kind}: ${copy.textContent}` };
      })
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
