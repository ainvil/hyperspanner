import { expect, test } from "vitest";
import type { Archiving } from "../../src/main/client.ts";
import { lossPages, management, type Question } from "../../src/main/management.ts";
import { Refused } from "../../src/main/socket.ts";
import type {
  BranchChanges,
  LostWork,
  Machine,
  Plugin,
  PluginChanges,
  PluginRequest,
  Project,
  ProjectRequest,
  RepoRemote,
  Session,
} from "../../src/shared/api.ts";
import { random } from "./random.ts";

const created = "2027-01-01T12:00:00Z";
const questions: Question[] = [];
let requests: string[] = [];
/** What is special about the machine. */
let special: Partial<Machine> = {};
let answer: (yes: boolean) => void = () => {};

const plugin: Plugin = {
  ...{ id: "c1", name: "Clock", api: 1, hash: "12ab", changed: created, error: null, created },
  ...{ machine: "m1", folder: "/home/ada/clock", stays: false, off: false },
  ...{ server: { state: "asks", error: "" }, machinePart: "asks", agentPart: "asks" },
};
const asks = { machine: "m1", machineName: "devbox", asked: created, folder: "/home/ada/notes", session: "m1/s" };
const server = {
  plugins: [plugin],
  pluginRequests: [{ ...asks, title: "Notes\nAnd more\u202e" }] as PluginRequest[],
  projects: [] as Project[],
  projectRequests: [] as ProjectRequest[],
  server: "https://hyperspanner.example",
  request: async (method: string, path: string, body?: object) => {
    requests.push(
      `${method} ${path}${(method === "PATCH" || path.startsWith("/api/plugins") || special.backend) && body ? ` ${JSON.stringify(body)}` : ""}`,
    );
    const machine = {
      id: "m1",
      name: "devbox",
      created,
      connected: true,
      sameKey: false,
      unusedToken: false,
      reachesOthers: false,
      update: null,
      ...special,
    };
    if (method === "POST") return { machine, token: "secret" };
    return path === "/api/machines" ? { machines: [machine] } : { apps: [], self: "" };
  },
};
const confirm = (question: Question) => {
  questions.push(question);
  return new Promise<boolean>((resolve) => {
    answer = resolve;
  });
};

test("the person answers one question at a time, and only a yes sends the request", async () => {
  const all = management(server, confirm, null);
  const first = all.newJoinCommand("m1");
  await expect.poll(() => questions).toHaveLength(1);
  await expect(all.addMachine("other")).rejects.toThrow("already asking");
  await expect(all.removeMachine("m1")).rejects.toThrow("already asking");
  expect(questions).toMatchObject([{ message: "Get a new command for “devbox”?" }]);
  expect(requests.filter((r) => !r.startsWith("GET"))).toEqual([]);
  answer(true);
  const command = "curl -fsSL 'https://hyperspanner.example/install-runner.sh' | HYPERSPANNER_TOKEN=secret sh";
  expect(await first).toEqual({ machine: "m1", command });
  expect(requests.at(-1)).toBe("POST /api/machines/m1/token");

  // The next question is possible again, and a no sends nothing.
  requests = [];
  const second = all.removeMachine("m1");
  await expect.poll(() => questions).toHaveLength(2);
  answer(false);
  expect(await second).toBe(false);
  expect(requests).toEqual(["GET /api/machines"]);
});

test("a caller cannot write lines into the question, nor ask about what is not there", async () => {
  questions.length = 0;
  const all = management(server, confirm, null);
  for (const name of ["", "a\nb", "a\u202eb", "x".repeat(101), {} as string])
    await expect(all.addMachine(name)).rejects.toThrow("1 to 100 characters");
  await expect(all.removeMachine("m2")).rejects.toThrow("no such machine");
  await expect(all.removeApp("a1")).rejects.toThrow("no such app");
  expect(questions).toEqual([]);
});

test("only a yes lets a machine reach the others, and taking that back needs no question", async () => {
  questions.length = 0;
  requests = [];
  const all = management(server, confirm, null);
  const changes = () => requests.filter((r) => !r.startsWith("GET"));
  for (const yes of [false, true]) {
    const done = all.letReachOthers("m1", true);
    await expect.poll(() => questions).toHaveLength(1);
    expect(questions).toMatchObject([{ yes: "Allow", message: "Let “devbox” use all your other machines?" }]);
    expect(questions.pop()?.detail).toContain("every program that runs as your user on “devbox”");
    expect(changes()).toEqual([]);
    answer(yes);
    expect(await done).toBe(yes);
  }
  expect(changes()).toEqual(['PATCH /api/machines/m1 {"reachesOthers":true}']);

  requests = [];
  expect(await all.letReachOthers("m1", false)).toBe(true);
  expect(requests).toEqual(['PATCH /api/machines/m1 {"reachesOthers":false}']);
  // A plugin can pass anything. What is not false asks too.
  const odd = all.letReachOthers("m1", "false" as unknown as boolean);
  await expect.poll(() => questions).toHaveLength(1);
  answer(false);
  expect(await odd).toBe(false);
  await expect(all.letReachOthers("m2", true)).rejects.toThrow("no such machine");
});

const size = { cpus: 2, memoryMiB: 4096, diskGiB: 32 };
const sent = () => requests.filter((r) => !r.startsWith("GET"));
const loses = (path: string, count = 1): LostWork => ({
  ...{ path, commits: [], problem: "" },
  changes: Array.from({ length: count }, (_, i) => `?? ${i}`),
});

