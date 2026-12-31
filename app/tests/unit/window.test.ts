import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test } from "vitest";
import { connectCommand, sshCommand } from "../../src/main/settings.ts";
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
  expect(connectCommand(file, {}).install).toMatch(/install\.sh \| sh -s devbox$/);
  expect(connectCommand(file, { HYPERSPANNER_CONNECT: "other command" }).args).toEqual(["-c", "exec other command"]);
  rmSync(dir, { recursive: true });
});

test("the app's SSH connection is its own and has a keep-alive, whatever the person's SSH config says", () => {
  const dir = mkdtempSync(join(tmpdir(), "hs-ssh-"));
  const config = join(dir, "config");
  writeFileSync(config, `Host *\n  ControlMaster auto\n  ControlPath ${dir}/%C\n  ServerAliveInterval 0\n`);
  // With -G, ssh prints the settings that it would use, and does not connect.
  const { file, args } = sshCommand("devbox");
  const used = execFileSync(file, ["-G", "-F", config, ...args], { encoding: "utf8" }).split("\n");
  expect(used).toEqual(expect.arrayContaining(["serveraliveinterval 5", "serveralivecountmax 2"]));
  expect(used.filter((line) => line.startsWith("controlpath "))).toEqual([]);
  rmSync(dir, { recursive: true });
});
