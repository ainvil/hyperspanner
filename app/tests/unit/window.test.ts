import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test } from "vitest";
import { connectCommand } from "../../src/main/settings.ts";
import { takeReturned } from "../../src/renderer/session/drafts.ts";

test("text that the host gives back goes into the draft once, however often it comes", () => {
  const draft = { text: "", returned: "" };
  expect(takeReturned(draft, "one")).toBe("one");
  expect(takeReturned(draft, "one")).toBeNull();
  expect(takeReturned(draft, "one\n\ntwo")).toBe("two");
  expect(takeReturned(draft, null)).toBeNull();
  expect(takeReturned(draft, "one")).toBe("one"); // the same text, sent and refused again
});

test("the settings file names the machine, and the environment can replace the whole command", () => {
  const dir = mkdtempSync(join(tmpdir(), "hs-settings-"));
  const file = join(dir, "settings.json");
  expect(() => connectCommand(file, {})).toThrow("does not exist yet");
  writeFileSync(file, '{"machine": "devbox",}');
  expect(() => connectCommand(file, {})).toThrow("not valid JSON");
  writeFileSync(file, '{"host": "devbox"}');
  expect(() => connectCommand(file, {})).toThrow('no "machine"');
  writeFileSync(file, '{"machine": "devbox"}');
  expect(connectCommand(file, {}).args.slice(-3)).toEqual(["--", "devbox", "~/.local/bin/hyperspanner-runner connect"]);
  expect(connectCommand(file, { HYPERSPANNER_CONNECT: "other command" }).args).toEqual(["-c", "exec other command"]);
  rmSync(dir, { recursive: true });
});