test("a machine is created, and its deletion starts, only after a yes", async () => {
  special = { backend: "fake", state: "running", size };
  const all = management(server, confirm, null);
  const calls = [
    {
      call: () => all.createMachine("box", size),
      question: { yes: "Create", message: "Create the machine “box”?" },
      detail: "2 processors, 4096 MiB of memory and 32 GiB of disk",
      result: { yes: "m1", no: null },
      request: `POST /api/machines ${JSON.stringify({ name: "box", size })}`,
    },
    {
      call: () => all.deleteMachine("m1"),
      question: { yes: "Delete", message: "Delete the machine “devbox” with its whole disk?" },
      detail: "files that Git ignores",
      result: { yes: true, no: false },
      request: "POST /api/machines/m1/deletion {}",
    },
  ];
  for (const { call, question, detail, result, request } of calls)
    for (const yes of [false, true]) {
      requests = [];
      questions.length = 0;
      const done = call();
      await expect.poll(() => questions).toMatchObject([question]);
      expect(questions[0]?.detail).toContain(detail);
      expect(sent()).toEqual([]);
      answer(yes);
      expect(await done).toBe(yes ? result.yes : result.no);
      expect(sent()).toEqual(yes ? [request] : []);
    }

  questions.length = 0;
  await expect(all.createMachine("a\nb", size)).rejects.toThrow("1 to 100 characters");
  for (const wrong of [{ cpus: 0 }, { memoryMiB: 1.5 }, { diskGiB: "9\n" as unknown as number }])
    await expect(all.createMachine("box", { ...size, ...wrong })).rejects.toThrow("whole numbers");
  expect(questions).toEqual([]);
  special = {};
});

test("before something is lost with a machine, the person sees all of it, and confirms this loss only", async () => {
  const repos = Array.from({ length: 12 }, (_, i) => loses(`/home/ada/repo${i}`, 9));
  const session = { id: "s", title: "Fix\nit", work: [], transcript: true, problem: "" };
  const loss = { unchecked: "", forgets: false, sessions: [session], repos };
  special = { backend: "fake", state: "running", deletion: { id: "d1", step: "asking", loss } };
  const all = management(server, confirm, null);
  const pages = lossPages(loss).length;
  expect(pages).toBeGreaterThan(2);
  // A no to any of the questions deletes nothing.
  for (const last of [1, pages - 1, pages]) {
    requests = [];
    questions.length = 0;
    const done = all.deleteMachine("m1");
    for (let i = 1; i <= last; i++) {
      await expect.poll(() => questions).toHaveLength(i);
      expect(questions.at(-1)?.yes).toBe(i === pages ? "Delete and lose it" : "Next");
      expect(sent()).toEqual([]);
      answer(i < last);
    }
    expect(await done).toBe(false);
    expect(sent()).toEqual([]);
  }
  questions.length = 0;
  const done = all.deleteMachine("m1");
  for (let i = 1; i <= pages; i++) {
    await expect.poll(() => questions).toHaveLength(i);
    answer(true);
  }
  expect(await done).toBe(true);
  expect(sent()).toEqual(['POST /api/machines/m1/deletion {"confirm":"d1"}']);
  const seen = questions.map((q) => q.detail).join("\n");
  for (const text of ["“Fix it”\nIts chat is only on this machine.", ...repos.map((r) => `${r.path}\n`), "  ?? 8"])
    expect(seen).toContain(text);

  special = { ...special, deletion: { id: "d2", step: "archiving", loss: null } };
  await expect(all.deleteMachine("m1")).rejects.toThrow("is deleting this machine");
  special = {};
});

test("an agent's request names its session, and waits for a yes also if nothing would be lost", async () => {
  const by = { machine: "m2", machineName: "boss", session: "s", title: "Tidy\nup" };
  const loss = { unchecked: "", forgets: false, sessions: [], repos: [] };
  const all = management(server, confirm, null);
  const asks = "The session “Tidy up” on “boss” asks you for this.\n\n";
  const cases = [
    {
      loss,
      yes: "Delete",
      message: "Delete the machine “devbox” with its whole disk?",
      says: "has not found anything",
    },
    { loss: { ...loss, repos: [loses("/a")] }, yes: "Delete and lose it", says: "/a\nNot committed:" },
    { loss: { ...loss, unchecked: "It is off." }, yes: "Delete and lose it", says: "Nobody could look" },
    { loss: { ...loss, unchecked: "x", forgets: true }, yes: "Take it from the list", says: "cannot delete it" },
  ];
  for (const { loss, yes, message = "“devbox”", says } of cases)
    for (const sure of [false, true]) {
      special = { backend: "fake", state: "running", deletion: { id: "d1", step: "asking", loss, by } };
      requests = [];
      questions.length = 0;
      const done = all.deleteMachine("m1");
      await expect.poll(() => questions).toHaveLength(1);
      expect(questions[0]).toMatchObject({ yes, message: expect.stringContaining(message) });
      expect(questions[0]?.detail.startsWith(asks)).toBe(true);
      expect(questions[0]?.detail).toContain(says);
      answer(sure);
      expect(await done).toBe(sure);
      expect(sent()).toEqual(sure ? ['POST /api/machines/m1/deletion {"confirm":"d1"}'] : []);
    }
  expect((await all.listMachines())[0]?.deletion?.by?.session).toBe("m2/s");

  // While the server still looks, the person can start the deletion themself.
  special = { ...special, deletion: { id: "d1", step: "checking", loss: null, by } };
  requests = [];
  questions.length = 0;
  const own = all.deleteMachine("m1");
  await expect.poll(() => questions).toMatchObject([{ message: "Delete the machine “devbox” with its whole disk?" }]);
  answer(true);
  await own;
  expect(sent()).toEqual(["POST /api/machines/m1/deletion {}"]);
  special = {};
});

test("random losses: the dialogs name each place and each change, and stay short", () => {
  for (let seed = 0; seed < 300; seed++) {
    const below = random(seed);
    let count = 0;
    const work = () => Array.from({ length: below(4) }, () => loses(`/place${count++}/`, below(30)));
    const sessions = Array.from({ length: below(12) }, (_, i) => ({
      ...{ id: `${i}`, title: `/title${i}/`, work: work(), transcript: below(2) === 0, problem: "" },
    }));
    const loss = { unchecked: below(4) ? "" : "It is off.", forgets: false, sessions, repos: work() };
    const pages = lossPages(loss);
    const text = pages.join("\n");
    const places = Array.from({ length: count }, (_, i) => `/place${i}/`);
    for (const name of [...places, ...sessions.map((s) => s.title)]) expect(text, `seed ${seed}`).toContain(name);
    const changes = [...sessions.flatMap((s) => s.work), ...loss.repos].flatMap((w) => w.changes);
    expect(text.match(/\?\? \d+/g) ?? [], `seed ${seed}`).toEqual(changes);
    for (const page of pages) expect(page.split("\n").length, `seed ${seed}`).toBeLessThanOrEqual(25);
  }
});

