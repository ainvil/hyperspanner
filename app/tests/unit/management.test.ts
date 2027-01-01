import { expect, test } from "vitest";
import { management, type Question } from "../../src/main/management.ts";

const created = "2027-01-01T12:00:00Z";
const questions: Question[] = [];
let requests: string[] = [];
let answer: (yes: boolean) => void = () => {};

const server = {
  server: "https://hyperspanner.example",
  request: async (method: string, path: string) => {
    requests.push(`${method} ${path}`);
    const machine = {
      id: "m1",
      name: "devbox",
      created,
      connected: true,
      sameKey: false,
      unusedToken: false,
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
  const all = management(server, confirm);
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
  const all = management(server, confirm);
  for (const name of ["", "a\nb", "a\u202eb", "x".repeat(101), {} as string])
    await expect(all.addMachine(name)).rejects.toThrow("1 to 100 characters");
  await expect(all.removeMachine("m2")).rejects.toThrow("no such machine");
  await expect(all.removeApp("a1")).rejects.toThrow("no such app");
  expect(questions).toEqual([]);
});

test("without a server, nothing asks the person", async () => {
  questions.length = 0;
  const all = management(null, confirm);
  await expect(all.addMachine("box")).rejects.toThrow("needs a server");
  await expect(all.listMachines()).rejects.toThrow("needs a server");
  expect(questions).toEqual([]);
});
