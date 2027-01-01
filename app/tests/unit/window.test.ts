import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test } from "vitest";
import { readSettings, sshCommand } from "../../src/main/settings.ts";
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

test("the settings file names the server or the machine, and the environment can replace it", () => {
  const dir = mkdtempSync(join(tmpdir(), "hs-settings-"));
  const file = join(dir, "settings.json");
  const read = (text: string) => {
    writeFileSync(file, text);
    return readSettings(file, {});
  };
  expect(() => readSettings(file, {})).toThrow("does not exist yet");
  expect(() => read('{"machine": "devbox",}')).toThrow("not valid JSON");
  expect(() => read('{"host": "devbox"}')).toThrow('no "machine"');
  expect(() => read('{"machine": "devbox", "server": "https://hs.example"}')).toThrow("Remove one");
  expect(read('{"server": "https://hs.example/"}')).toEqual({ server: "https://hs.example" });
  expect(read('{"machine": "devbox"}')).toMatchObject({
    command: { install: expect.stringMatching(/install\.sh \| sh -s devbox$/) },
  });
  expect(readSettings(file, { HYPERSPANNER_SERVER: "https://hs.example" })).toEqual({ server: "https://hs.example" });
  expect(readSettings(file, { HYPERSPANNER_CONNECT: "other command" })).toMatchObject({
    command: { args: ["-c", "exec other command"] },
  });
  rmSync(dir, { recursive: true });
});

test("the server's address is https://, or one of this computer", () => {
  const read = (address: string) => () => readSettings("", { HYPERSPANNER_SERVER: address });
  for (const good of ["https://hs.example:8443", "http://127.0.0.1:80", "http://localhost:1", "http://[::1]:1"])
    expect(read(good), good).not.toThrow();
  const notSafe = ["http://hs.example", "http://127.0.0.1.hs.example", "http://localhost.example", "ws://localhost"];
  for (const bad of [...notSafe, "hs.example"]) expect(read(bad), bad).toThrow("has to start with https://");
  for (const bad of [
    "https://hs.example/app",
    "https://ada@hs.example",
    "https://hs.example/?a",
    "https://hs.example#a",
  ])
    expect(read(bad), bad).toThrow("more than a host and a port");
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
