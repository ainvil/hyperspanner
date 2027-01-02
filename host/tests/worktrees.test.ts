// What extension/hyperspanner-worktrees.ts does in a chat with the real pi: real-pi.ts says how the tests start it.
// The tests write the runner's file about the session themselves. A test of the runner has the real one
// (TestWorktreeWithRealPi in runner/internal/runner/mcp_test.go).
import assert from "node:assert/strict";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { type TestContext, test } from "node:test";
import { fakeRunner, git, type Host, idle, sleep, tempDir } from "./harness.ts";
import { PROCESSES, packageMissing, piMissing, SUBAGENTS, start } from "./real-pi.ts";

const opts = { skip: piMissing(), timeout: 120_000 };
const withPackages = { ...opts, skip: opts.skip || packageMissing };

type Call = { tool: string; args: object };
const bash = (command: string): Call => ({ tool: "bash", args: { command } });
const write = (path: string): Call => ({ tool: "write", args: { path, content: "new\n" } });
/** A message that has the scripted model make these tool calls, one in each answer. */
const run = (...calls: Call[]) => calls.map((c) => `${c.tool} ${JSON.stringify(c.args)}`).join("\nthen {}\n");
const agent = (calls: Call[], background = false): Call => ({
  tool: "Agent",
  args: {
    subagent_type: "general-purpose",
    description: "Help",
    prompt: run(...calls),
    run_in_background: background,
  },
});

function put(path: string, text = "old\n"): string {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, text);
  return path;
}

/** Makes a repo with one commit, which has the files `a` and `b` and ignores the folder `out/`. */
function repo(path: string): string {
  put(join(path, "a"));
  put(join(path, "b"));
  put(join(path, ".gitignore"), "out/\n");
  git(path, "init", "--quiet");
  git(path, "add", ".");
  git(path, "commit", "--quiet", "--message", "first");
  return path;
}

/** Starts a chat in the repo `x`, beside which the test can make others. The `started` are the variables of the script `start`. */
async function chat(t: TestContext, settings: object = {}, started: Record<string, string> = {}) {
  const root = realpathSync(tempDir("worktrees-"));
  const x = repo(join(root, "x"));
  const home = realpathSync(tempDir("worktrees-"));
  t.after(await fakeRunner(join(home, "state"), () => ({ ok: true, data: { variables: started } })));
  const open = async (dir = home) => {
    const files = { "settings.json": JSON.stringify(settings) };
    const h = await start("worktrees", files, { cwd: x, runner: "/bin/false", dir });
    t.after(() => h.stop());
    return h;
  };
  const h = await open();
  const file = join(h.stateDir, "sessions", `${h.chat}.json`);
  return { root, x, h, open, session: (s: object) => put(file, JSON.stringify(s)) };
}

/** Sends the calls, and returns the results of the tools once the run has ended. */
async function results(h: Host, ...calls: Call[]): Promise<any[]> {
  const old = new Set(h.items("tool").map((i) => i.id));
  await h.client.req("send", { text: run(...calls) });
  const isNew = (x: any) => x.items.filter((i: any) => i.kind === "tool" && !old.has(i.id));
  await h.client.waitFor((x: any) => idle(x) && isNew(x).length >= calls.length, 60_000, "the end of the run");
  return isNew(h.client);
}

const notices = (h: Host) =>
  h
    .items("notice")
    .map((i) => i.text as string)
    .filter((text) => text.includes("main checkout"));

test("the newest worktree and the variables reach the commands, also after a restart", withPackages, async (t) => {
  const {
    root,
    x,
    h: started,
    open,
    session,
  } = await chat(t, {
    packages: [SUBAGENTS, PROCESSES],
    shellCommandPrefix: "PREFIX=kept",
  });
  let h = started;
  const show = `echo "$PWD $PREFIX <$LIB>"`;
  assert.equal((await results(h, bash(show)))[0].output.trim(), `${x} kept <>`);

  const first = join(root, "one");
  const second = join(root, "two");
  git(x, "worktree", "add", "--quiet", first);
  git(x, "worktree", "add", "--quiet", second);
  const w = (path: string, made = true) => ({ checkout: x, path, made });
  session({ worktrees: [w(first), w(second), w(join(root, "three"), false)], variables: { LIB: "a b" } });

  const out = join(root, "out");
  const check = async () => {
    rmSync(out, { recursive: true, force: true });
    mkdirSync(out);
    const [own] = await results(
      h,
      bash(show),
      agent([bash(`echo "$LIB" >${out}/subagent`)]),
      // Without `ignore`, a message about the end of the process could come before the last call, and the model would not make it.
      {
        tool: "process",
        args: {
          action: "start",
          name: "p",
          command: `sh -c 'echo "$LIB" >${out}/process'`,
          notify: { onSuccess: "ignore" },
        },
      },
      bash(`until [ -s ${out}/process ]; do sleep 0.1; done`),
    );
    assert.equal(own.output.trim(), `${second} kept <a b>`);
    for (const name of ["subagent", "process"]) assert.equal(readFileSync(join(out, name), "utf8"), "a b\n", name);
  };
  await check();
  await h.stop();
  h = await open(h.dir);
  await check();

  git(x, "worktree", "remove", second);
  assert.match((await results(h, bash(show)))[0].output, new RegExp(`^${first} `));
  git(x, "worktree", "remove", first);
  assert.match((await results(h, bash(show)))[0].output, new RegExp(`^${x} `));
});

