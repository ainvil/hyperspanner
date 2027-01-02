// Errors in words: pi 1.12.0's own texts about logins, and the answers of providers as their libraries put them into an error.

import assert from "node:assert/strict";
import { test } from "node:test";
import { explainError } from "../src/errors.ts";

const HELP =
  "Use /login to log into a provider via OAuth or API key. See:\n  /x/docs/providers.md\n  /x/docs/models.md";

test("pi's texts about a missing login say so, without its advice to use /login", () => {
  const all = {
    [`No API key found for the selected model.\n\n${HELP}`]: "Pi has no login on this machine.",
    [`No API key found for anthropic.\n\n${HELP}`]: "Pi has no login for anthropic on this machine.",
    [`No model selected.\n\n${HELP}\n\nThen use /model to select a model.`]: "Pi has no login on this machine.",
    [`No models available. ${HELP}`]: "Pi has no login on this machine.",
    'No API key found for "openai"': "Pi has no login for openai on this machine.",
    "No API key for z.ai/glm-5": "Pi has no login for z.ai/glm-5 on this machine.",
  };
  for (const [error, text] of Object.entries(all)) assert.deepEqual(explainError(error), { text, login: "missing" });
});

test("errors about a login that does not work name it, and keep the whole error", () => {
  const unusable = (of: string) =>
    `Pi could not use its login${of}. It may have expired, or the machine has no network.`;
  const refused = "The provider did not accept pi's login, which may have expired.";
  const all = {
    "Authentication failed for \"anthropic\". Credentials may have expired or network is unavailable. Run '/login anthropic' to re-authenticate.":
      unusable(" for anthropic"),
    "OAuth refresh failed for openai-codex": unusable(" for openai-codex"),
    "Meta session expired (status 401). Run `/login meta` to sign in again.": unusable(""),
    "Kimi Code token refresh unauthorized (status 401)": unusable(""),
    '401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_1"}':
      refused,
    "401 Incorrect API key provided: sk-1. You can find your API key at https://platform.openai.com.": refused,
    '{"error":{"code":401,"message":"Request had invalid credentials.","status":"UNAUTHENTICATED"}}': refused,
  };
  for (const [error, text] of Object.entries(all))
    assert.deepEqual(explainError(error), { text, raw: error, login: "expired" });
});

test("the answer of a provider becomes a sentence with its message, whatever its form", () => {
  const statuses = {
    400: "refused the request",
    403: "refused the request",
    429: "limit",
    500: "problem",
    529: "overloaded",
  };
  const messages = [
    "Try again in 5 s",
    "Credit balance is too low.",
    'The field "model" {x} is wrong',
    'tools.0: the schema {"items":"x"} is wrong',
    "Zu viele Anfragen…",
  ];
  // How the libraries of Anthropic, OpenAI and Google write it, a proxy's plain object, and an answer in an answer.
  const forms: ((status: number, message: string) => string)[] = [
    (s, message) => `${s} ${JSON.stringify({ type: "error", error: { type: "api_error", message }, request_id: "r" })}`,
    (s, message) => `${s} ${JSON.stringify({ message, code: null })}`,
    (s, message) => `${s} ${message}`,
    (s, message) => JSON.stringify({ error: { code: s, message, status: "OTHER" } }, null, 2),
    (s, message) => `Codex error: ${JSON.stringify([{ error: { code: s, message } }])}`,
    (s, message) => `Error: ${s} ${JSON.stringify({ error: message })}`,
    (s, message) => JSON.stringify({ error: { code: s, message: JSON.stringify({ error: { code: s, message } }) } }),
  ];
  for (const [status, what] of Object.entries(statuses))
    for (const message of messages)
      for (const form of forms) {
        const error = form(Number(status), message);
        const { text, raw, login } = explainError(error);
        assert.ok(text.includes(what), `${error} → ${text}`);
        assert.ok(text.includes(message), `${error} → ${text}`);
        assert.match(text, /^The .*[.…]$/s);
        assert.doesNotMatch(text, /"(error|message|type)"/);
        assert.equal(raw, error);
        assert.equal(login, undefined);
      }
});

test("an answer without a message still gives a sentence", () => {
  const all = {
    '429 {"type":"error","error":{"type":"rate_limit_error","message":"Error"}}':
      "The limit of the provider is reached. Try again later.",
    "429 status code (no body)": "The limit of the provider is reached. Try again later.",
    '{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}':
      "The provider is overloaded. Try again later.",
    "502 <html><body>Bad gateway</body></html>": "The provider has a problem.",
    "{}": "The provider answered with an error.",
  };
  for (const [error, text] of Object.entries(all)) assert.deepEqual(explainError(error), { text, raw: error });
});

test("any other error stays as it is", () => {
  for (const error of [
    "overloaded",
    "Pi exited",
    "You have hit your ChatGPT usage limit (plus plan). Try again in ~12 min.",
    "Cannot read the template {name}",
    'Invalid config: {"model":"x","message":"boom"}',
    "4096 tokens are too few",
    "fetch failed",
    "",
  ])
    assert.deepEqual(explainError(error), { text: error });
});
