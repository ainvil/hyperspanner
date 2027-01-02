// Stands in for a place such as GitHub: one private repo, which git's own program for HTTP serves.

import { execFile, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { promisify } from "node:util";

export class GitHost {
  private readonly dir = mkdtempSync(join(tmpdir(), "hs-git-"));
  private readonly server = createServer((req, res) => void this.answer(req, res));
  password = "the-login";

  async listen(): Promise<void> {
    this.server.listen(0, "127.0.0.1");
    await once(this.server, "listening");
    await this.git(".", "init", "--quiet", "--bare", "--initial-branch=main", "plugins.git");
    await this.git("plugins.git", "config", "http.receivepack", "true");
  }

  get address(): string {
    return `http://127.0.0.1:${(this.server.address() as AddressInfo).port}/plugins.git`;
  }

  /** The file with the server's login, which stays as it is when the password here changes. */
  logins(): string {
    const file = join(this.dir, "logins.json");
    const { origin } = new URL(this.address);
    writeFileSync(file, JSON.stringify([{ sub: "ada", address: origin, user: "ada", password: this.password }]));
    return file;
  }

  /** The commit of `main`. */
  main(): Promise<string> {
    return this.git("plugins.git", "rev-parse", "main");
  }

  /** What somebody else does: a commit on `main` with these files. */
  async push(files: Record<string, string>): Promise<string> {
    await this.git(".", "clone", "--quiet", "plugins.git", "work");
    for (const [name, text] of Object.entries(files)) {
      const file = join(this.dir, "work", name);
      mkdirSync(dirname(file), { recursive: true });
      writeFileSync(file, text);
    }
    await this.git("work", "add", ".");
    await this.git("work", "commit", "--quiet", "--message=From elsewhere");
    await this.git("work", "push", "--quiet", "origin", "main");
    return this.main();
  }

  close(): void {
    this.server.close();
    this.server.closeAllConnections();
    rmSync(this.dir, { recursive: true, force: true });
  }

  private get env(): NodeJS.ProcessEnv {
    const { PATH } = process.env;
    const who = ["AUTHOR", "COMMITTER"].flatMap((role) => [
      [`GIT_${role}_NAME`, "Grace"],
      [`GIT_${role}_EMAIL`, "grace@example.com"],
    ]);
    return { PATH, HOME: this.dir, GIT_CONFIG_NOSYSTEM: "1", ...Object.fromEntries(who) };
  }

  private async git(folder: string, ...args: string[]): Promise<string> {
    const { stdout } = await promisify(execFile)("git", args, { cwd: join(this.dir, folder), env: this.env });
    return stdout.trim();
  }

  private async answer(req: IncomingMessage, res: ServerResponse): Promise<void> {
    if (req.headers.authorization !== `Basic ${Buffer.from(`ada:${this.password}`).toString("base64")}`) {
      res.writeHead(401, { "WWW-Authenticate": 'Basic realm="git"' }).end();
      return;
    }
    const { pathname, searchParams } = new URL(req.url ?? "", this.address);
    const program = spawn("git", ["http-backend"], {
      env: {
        ...this.env,
        GIT_PROJECT_ROOT: this.dir,
        GIT_HTTP_EXPORT_ALL: "1",
        PATH_INFO: pathname,
        QUERY_STRING: searchParams.toString(),
        REQUEST_METHOD: req.method,
        CONTENT_TYPE: req.headers["content-type"],
        CONTENT_LENGTH: req.headers["content-length"],
      },
    });
    req.pipe(program.stdin);
    const all = Buffer.concat(await program.stdout.toArray());
    const end = all.indexOf("\r\n\r\n");
    const head = all.subarray(0, end).toString().split("\r\n");
    const headers = Object.fromEntries(head.map((line) => line.split(": ")));
    const { Status: status = "200", ...others } = headers;
    res.writeHead(Number.parseInt(status, 10), others).end(all.subarray(end + 4));
  }
}