test("the variables of `start` replace those of `setup`", opts, async (t) => {
  const { h, session } = await chat(t, {}, { BOTH: "start", START: "1" });
  const show = bash(`echo "$BOTH $START <$SETUP>"`);
  assert.equal((await results(h, show))[0].output.trim(), "start 1 <>");
  // As after a `setup` that runs while Pi works.
  session({ variables: { BOTH: "setup", SETUP: "2" } });
  for (const item of await results(h, show, show)) assert.equal(item.output.trim(), "start 1 <2>");
});

test("the guard refuses a change of a file in a main checkout", opts, async (t) => {
  const { root, x, h, session } = await chat(t);
  const tree = join(root, "tree");
  git(x, "worktree", "add", "--quiet", tree);
  const other = repo(join(root, "y"));
  put(join(other, "out/tracked"));
  git(other, "add", "--force", "out/tracked");
  const empty = join(root, "empty");
  mkdirSync(empty);
  git(empty, "init", "--quiet");
  symlinkSync(other, join(root, "link"));
  const dir = join(root, ".sessions/s");
  const clone = join(dir, "scratch/clone");
  git(root, "clone", "--quiet", x, clone);
  session({ dir });
  // Submodules, whose own folders look like those of a main checkout.
  const lib = repo(join(root, "lib"));
  for (const folder of [other, tree])
    git(folder, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", lib, "sub");

  const passes = async (pass: boolean, ...paths: string[]) => {
    for (const item of await results(h, ...paths.map(write))) {
      const path = JSON.parse(item.args).path;
      assert.equal(item.status, pass ? "done" : "error", `${path}: ${item.output}`);
      if (!pass) assert.match(item.output, /main checkout/, path);
    }
  };
  await passes(
    false,
    "a", // from pi's folder
    "new/deep/file",
    join(x, "a"),
    join(other, "a"),
    join(other, "out/tracked"),
    join(root, "link/b"),
    join(other, "sub/a"),
    `file://${x}/a`,
  );
  assert.equal(git(x, "status", "--porcelain"), "");
  await passes(
    true,
    join(root, "outside"),
    join(x, "out/file"),
    join(other, "sub/out/file"),
    join(tree, "a"),
    join(tree, "sub/a"),
    join(empty, "first"),
    join(clone, "a"),
  );

  const edit = { tool: "edit", args: { path: "a", edits: [{ oldText: "old", newText: "new" }] } };
  const [refused] = await results(h, edit);
  assert.match(refused.output, new RegExp(`mcp__hyperspanner__create_worktree with the repo ${x} `));
  session({ dir, worktrees: [{ checkout: x, path: tree, made: true }] });
  assert.match((await results(h, edit))[0].output, new RegExp(`Change ${join(tree, "a")} instead`));

  // Turned off in the nearest settings, which are those of the repo first, and for the session.
  put(join(root, ".hyperspanner/settings.json"), '{"worktrees": false}');
  await passes(true, join(x, "a"));
  put(join(x, ".hyperspanner/settings.json"), "{}");
  await passes(false, join(x, "a"));
  put(join(x, ".hyperspanner/settings.json"), "{");
  assert.match((await results(h, edit))[0].output, /Could not read .*settings\.json/);
  rmSync(join(x, ".hyperspanner"), { recursive: true });
  rmSync(join(root, ".hyperspanner"), { recursive: true });
  await passes(false, join(x, "a"));
  session({ guardOff: true });
  await passes(true, join(x, "a"));
});

test("a notice names the files of a main checkout that changed during a run", opts, async (t) => {
  const { root, x, h, session } = await chat(t);
  const other = repo(join(root, "y"));
  /** Runs the command, and returns the files in the notice after it. */
  const changed = async (command: string, checkout = x, ...before: Call[]) => {
    const n = notices(h).length;
    await results(h, ...before, bash(command));
    await h.client.waitFor(() => notices(h).length > n, 10_000, `a notice after ${command}`);
    const [where, files] = notices(h)
      .at(-1)!
      .split(/: (.*)$/);
    assert.equal(notices(h).length, n + 1);
    assert.match(where!, new RegExp(` ${checkout}$`));
    return files;
  };
  const commit = "git -c user.name=t -c user.email=t@t commit --quiet";

  assert.equal(await changed("echo 1 >a; echo 1 >'c d'"), "a, c d");
  assert.equal(await changed("echo more >>a"), "a", "a file that was changed before the run");
  assert.equal(await changed("rm b"), "b");
  assert.equal(await changed(`${commit} --all --message second`), "a, b");
  assert.equal(await changed(`echo 2 >a; ${commit} --all --message third`), "a", "the checkout is clean again");
  assert.equal(await changed("touch 1 2 3 4 5 6 7"), "1, 2, 3, 4, 5 and 2 more");
  // A repo that the session knows only since the guard has refused an edit there.
  assert.equal(await changed(`echo 1 >${other}/a`, other, write(join(other, "a"))), "a");

  // The session's own folder can be in a main checkout, if the worktree is one of a submodule.
  session({ dir: join(x, ".sessions/s") });
  assert.equal(await changed("mkdir -p .sessions/s; echo 1 >.sessions/s/own; echo 2 >b"), "b");

  // None of these gives a notice, and the last one shows that none was late.
  const n = notices(h).length;
  put(join(x, "a"), "the person, between two runs\n"); // the notice before shows that the last run's check is over
  await results(h, bash("cat a; mkdir -p out; echo 1 >out/file; git status"));
  await results(h, bash("true"));
  session({ guardOff: true });
  await results(h, bash("echo 3 >a"));
  await results(h, bash("true")); // its command waits for the check of the run before
  session({});
  assert.equal(await changed("echo 4 >b"), "b");
  assert.equal(notices(h).length, n + 1);

  // Git fails in one of the two main checkouts.
  await results(h, bash(`echo 5 >b; echo broken >${other}/.git/index`));
  await h.client.waitFor(() => notices(h).length === n + 3, 10_000, "two notices");
  assert.match(notices(h).at(-2)!, new RegExp(`${x}: b$`));
  assert.match(notices(h).at(-1)!, new RegExp(`^Could not check .*${other}: `));
});

test("a guard that the person turns on after a run gives no notice about that run", opts, async (t) => {
  const { root, x, h, session } = await chat(t);
  const go = put(join(root, "go"));
  const asked = join(root, "asked");
  // `git status` runs this, so each snapshot waits for the file `go`. After an error, git looks at the files itself.
  const hook = put(
    join(root, "hook"),
    `#!/bin/sh\necho >>${asked}\nuntil [ -e ${go} ] || [ ! -d ${root} ]; do sleep 0.05; done\nexit 1\n`,
  );
  chmodSync(hook, 0o755);
  git(x, "config", "core.fsmonitor", hook);
  const snapshots = async (n: number) => {
    for (let i = 0; !existsSync(asked) || readFileSync(asked, "utf8").length < n; i++) {
      assert.ok(i < 1000, `no snapshot ${n}`);
      await sleep(20);
    }
  };
  session({ guardOff: true });
  await results(h, bash(`echo 1 >a; rm ${asked} ${go}`));
  await snapshots(1); // the run has settled
  session({});
  const next = results(h, bash("true"));
  await snapshots(2); // the extension has the message, and has read the setting again
  put(go);
  await next;
  assert.deepEqual(notices(h), []);
});

test("the notice also tells of a change by a subagent, which the guard does not stop", withPackages, async (t) => {
  const { x, h } = await chat(t, { packages: [SUBAGENTS] });
  await results(h, agent([write(join(x, "a"))]));
  await h.client.waitFor(() => notices(h).length === 1, 10_000, "the notice");
  assert.match(notices(h)[0]!, /: a$/);
  // In the background, it goes on after the run, and its end starts a run of its own.
  await results(h, agent([bash("sleep 2"), write(join(x, "b"))], true));
  await h.client.waitFor(() => notices(h).length === 2, 30_000, "the second notice");
  assert.match(notices(h)[1]!, /: b$/);
  // So also if the person writes meanwhile.
  await results(h, agent([bash("sleep 1"), write(join(x, "c")), bash("sleep 4")], true));
  while (!existsSync(join(x, "c"))) await sleep(50);
  await results(h, bash("true"));
  await h.client.waitFor(() => notices(h).length === 3, 30_000, "the third notice");
  assert.match(notices(h)[2]!, /: c$/);
});