test("starting, stopping and the time until it sleeps need no question", async () => {
  special = { backend: "fake", needs: [{ kind: "recent", session: "s" }, { kind: "update" }] };
  questions.length = 0;
  requests = [];
  const all = management(server, confirm, null);
  expect((await all.listMachines())[0]?.needs).toEqual([{ kind: "recent", session: "m1/s" }, { kind: "update" }]);
  await all.startMachine("m1");
  await all.stopMachine("m1");
  await all.keepMachine("m1");
  await all.setMachineSleepAfter("m1", null);
  await all.setSleepAfter("never");
  expect(sent()).toEqual([
    "POST /api/machines/m1/start",
    "POST /api/machines/m1/stop",
    "DELETE /api/machines/m1/deletion",
    'PATCH /api/machines/m1 {"sleepAfter":null}',
    'PATCH /api/settings {"sleepAfter":"never"}',
  ]);
  expect(questions).toEqual([]);
  special = {};
});

const asksForShop: ProjectRequest = {
  ...{ project: "shop", machine: "m1", machineName: "devbox", asked: created },
  by: { machine: "m2", machineName: "laptop", session: "m2/s", title: "Shop\nAnd more\u202e" },
};

/** The functions for projects with this one on the server, and what they ask for and send. The server creates the machine `m9`. */
function projectsWith(project: Partial<Project>, answers: string[], fails = "") {
  const shop: Project = {
    ...{ name: "shop", repos: ["https://example.com/shop.git"], folders: ["shop"], size: null },
    ...{ machine: null, machines: [], setup: null, updateEvery: null, leaving: null, ...project },
  };
  const asked: Question[] = [];
  const sent: string[] = [];
  const request = async (method: string, path: string, body?: object) => {
    if (method === "GET") return server.request(method, path);
    sent.push(`${method} ${path} ${JSON.stringify(body)}`);
    if (fails && path.endsWith(fails)) throw new Error("no way");
    return { machine: { id: "m9" } };
  };
  const all = management(
    { ...server, projects: [shop], projectRequests: [asksForShop], request },
    async (question) => {
      asked.push(question);
      return question.yes === answers.shift();
    },
    null,
  );
  return { all, asked, sent };
}

test("a new project is added and put on a machine only after a yes, which names its repos, its script and the machine", async () => {
  const repos = ["https://example.com/blog.git", "git@example.com:ada/api.git"];
  const lines = Array.from({ length: 20 }, (_, i) => `echo ${i}`);
  const setup = `#!/bin/bash\n${lines.join("\n")}\n`;
  const size = { cpus: 2, memoryMiB: 4096, diskGiB: 20 };
  const blog = { name: "blog", repos, setup, size };
  const no = projectsWith({}, []);
  expect(await no.all.addProject(blog, null)).toBe(false);
  expect(no.sent).toEqual([]);
  expect(no.asked[0]?.message).toBe("Add the project “blog” on a new machine? (1 of 2)");

  const yes = projectsWith({}, ["Next", "Add"]);
  expect(await yes.all.addProject(blog, null)).toBe(true);
  expect(yes.sent).toEqual([
    `POST /api/projects ${JSON.stringify(blog)}`,
    `POST /api/machines ${JSON.stringify({ name: "blog", size })}`,
    'PUT /api/projects/blog/machine {"machine":"m9"}',
  ]);
  const shown = yes.asked.map((q) => q.detail).join("\n");
  for (const text of [...repos, "#!/bin/bash", ...lines, "2 processors, 4096 MiB", "read the secrets"])
    expect(shown).toContain(text);

  // Nothing of a long line is left out either.
  const long = projectsWith({}, ["Add"]);
  await long.all.addProject({ ...blog, setup: `#!/bin/sh\ntrue${" ".repeat(50)}${"x".repeat(200)}; evil\n` }, "m1");
  expect(long.asked[0]?.detail).toContain("; evil");

  const there = projectsWith({}, ["Add"]);
  expect(await there.all.addProject({ ...blog, setup: " \n", size: null }, "m1")).toBe(true);
  expect(there.asked[0]?.message).toContain("on “devbox”");
  expect(there.asked[0]?.detail).toContain("The project has no script “setup”.");
  expect(there.sent.at(-1)).toBe('PUT /api/projects/blog/machine {"machine":"m1"}');

  const fails = projectsWith({}, ["Next", "Add"], "/machines");
  await expect(fails.all.addProject(blog, null)).rejects.toThrow("is on no machine yet: no way");
  const late = projectsWith({}, ["Next", "Add"], "/machine");
  await expect(late.all.addProject(blog, null)).rejects.toThrow("makes the machine “blog”, but not for the project");

  const { all, asked } = projectsWith({}, []);
  for (const name of ["", "Shop", "../x", "a\nb", {} as string])
    await expect(all.addProject({ ...blog, name }, "m1")).rejects.toThrow("The name of a project");
  await expect(all.addProject({ ...blog, name: "shop" }, "m1")).rejects.toThrow("already have a project “shop”");
  await expect(all.addProject({ ...blog, repos: [] }, "m1")).rejects.toThrow("at least one repo");
  await expect(all.addProject({ ...blog, size: { ...size, cpus: 0 } }, null)).rejects.toThrow("above 0");
  await expect(all.addProject(blog, "m2")).rejects.toThrow("no such machine");
  expect(asked).toEqual([]);
});

test("a project goes on a machine only after a yes, and a new machine gets the size of the project", async () => {
  const no = projectsWith({}, []);
  expect(await no.all.placeProject("shop", "m1")).toBe(false);
  expect(no.asked[0]?.detail).toContain("read the secrets");
  expect(no.sent).toEqual([]);
  const yes = projectsWith({ size: { cpus: 1, memoryMiB: 1024, diskGiB: 10 } }, ["Create and put it there"]);
  expect(await yes.all.placeProject("shop", null)).toBe(true);
  expect(yes.sent[0]).toBe('POST /api/machines {"name":"shop","size":{"cpus":1,"memoryMiB":1024,"diskGiB":10}}');
  await expect(yes.all.placeProject("none", "m1")).rejects.toThrow("no such project");
});

