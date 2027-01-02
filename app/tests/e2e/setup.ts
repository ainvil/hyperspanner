import { execFileSync, spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { once } from "node:events";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { setTimeout as wait } from "node:timers/promises";

const docker = (...args: string[]) => execFileSync("docker", args, { encoding: "utf8" }).trim();

/**
 * Builds the Go programs once for all tests, and starts a PostgreSQL and the fake login provider for the servers.
 * The tests find them through PROGRAMS, POSTGRES_CONTAINER, POSTGRES_URL, OIDC_ISSUER and OIDC_SECRET.
 */
export default async function setUp(): Promise<() => void> {
  const dir = mkdtempSync(join(tmpdir(), "hs-programs-"));
  const ends = [() => rmSync(dir, { recursive: true, force: true })];
  const tearDown = () => {
    for (const end of ends.toReversed()) end();
  };
  try {
    const sources = [
      "./runner/cmd/hyperspanner-runner",
      "./server/cmd/hyperspanner-server",
      "./server/tests/fake-login",
      "./server/tests/fake-backend",
    ];
    // As in the server's own tests: its machines go to sleep after seconds instead of minutes.
    const own = "github.com/ainvil/hyperspanner";
    const times = { pace: "200ms", minute: "1s", startLasts: "30s" };
    const variables = [
      "main.version=test",
      ...Object.entries(times).map(([name, time]) => `${own}/server/internal/server.${name}=${time}`),
      `${own}/runner/internal/runner.useLasts=3s`,
    ];
    const flags = variables.map((v) => `-X ${v}`).join(" ");
    execFileSync("go", ["build", "-ldflags", flags, "-o", `${dir}/`, ...sources], {
      cwd: join(import.meta.dirname, "../../.."),
      stdio: "inherit",
    });
    const secret = randomBytes(16).toString("hex");
    const login = spawn(join(dir, "fake-login"), ["--client-secret", secret], { stdio: ["ignore", "pipe", "inherit"] });
    ends.push(() => login.kill());
    const [issuer] = await once(createInterface({ input: login.stdout }), "line");

    const password = randomBytes(16).toString("hex");
    const options = ["--detach", "--rm", "--publish", "127.0.0.1::5432", "--tmpfs", "/var/lib/postgresql/data"];
    const postgres = ["--env", `POSTGRES_PASSWORD=${password}`, "postgres:17-alpine", "-c", "fsync=off"];
    const container = docker("run", ...options, ...postgres);
    ends.push(() => docker("rm", "--force", "--volumes", container));
    for (let tries = 0; ; tries++) {
      try {
        docker("exec", container, "pg_isready", "--host", "127.0.0.1");
        break;
      } catch (e) {
        if (tries === 100) throw e;
        await wait(200);
      }
    }
    Object.assign(process.env, {
      PROGRAMS: dir,
      POSTGRES_CONTAINER: container,
      POSTGRES_URL: `postgres://postgres:${password}@${docker("port", container, "5432/tcp")}`,
      OIDC_ISSUER: issuer,
      OIDC_SECRET: secret,
    });
  } catch (e) {
    tearDown();
    throw e;
  }
  return tearDown;
}
