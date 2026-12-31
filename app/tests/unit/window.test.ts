import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test } from "vitest";
import { connectCommand, sshCommand } from "../../src/main/settings.ts";
import commands from "../../src/renderer/commands/index.ts";
import { activeCommands, loadMod } from "../../src/renderer/mods/registry.ts";
import { calledCommand, commandsOf, matching, typedCommand } from "../../src/renderer/session/commands.ts";
import { EMPTY_DRAFT, withReturned } from "../../src/renderer/session/drafts.ts";
import { tooMuch } from "../../src/renderer/session/pictures.ts";

test("what the host gives back goes into the draft once, however often it comes", () => {
  let draft = { ...EMPTY_DRAFT, text: "mine" };
  const returned = (text: string | null, ...images: string[]) => {
    draft = withReturned("s", draft, text, images);
    return [draft.text, ...draft.pictures.map((p) => "path" in p.picture && p.picture.path)];
  };
  expect(returned("one", "/a/1.png")).toEqual(["mine\n\none", "/a/1.png"]);
  expect(returned("one", "/a/1.png")).toEqual(["mine\n\none", "/a/1.png"]);
  expect(returned("one\n\ntwo", "/a/1.png", "/a/2.png")).toEqual(["mine\n\none\n\ntwo", "/a/1.png", "/a/2.png"]);
  expect(returned(null)).toEqual(["mine\n\none\n\ntwo", "/a/1.png", "/a/2.png"]);
  draft = EMPTY_DRAFT;
  returned("one");
  returned(null);
  expect(returned("one")).toEqual(["one\n\none"]); // the same text, sent and refused again
  expect(returned(null, "/a/3.png")).toEqual(["one\n\none", "/a/3.png"]); // a message of a picture only
});

test("the menu has the commands that the app can run, then those of the host and of pi", () => {
  const command = (name: string, source: "builtin" | "skill", handler: "host" | "client") => {
    return { name, source, handler, description: "" };
  };
  loadMod({ name: "app", api: 1 }, commands);
  const active = activeCommands();
  const all = commandsOf(active, [
    command("resume", "builtin", "client"),
    command("model", "builtin", "client"),
    command("new", "builtin", "client"),
    command("compact", "builtin", "host"),
    command("copy", "skill", "host"),
    command("skill:new-page", "skill", "host"),
  ]);
  const names = (typed: string) => matching(all, typed).map((c) => c.name);
  expect(names("")).toEqual([
    "new",
    "clear",
    "resume",
    "copy",
    "model",
    "thinking",
    "panel",
    "compact",
    "skill:new-page",
  ]);
  expect(names("NEW")).toEqual(["new", "skill:new-page"]);
  expect(names("resume")).toEqual(["resume"]);
  const templates = ["review-pr", "review", "pre-review"].map((name) => ({ name, description: "" }));
  expect(matching(templates, "review").map((c) => c.name)).toEqual(["review", "review-pr", "pre-review"]);
  expect(["/", "/co", "/co ", "co", "a /co", "/co\n"].map(typedCommand)).toEqual(["", "co", null, null, null, null]);
  const called = (text: string) => calledCommand(text, active);
  expect(called(" /new ")).toMatchObject({ command: { added: { value: { name: "new" } } }, args: "" });
  expect(called("/new a b")).toMatchObject({ args: "a b" });
  expect(["/news", "new", "/compact", "/new/x"].map(called)).toEqual([null, null, null, null]);
});

test("a message with more pictures than pi takes is not sent", () => {
  const pictures = (n: number, size: number) =>
    Array.from({ length: n }, () => ({ url: "", picture: { type: "image/png", bytes: new Uint8Array(size) } }));
  expect(tooMuch(pictures(20, 1))).toBeNull();
  expect(tooMuch(pictures(21, 1))).toContain("This one has 21");
  expect(tooMuch(pictures(4, 5 * 1024 * 1024))).toBeNull();
  expect(tooMuch(pictures(5, 4.5 * 1024 * 1024))).toContain("20 MiB in total");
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