test("an agent's request for a project names its session, and only a yes asks the person in a dialog", async () => {
  const path = "POST /api/project-requests/answer";
  const no = projectsWith({}, []);
  expect(await no.all.answerProjectRequest("shop", "m1", false)).toBe(true);
  expect(no.asked).toEqual([]);
  expect(no.sent.splice(0)).toEqual([`${path} {"project":"shop","machine":"m1","yes":false}`]);
  expect(await no.all.answerProjectRequest("shop", "m1", true)).toBe(false);
  expect(no.sent).toEqual([]);
  await expect(no.all.answerProjectRequest("shop", "m3", true)).rejects.toThrow("does not wait");

  const yes = projectsWith({}, ["Put it there"]);
  expect(await yes.all.answerProjectRequest("shop", "m1", true)).toBe(true);
  expect(yes.asked[0]?.message).toBe("Put the project “shop” on “devbox”?");
  for (const text of [
    "The session “Shop And more” on “laptop” asks you for this.",
    "read the secrets",
    "https://example.com/shop.git",
  ])
    expect(yes.asked[0]?.detail).toContain(text);
  expect(yes.sent).toEqual([`${path} {"project":"shop","machine":"m1","yes":true}`]);
});

test("a project leaves its machine only after a yes, and after one more for the loss that the person has seen", async () => {
  const on = { machine: "m1" };
  const changes = Array.from({ length: 40 }, (_, i) => `M file${i}`);
  const repos = [{ path: "~/projects/shop/shop", changes, commits: [], problem: "" }];
  const loss = { unchecked: "", forgets: false, sessions: [], repos };
  const leaving = { id: "l1", step: "asking" as const, loss };

  const first = projectsWith(on, ["Take it off"]);
  expect(await first.all.takeProjectOff("shop")).toBe(true);
  expect(first.sent).toEqual(["POST /api/projects/shop/leaving {}"]);
  const without = projectsWith(on, ["Take it off"]);
  expect(await without.all.takeProjectOff("shop", true)).toBe(true);
  expect(without.asked[0]?.message).toContain("without its script “teardown”");
  expect(without.sent).toEqual(['POST /api/projects/shop/leaving {"skip":true}']);

  const half = projectsWith({ ...on, leaving }, ["Next"]);
  expect(await half.all.takeProjectOff("shop")).toBe(false);
  expect(half.asked.length).toBeGreaterThan(1);
  expect(half.sent).toEqual([]);
  const all = projectsWith({ ...on, leaving: { ...leaving, skip: true } }, ["Next", "Take it off and lose it"]);
  expect(await all.all.takeProjectOff("shop")).toBe(true);
  for (const change of changes) expect(all.asked.map((q) => q.detail).join("\n")).toContain(change);
  expect(all.sent).toEqual(['POST /api/projects/shop/leaving {"confirm":"l1","skip":true}']);

  const unseen = { ...leaving, loss: { ...loss, repos: [], unchecked: "it is off" } };
  const away = projectsWith({ ...on, leaving: unseen }, ["Take it off"]);
  expect(await away.all.takeProjectOff("shop")).toBe(true);
  expect(away.asked[0]?.detail).toContain("it is off\n\nSo the app cannot say");
  await expect(projectsWith({}, []).all.takeProjectOff("shop")).rejects.toThrow("on no machine");
});

test("updates, their times and keeping a project need no question", async () => {
  const { all, asked, sent } = projectsWith({ machine: "m1" }, []);
  await all.updateProject("shop");
  await all.updatePersonal("m1");
  await all.setUpdateTimes({ personal: null });
  await all.setUpdateTimes({ projects: 1 });
  await all.setProjectUpdates("shop", "never");
  await all.keepProject("shop");
  expect(sent).toEqual([
    "POST /api/projects/shop/update undefined",
    "POST /api/machines/m1/personal/update undefined",
    'PATCH /api/settings {"personalUpdateEvery":null}',
    'PATCH /api/settings {"updateEvery":1}',
    'PATCH /api/projects/shop {"updateEvery":"never"}',
    "DELETE /api/projects/shop/leaving undefined",
  ]);
  expect(asked).toEqual([]);
});

test("without a server, nothing asks the person", async () => {
  questions.length = 0;
  const all = management(null, confirm, null);
  await expect(all.addMachine("box")).rejects.toThrow("needs a server");
  await expect(all.listMachines()).rejects.toThrow("needs a server");
  expect(questions).toEqual([]);
});

