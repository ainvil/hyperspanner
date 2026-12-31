import { expect } from "@playwright/test";
import { test } from "./machine.ts";
import { expectTimeline, send, startSession } from "./window.ts";

test("the person changes the model and the thinking level, and sees only the levels that the model has", async ({
  machine,
}) => {
  const page = await machine({ model: "anthropic/claude-haiku-4-5", thinkingLevel: "low" }).open();
  await startSession(page);
  const model = page.getByRole("combobox", { name: /^Model:/ });
  const thinking = page.getByRole("combobox", { name: /^Thinking level:/ });
  const levels = page.getByRole("option");
  await expect(thinking).toHaveText("Thinking low");
  await thinking.click();
  await expect(levels).toHaveText(["off", "minimal", "low", "medium", "high"]);
  await levels.filter({ hasText: "high" }).click();
  await expect(thinking).toHaveText("Thinking high");
  await expect(page.getByRole("textbox", { name: "Message" })).toBeFocused();

  await expect(model).toHaveText("Claude Haiku 4.5");
  await model.press("Enter");
  await expect(page.getByRole("option", { name: "GPT-5.6 Luna" })).toBeVisible();
  await page.keyboard.type("openai luna");
  await expect(page.getByRole("option")).toHaveCount(1);
  await page.keyboard.press("Enter");
  await expect(model).toHaveText("GPT-5.6 Luna");
  await expect(page.getByRole("textbox", { name: "Message" })).toBeFocused();
  await thinking.click();
  await expect(levels).toHaveText(["off", "low", "medium", "high", "xhigh", "max"]);
  await page.keyboard.press("Escape");

  await model.click();
  await page.getByRole("option", { name: /Tiny/ }).click();
  await expect(model).toHaveText("Tiny (no reasoning)");
  await expect(thinking).toHaveCount(0);
});

test("/model and /thinking open the pickers", async ({ machine }) => {
  const page = await machine({ model: "anthropic/claude-haiku-4-5", thinkingLevel: "low" }).open();
  await startSession(page);
  const message = page.getByRole("textbox", { name: "Message" });
  const search = page.getByRole("combobox", { name: "Search models" });
  const thinking = page.getByRole("combobox", { name: /^Thinking level:/ });

  await message.pressSequentially("/thi");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("option", { name: "low" })).toBeFocused();
  await expect(message).toHaveText("");
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await expect(thinking).toHaveText("Thinking medium");
  await expect(message).toBeFocused();

  await message.fill("/model");
  await page.getByRole("button", { name: "Send" }).click();
  await expect(search).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(search).toHaveCount(0);
  await expect(message).toBeFocused();

  await message.pressSequentially("/model");
  await page.keyboard.press("Enter");
  await expect(search).toBeFocused();
  await page.keyboard.type("tiny");
  await expect(page.getByRole("option")).toHaveCount(1);
  await page.keyboard.press("Enter");
  await expect(thinking).toHaveCount(0);
  await expect(message).toBeFocused();
  await message.pressSequentially("/thinking");
  await page.keyboard.press("Enter");
  await expect(page.getByText("This model has no thinking levels to choose from.")).toBeVisible();
});

test("the context and the cost change after a run", async ({ machine }) => {
  const page = await machine({
    prompts: [{ match: "more", steps: [{ assistant: { text: "Much.", inputTokens: 170_000 } }] }],
    default: [{ assistant: { text: "Fine.", inputTokens: 50_000 } }],
  }).open();
  await startSession(page);
  const context = page.getByRole("meter", { name: "Context" }).locator(".context-text");
  const cost = page.locator(".cost");
  await expect(context).toHaveText("– of 200K");
  await send(page, "hello");
  await expect(context).toHaveText("25% of 200K");
  await expect(cost).toHaveText("$0.050");
  await send(page, "more");
  await expect(context).toHaveText("85% of 200K");
  await expect(cost).toHaveText("$0.220");
});

test("the statuses and lists of extensions show as plain text", async ({ machine }) => {
  const page = await machine({
    startup: [
      { ui: { method: "setStatus", statusKey: "plan", statusText: "\u001b[32mplan\u001b[39m mode" } },
      { ui: { method: "setWidget", widgetKey: "above", widgetLines: ["Running:", "\u001b[1m  tests\u001b[22m"] } },
      { ui: { method: "setWidget", widgetKey: "below", widgetLines: ["1 process"], widgetPlacement: "belowEditor" } },
    ],
    default: [
      { ui: { method: "setStatus", statusKey: "plan" } },
      { ui: { method: "setWidget", widgetKey: "above" } },
      { assistant: { text: "Fine." } },
    ],
  }).open();
  await startSession(page);
  const widgets = page.locator(".widget");
  await expect(page.locator(".statuses")).toHaveText("plan mode");
  await expect(widgets).toHaveText(["Running:\n  tests", "1 process"]);
  await send(page, "hello");
  await expectTimeline(page, ["user: hello", "assistant: Fine."]);
  await expect(page.locator(".statuses li")).toHaveCount(0);
  await expect(widgets).toHaveText(["1 process"]);
});
