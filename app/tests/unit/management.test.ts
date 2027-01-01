import { expect, test } from "vitest";
import type { Archiving } from "../../src/main/client.ts";
import { management, type Question } from "../../src/main/management.ts";
import type { Mod, Session } from "../../src/shared/api.ts";

const created = "2027-01-01T12:00:00Z";
const questions: Question[] = [];
let requests: string[] = [];
let answer: (yes: boolean) => void = () => {};

const mod: Mod = {
  ...{ id: "c1", name: "Clock", api: 1, hash: "12ab", changed: created, error: null, created },
  ...{ machine: "m1", folder: "/home/ada/clock", linked: true },
};
const server = {
  mods: [mod],
  server: "https://hyperspanner.example",
  request: async (method: string, path: string, body?: object) => {
    requests.push(
      `${method} ${path}${(method === "PATCH" || path.startsWith("/api/mods")) && body ? ` ${JSON.stringify(body)}` : ""}`,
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
  // A mod can pass anything. What is not false asks too.
  const odd = all.letReachOthers("m1", "false" as unknown as boolean);
  await expect.poll(() => questions).toHaveLength(1);
  answer(false);
  expect(await odd).toBe(false);
  await expect(all.letReachOthers("m2", true)).rejects.toThrow("no such machine");
});

test("without a server, nothing asks the person", async () => {
  questions.length = 0;
  const all = management(null, confirm, null);
  await expect(all.addMachine("box")).rejects.toThrow("needs a server");
  await expect(all.listMachines()).rejects.toThrow("needs a server");
  expect(questions).toEqual([]);
});

test("each change of the mods asks the person first, and names the folder and the machine", async () => {
  questions.length = 0;
  requests = [];
  const all = management(server, confirm, null);
  const changes = [
    {
      call: () => all.linkMod("m1", "~/clock"),
      question: "Link the folder “~/clock” on “devbox”?",
      request: 'POST /api/mods {"machine":"m1","folder":"~/clock"}',
    },
    {
      call: () => all.moveMod("c1", "m1", "/x"),
      question: "Link the mod “Clock” to the folder “/x” on “devbox”?",
      request: 'PATCH /api/mods/c1 {"machine":"m1","folder":"/x"}',
    },
    {
      call: () => all.unlinkMod("c1"),
      question: "End the link of the mod “Clock”?",
      request: "DELETE /api/mods/c1/link",
    },
    { call: () => all.removeMod("c1"), question: "Remove the mod “Clock”?", request: "DELETE /api/mods/c1" },
  ];
  for (const { call, question, request } of changes)
    for (const yes of [false, true]) {
      requests = [];
      questions.length = 0;
      const done = call();
      await expect.poll(() => questions).toMatchObject([{ message: question }]);
      const sent = () => requests.filter((r) => !r.startsWith("GET"));
      expect(sent()).toEqual([]);
      answer(yes);
      expect(await done).toBe(yes);
      expect(sent()).toEqual(yes ? [request] : []);
    }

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
    await expect(all.linkMod("m1", folder)).rejects.toThrow("1 to 1000 characters");
  await expect(all.linkMod("m2", "/a")).rejects.toThrow("no such machine");
  for (const call of [all.unlinkMod, all.removeMod]) await expect(call("c2")).rejects.toThrow("no such mod");
  await expect(all.moveMod("c2", "m1", "/a")).rejects.toThrow("no such mod");
  expect(questions).toEqual([]);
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