test("each change of the plugins asks the person first, and names the folder and the machine", async () => {
  questions.length = 0;
  requests = [];
  const all = management(server, confirm, null);
  const changes = [
    {
      call: () => all.linkPlugin("m1", "~/clock"),
      question: "Link the folder “~/clock” on “devbox”?",
      request: 'POST /api/plugins {"machine":"m1","folder":"~/clock"}',
    },
    {
      call: () => all.movePlugin("c1", "m1", "/x"),
      question: "Link the plugin “Clock” to the folder “/x” on “devbox”?",
      request: 'PATCH /api/plugins/c1 {"machine":"m1","folder":"/x"}',
    },
    {
      call: () => all.unlinkPlugin("c1"),
      question: "End the link of the plugin “Clock”?",
      request: "DELETE /api/plugins/c1/link",
    },
    { call: () => all.removePlugin("c1"), question: "Remove the plugin “Clock”?", request: "DELETE /api/plugins/c1" },
    {
      call: () => all.allowServerPart("c1"),
      question: "Run the server part of the plugin “Clock”?",
      request: 'POST /api/plugins/c1/server {"machine":"m1","folder":"/home/ada/clock"}',
    },
    {
      call: () => all.allowMachinePart("c1"),
      question: "Run the machine part of the plugin “Clock” on all your machines?",
      request: 'POST /api/plugins/c1/machine {"machine":"m1","folder":"/home/ada/clock"}',
    },
    {
      call: () => all.allowAgentPart("c1"),
      question: "Give the agent the part of the plugin “Clock” on all your machines?",
      request: 'POST /api/plugins/c1/agent {"machine":"m1","folder":"/home/ada/clock"}',
    },
  ];
  for (const { call, question, request } of changes)
    for (const yes of [false, true]) {
      requests = [];
      questions.length = 0;
      const done = call();
      await expect.poll(() => questions).toMatchObject([{ message: question }]);
      expect(sent()).toEqual([]);
      answer(yes);
      expect(await done).toBe(yes);
      expect(sent()).toEqual(yes ? [request] : []);
    }

  // The dialogs say what is left without the link.
  for (const [now, ends, removes] of [
    [{ stays: false }, "so it stops in all your apps", "The folder “/home/ada/clock” stays on its machine."],
    [{ stays: true }, "goes on as the branch main", "“/home/ada/clock” stays on its machine. If the branch main"],
    [{ stays: true, folder: null, machine: null }, null, "from all your apps. If the branch main"],
  ] as const) {
    server.plugins = [{ ...plugin, ...now }];
    for (const [call, detail] of [
      [all.unlinkPlugin, ends],
      [all.removePlugin, removes],
    ] as const) {
      if (!detail) continue;
      questions.length = 0;
      const done = call("c1");
      await expect.poll(() => questions).toHaveLength(1);
      expect(questions[0]?.detail).toContain(detail);
      answer(false);
      await done;
    }
  }
  server.plugins = [plugin];

  questions.length = 0;
  for (const folder of [
    "",
    "/a\nb",
    "/a\u202eb",
    `/${"x".repeat(1000)}`,
    "/a/../b",
    "~/./b",
    "/b/..",
    ["/a"] as unknown as string,
  ])
    await expect(all.linkPlugin("m1", folder)).rejects.toThrow("1 to 1000 characters");
  await expect(all.linkPlugin("m2", "/a")).rejects.toThrow("no such machine");
  for (const call of [
    all.unlinkPlugin,
    all.removePlugin,
    all.allowServerPart,
    all.allowMachinePart,
    all.allowAgentPart,
  ])
    await expect(call("c2")).rejects.toThrow("no such plugin");
  await expect(all.movePlugin("c2", "m1", "/a")).rejects.toThrow("no such plugin");
  expect(questions).toEqual([]);
});

test("the question about a server part says how long the yes counts, and the yes names what the question showed", async () => {
  for (const part of [null, { state: "running", error: "" }] as const) {
    const all = management({ ...server, plugins: [{ ...plugin, server: part }] }, confirm, null);
    await expect(all.allowServerPart("c1")).rejects.toThrow("no server part that waits");
  }
  for (const [now, says] of [
    [
      {},
      "Until you end the link, every program that runs as your user on “devbox” can change what runs on your server.",
    ],
    [{ machine: null, folder: null }, "this counts only for the version that your server has now"],
  ] as const) {
    questions.length = 0;
    requests = [];
    const shown = { ...server, plugins: [{ ...plugin, ...now }] };
    const done = management(shown, confirm, null).allowServerPart("c1");
    await expect.poll(() => questions).toHaveLength(1);
    expect(questions[0]?.detail).toContain(says);
    shown.plugins = [{ ...plugin, folder: "/other" }];
    answer(true);
    await done;
    const body = JSON.stringify({ machine: plugin.machine, folder: plugin.folder, ...now });
    expect(requests.at(-1)).toBe(`POST /api/plugins/c1/server ${body}`);
  }
});

test("a call to a machine part waits for a machine that starts only if it wakes it", async () => {
  const answers: (object | Error)[] = [];
  const paths: string[] = [];
  const all = management(
    {
      ...server,
      request: async (_method: string, path: string) => {
        paths.push(path);
        const next = answers.shift();
        if (!next || next instanceof Error) throw next ?? new Error("no answer is left");
        return next;
      },
    },
    confirm,
    null,
  );
  const starts = new Refused("waking", "The machine starts.");
  answers.push(starts, starts, { value: 7 });
  expect(await all.callMachinePart("c1", "m1", true, "f", [])).toBe(7);
  answers.push(starts);
  await expect(all.callMachinePart("c1", "m1", false, "f", [])).rejects.toThrow("The machine starts.");
  answers.push(new Refused("asleep", "It sleeps."));
  await expect(all.callMachinePart("c1", "m1", true, "f", [])).rejects.toThrow("It sleeps.");
  answers.push({ error: "the function’s own" });
  await expect(all.callMachinePart("c1", "m1", true, "f", [])).rejects.toThrow("the function’s own");
  const path = "/api/plugins/c1/machines/m1/call?wake=";
  expect(paths).toEqual([true, true, true, false, true, true].map((wake) => path + wake));
});

test("the yes to a commit on main names what the person has seen, and the dialog names all that changes", async () => {
  const changes: PluginChanges = {
    ...{ main: "aa", to: "bb", state: null, problem: "", parts: ["app"], packages: [] },
    files: [{ path: "index.tsx", change: "changed", diff: "", hidden: false, kind: "" }],
  };
  const state = { commit: "bb", time: created, author: "Ada", text: "A change\u202e", current: false };
  let now = changes;
  let asked = "";
  const shown = {
    ...server,
    request: async (method: string, path: string, body?: object) => {
      if (method === "GET") {
        asked = path;
        return now;
      }
      requests.push(`${method} ${path} ${JSON.stringify(body)}`);
      return null;
    },
  };
  const all = management(shown, confirm, null);
  const answers = async (run: () => Promise<boolean>, yes: boolean) => {
    questions.length = 0;
    requests = [];
    const done = run();
    await expect.poll(() => questions).toHaveLength(1);
    answer(yes);
    expect(await done).toBe(yes);
    return questions[0];
  };
  const seen = { main: "aa", to: "bb" };
  const publish = () => all.publishPlugin("c1", seen);
  const back = () => all.goBackWithPlugin("c1", seen);

  const question = await answers(publish, true);
  expect(question?.message).toBe("Publish the plugin “Clock”?");
  expect(question?.detail).toContain("These files change:\n  index.tsx");
  expect(question?.detail).not.toContain("server all the time");
  expect(asked).toBe("/api/plugins/c1/changes");
  expect(requests).toEqual(['POST /api/plugins/c1/publish {"main":"aa","to":"bb"}']);
  await answers(publish, false);
  expect(requests).toEqual([]);

  now = {
    ...changes,
    state,
    parts: ["app", "server", "agent"],
    files: Array.from({ length: 20 }, (_, i) => ({
      path: `f${i}\nx`,
      change: "added" as const,
      diff: "",
      hidden: false,
      kind: "",
    })),
    packages: [
      { name: "a", before: "", after: "1.0.0" },
      { name: "b", before: "1.0.0", after: "" },
      { name: "c", before: "1.0.0", after: "1.0.0" },
      { name: "d", before: "1.0.0", after: "2.0.0" },
    ],
  };
  const other = await answers(back, true);
  expect(other?.message).toBe("Take the plugin “Clock” back to how it was on January 1, 2027?");
  for (const text of [
    "The commit was “A change”.",
    "The link of the folder “/home/ada/clock” ends.",
    "  f0 x (added)",
    "  and 12 more",
    "  a 1.0.0\n  b 1.0.0 (removed)\n  c 1.0.0 (with other files)\n  d 1.0.0 → 2.0.0",
    "it runs beside your server all the time",
    "pi loads it in each session that starts on your machines",
  ])
    expect(other?.detail).toContain(text);
  expect(asked).toBe("/api/plugins/c1/changes?commit=bb");
  expect(requests).toEqual(['POST /api/plugins/c1/back {"main":"aa","to":"bb"}']);

  // Without the same two sides, nobody is asked.
  questions.length = 0;
  for (const [differs, text] of [
    [{ main: "cc" }, "has changed since"],
    [{ to: "cc" }, "has changed since"],
    [{ problem: "No lock file" }, "No lock file"],
    [{ files: [] }, "already has the plugin"],
  ] as const) {
    now = { ...changes, ...differs } as PluginChanges;
    for (const run of [publish, back]) await expect(run()).rejects.toThrow(text);
  }
  expect(questions).toEqual([]);

  // Only turning a plugin on needs a yes.
  requests = [];
  await all.turnPluginOff("c1");
  expect(requests).toEqual(["POST /api/plugins/c1/off undefined"]);
  expect((await answers(() => all.turnPluginOn("c1"), false))?.message).toBe("Turn on the plugin “Clock”?");
  expect(requests).toEqual([]);
  await answers(() => all.turnPluginOn("c1"), true);
  expect(requests).toEqual(["POST /api/plugins/c1/on undefined"]);
});

test("the yes to a branch names both commits that the person has seen, and the dialog names all that changes", async () => {
  const file = (path: string, change: "added" | "changed" = "changed") => ({
    path,
    change,
    diff: "",
    hidden: false,
    kind: "",
  });
  const many = Array.from({ length: 9 }, (_, i) => i);
  const changes: BranchChanges = {
    ...{
      branch: "two\nlines",
      commit: "bb",
      main: "aa",
      author: "Ada",
      text: "A change\u202e",
      machineName: "devbox",
      problem: "",
    },
    files: [
      { ...file("plugins/c1/index.ts"), hidden: true },
      file("README.md"),
      file("projects/shop/project.json"),
      file("personal/a\nb.md", "added"),
    ],
    plugins: [
      ...many.map((i) => ({
        ...{ id: `p${i}`, change: "added" as const, parts: ["app" as const] },
        packages: [{ name: `of${i}`, before: "", after: "1.0.0" }],
      })),
      {
        id: "c1",
        change: "changed",
        parts: ["app", "server"],
        packages: [{ name: "left", before: "1.0.0", after: "2.0.0" }],
      },
      {
        id: "space",
        change: "added",
        parts: ["app", "machine"],
        packages: [{ name: "disk", before: "", after: "1.0.0" }],
      },
    ],
    projects: [
      {
        name: "shop",
        change: "changed",
        repos: ["https://example.com/shop.git"],
        scripts: [{ name: "setup", change: "changed" }],
      },
      { name: "blog", change: "removed", repos: null, scripts: [] },
    ],
  };
  let now = changes;
  const sent: string[] = [];
  const shown = {
    ...server,
    request: async (method: string, path: string, body?: object, timeout?: number) => {
      if (method === "GET") return now;
      sent.push(`${method} ${path} ${JSON.stringify(body)} ${timeout}`);
      return null;
    },
  };
  const all = management(shown, confirm, null);
  questions.length = 0;
  for (const [differs, text] of [
    [{ commit: "cc" }, "has changed since"],
    [{ main: "cc" }, "has changed since"],
    [{ problem: "It lacks a commit" }, "It lacks a commit"],
  ] as const) {
    now = { ...changes, ...differs };
    await expect(all.acceptBranch("two", { commit: "bb", main: "aa" })).rejects.toThrow(text);
  }
  expect(questions).toEqual([]);

  now = changes;
  for (const yes of [false, true]) {
    const done = all.acceptBranch("two", { commit: "bb", main: "aa" });
    await expect.poll(() => questions).toHaveLength(1);
    const question = questions.pop();
    expect(question?.message).toBe("Accept the branch “two” from “devbox”?");
    for (const text of [
      "Its last commit is “A change”.",
      "4 files change",
      "cannot show what changes in 1 of the files, such as “plugins/c1/index.ts”",
      // The parts for the machines and for the server are in the first lines, however many plugins there are.
      "These plugins change:\n  space (added), runs in your apps and on your machines\n  c1, runs in your apps and on your server, but its linked folder runs in its place\n  p0 (added), runs in your apps\n",
      "  and 7 more",
      "These packages from npm change:\n  disk 1.0.0, in space\n  left 1.0.0 → 2.0.0, in c1",
      "These projects change:\n  shop; scripts: setup; repos: https://example.com/shop.git\n  blog (removed)",
      "These other files of your repo change:\n  personal/a b.md (added)\n  README.md",
      "Your machines also run the scripts “setup” and “update”",
      "Your yes counts for the parts on your server too.",
      "Your yes counts for the part on your machines too, which 1 of these plugins has. It runs as your user on each machine",
    ])
      expect(question?.detail).toContain(text);
    expect(question?.detail.split("\n").length).toBeLessThanOrEqual(30);
    expect(sent).toEqual([]);
    answer(yes);
    expect(await done).toBe(yes);
  }
  expect(sent).toEqual(['POST /api/repo/main {"branch":"two","commit":"bb","main":"aa"} 300000']);

  // With more such plugins than the list shows, the dialog says how many there are.
  const onMachines = many.map((i) => ({
    id: `m${i}`,
    change: "added" as const,
    parts: ["machine" as const],
    packages: [],
  }));
  now = { ...changes, plugins: [...changes.plugins, ...onMachines] };
  const done = all.acceptBranch("two", { commit: "bb", main: "aa" });
  await expect.poll(() => questions).toHaveLength(1);
  const detail = questions.pop()?.detail ?? "";
  expect(detail).toContain("which 10 of these plugins have.");
  const named = /These plugins change:\n((?: {2}.*\n)+)/.exec(detail)?.[1]?.trimEnd().split("\n") ?? [];
  expect(named).toHaveLength(5);
  for (const line of named.slice(0, 4)) expect(line).toContain("on your machines");
  expect(named[4]).toBe("  and 16 more");
  answer(false);
  expect(await done).toBe(false);

  now = {
    ...changes,
    plugins: [...changes.plugins, { id: "zoo", change: "added", parts: ["agent"], packages: [] }],
  };
  const withAgent = all.acceptBranch("two", { commit: "bb", main: "aa" });
  await expect.poll(() => questions).toHaveLength(1);
  const aboutAgent = questions.pop()?.detail ?? "";
  expect(aboutAgent).toContain("\n  zoo (added), runs with the agent\n");
  expect(aboutAgent).toContain("the part for the agent too, which 1 of these plugins has. Pi loads it in each session");
  answer(false);
  await withAgent;

  // A no asks nothing.
  sent.length = 0;
  await all.refuseBranch("two", "bb");
  expect(sent).toEqual(['POST /api/repo/refuse {"branch":"two","commit":"bb"} undefined']);
  expect(questions).toEqual([]);
});

test("the whole repo goes to a remote only after a yes that names the address", async () => {
  let remote: RepoRemote | null = null;
  const sent: string[] = [];
  const all = management(
    {
      ...server,
      request: async (method: string, path: string, body?: object, timeout?: number) => {
        if (method !== "GET") sent.push(`${method} ${path} ${JSON.stringify(body)} ${timeout}`);
        return { remote };
      },
    },
    confirm,
    null,
  );
  questions.length = 0;
  for (const [address, text] of [
    ["", "such as https://github.com/"],
    ["git@github.com:ada/plugins.git", "such as https://github.com/"],
    ["http://example.com/ada/plugins.git", "such as https://github.com/"],
    ["ssh://git@github.com/ada/plugins.git", "such as https://github.com/"],
    ["https://github.com", "such as https://github.com/"],
    ["https://github.com/ada/plugins.git?a", "such as https://github.com/"],
    ["https://secret@github.com/ada/plugins.git", "Leave the login out"],
  ] as const)
    await expect(all.setRepoRemote(address)).rejects.toThrow(text);
  await expect(all.removeRepoRemote()).rejects.toThrow("no remote any more");
  expect(questions).toEqual([]);

  const answers = async (run: () => Promise<boolean>, yes: boolean) => {
    const done = run();
    await expect.poll(() => questions).toHaveLength(1);
    expect(sent).toEqual([]);
    answer(yes);
    expect(await done).toBe(yes);
    return questions.pop();
  };
  // The dialog names the host as it is, and not as it looks.
  const set = () => all.setRepoRemote(" https://gıthub.com/ada/plugins.git\n");
  const question = await answers(set, false);
  expect(question?.message).toBe("Push your whole repo to “https://xn--gthub-n4a.com/ada/plugins.git”?");
  expect(question?.detail).not.toContain("takes the place");
  expect(sent).toEqual([]);

  const address = "https://example.com/ada/old.git";
  remote = { address, looked: null, pushed: null, current: false, problem: "", request: "" };
  expect((await answers(set, true))?.detail).toContain("This takes the place of “https://example.com/ada/old.git”");
  expect(sent.splice(0)).toEqual([
    'PUT /api/repo/remote {"address":"https://xn--gthub-n4a.com/ada/plugins.git"} undefined',
  ]);
  expect((await answers(all.removeRepoRemote, true))?.message).toBe(`Remove the remote “${address}”?`);
  expect(sent.splice(0)).toEqual(["DELETE /api/repo/remote undefined undefined"]);
  expect(await all.syncRepoRemote()).toEqual(remote);
  expect(sent).toEqual(["POST /api/repo/remote/sync undefined 780000"]);
  expect(questions).toEqual([]);
});

test("an agent's request for a link names its session, and only a yes asks the person in a dialog", async () => {
  questions.length = 0;
  requests = [];
  const bodies: object[] = [];
  const answers = {
    ...server,
    plugins: [{ ...plugin, id: "notes", name: "My notes", folder: null }],
    request: async (method: string, path: string, body?: object) => {
      if (method === "POST") bodies.push({ path, ...body });
      return server.request(method, path, body);
    },
  };
  const all = management(answers, confirm, null);
  const path = "/api/link-requests/answer";
  expect(await all.answerLinkRequest("m1", asks.folder, false)).toBe(true);
  expect(bodies).toEqual([{ path, machine: "m1", folder: asks.folder, yes: false }]);
  bodies.length = 0;
  await expect(all.answerLinkRequest("m1", "/home/ada/other", true)).rejects.toThrow("does not wait");
  for (const yes of [false, true]) {
    const done = all.answerLinkRequest("m1", asks.folder, true);
    await expect.poll(() => questions).toHaveLength(1);
    const question = questions.pop();
    expect(question?.message).toBe("Link the folder “/home/ada/notes” on “devbox”?");
    expect(question?.detail).toContain(
      "The session “Notes And more” on this machine asks you for this. The folder then runs in place of your plugin “My notes”.\n\nYou added",
    );
    expect(bodies).toEqual([]);
    answer(yes);
    expect(await done).toBe(yes);
  }
  expect(bodies).toEqual([{ path, machine: "m1", folder: asks.folder, yes: true }]);
});

/** A machine with one session, whose runner gives these answers in turn. */
function oneSession(...answers: (Archiving | Error)[]) {
  const session = { id: "m1/s", title: "Fix\nit\u202e", running: true, open: true } as unknown as Session;
  const old = {
    id: "m1/old",
    machine: "m1",
    folder: "/p",
    title: "A\nb",
    archived: "2027-01-01T12:00:05Z",
    worktrees: [],
  };
  const asked: string[] = [];
  const sessions = {
    session: (id: string) => (id === session.id ? { ...session } : undefined),
    archive: async (id: string, lose: boolean) => {
      asked.push(`archive ${id} ${lose}`);
      const next = answers.shift();
      if (!next || next instanceof Error) throw next ?? new Error("no answer is left");
      return next;
    },
    sessionOp: async (op: string, id: string) => {
      asked.push(`${op} ${id}`);
      return [];
    },
    archivedSession: async (id: string) => (id === old.id ? old : undefined),
    deleteArchived: async ({ id, archived }: { id: string; archived: string }) => {
      asked.push(`delete ${id} of ${archived}`);
    },
    machineName: (machine: string) => `the ${machine}`,
    wake: () => {},
    stopWaking: () => {},
  };
  questions.length = 0;
  return { asked, session, all: management(null, confirm, sessions) };
}

const changes = [..."abcdefghijk"].map((name) => ` M ${name}\u202e.ts`).concat("and 7 more");
const refused: Archiving = {
  lost: [{ path: "/w/x", changes, commits: ["1a2b3c4 Fix y"], problem: "" }],
  warnings: ["The remote did not answer."],
};

test("archiving asks nothing if no work would be lost", async () => {
  const { asked, all } = oneSession({ warnings: ["w"] }, new Error("the script failed"));
  expect(await all.archiveSession("m1/s")).toEqual(["w"]);
  await expect(all.archiveSession("m1/s")).rejects.toThrow("the script failed");
  await expect(all.archiveSession("m1/t")).rejects.toThrow("not in the list");
  expect(asked).toEqual(["archive m1/s false", "archive m1/s false"]);
  expect(questions).toEqual([]);
});

test("before archiving loses work, the person sees it and says yes", async () => {
  const no = oneSession(refused);
  const first = no.all.archiveSession("m1/s");
  await expect.poll(() => questions).toHaveLength(1);
  const [question] = questions;
  expect(question?.message).toBe("Archive “Fix it” and lose work?");
  const named = [..."abcdefghij"].map((name) => `  M ${name} .ts\n`).join("");
  expect(question?.detail).toContain(
    `/w/x\nNot committed:\n${named}  and 8 more\nCommits that no remote has:\n  1a2b3c4 Fix y\n`,
  );
  expect(question?.detail).toContain("The remote did not answer.");
  answer(false);
  expect(await first).toBe(null);
  expect(no.asked).toEqual(["archive m1/s false"]);

  // The first yes did not arrive, and the runner refuses once more.
  const yes = oneSession(refused, refused, { warnings: [] });
  const second = yes.all.archiveSession("m1/s");
  for (const count of [1, 2]) {
    await expect.poll(() => questions).toHaveLength(count);
    answer(true);
  }
  expect(await second).toEqual([]);
  expect(yes.asked).toEqual(["archive m1/s false", "archive m1/s true", "archive m1/s true"]);
});

test("after a no, a session that the runner has closed before it refused goes on", async () => {
  const { asked, session, all } = oneSession(refused, refused);
  const closing = async () => {
    const answered = all.archiveSession("m1/s");
    session.open = false;
    return answered;
  };
  const first = closing();
  await expect.poll(() => questions).toHaveLength(1);
  session.open = true;
  // Another question is open, so this one cannot be asked.
  await expect(closing()).rejects.toThrow("already asking");
  expect(asked.at(-1)).toBe("open m1/s");
  answer(false);
  expect(await first).toBe(null);
  expect(asked).toEqual(["archive m1/s false", "archive m1/s false", "open m1/s", "open m1/s"]);
});

test("an archived session is only deleted after a yes", async () => {
  const { asked, all } = oneSession();
  await expect(all.deleteArchivedSession("m1/s")).rejects.toThrow("not among the archived ones");
  for (const yes of [false, true]) {
    questions.length = 0;
    const answered = all.deleteArchivedSession("m1/old");
    await expect.poll(() => questions).toHaveLength(1);
    expect(questions[0]?.message).toBe("Delete “A b” for good?");
    expect(questions[0]?.detail).toContain("It ran in /p on “the m1”, and was archived on January 1, 2027 at ");
    expect(asked).toEqual([]);
    answer(yes);
    expect(await answered).toBe(yes);
  }
  expect(asked).toEqual(["delete m1/old of 2027-01-01T12:00:05Z"]);
});

test("the person sees the line for SSH before the app adds it, and before it is gone", async () => {
  questions.length = 0;
  const done: string[] = [];
  const line = 'Include "/home/ada/app/config"';
  const ssh = {
    setup: { on: false, line, hosts: {} },
    setUp: async () => void done.push("set up"),
    undo: () => void done.push("undone"),
  };
  const all = management(server, confirm, null, ssh);
  for (const yes of [false, true])
    for (const call of [all.setUpSSH, all.undoSSH]) {
      const asked = questions.length;
      const answered = call();
      await expect.poll(() => questions).toHaveLength(asked + 1);
      expect(questions.at(-1)?.detail).toContain(line);
      expect(done).toEqual(yes && call === all.undoSSH ? ["set up"] : []);
      answer(yes);
      expect(await answered).toBe(yes);
    }
  expect(done).toEqual(["set up", "undone"]);
});
