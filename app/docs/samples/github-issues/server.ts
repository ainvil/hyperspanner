import { addFunction, type Program, sendUpdate, store } from "hyperspanner/program";

/** Another address is for GitHub Enterprise Server, such as https://github.example.com/api/v3. */
const GITHUB = process.env.GITHUB_API_URL ?? "https://api.github.com";
/** GitHub gives out 100 issues and pull requests at once. */
const PAGES = 5;

/**
 * The login for GitHub, which a public repo does not need. A token that can only read the issues of the repo is enough.
 * It comes from a variable of the plugin host. To have it in OpenBao or Vault instead:
 *
 * 1. Set up the sample `openbao`, and copy its file `openbao.ts` into this folder.
 * 2. Write at the top of this file: `import { readSecret } from "./openbao.ts";`
 * 3. Write in this function: `return (await readSecret("secret/data/plugins")).github;`
 *
 * Do not put the token into this file or into the store.
 */
async function login(): Promise<string | undefined> {
  return process.env.GITHUB_TOKEN;
}

/** What the person has entered. The folder is the one for the sessions, on the machine with this ID. */
export type Settings = { repo: string; machine: string; folder: string };
/** `session`: the ID of the last one that was started for the issue. */
export type Issue = { number: number; title: string; url: string; session?: string };
export type Shown = { settings: Settings; issues: Issue[]; more: boolean };

async function issuesOf(repo: string): Promise<{ issues: Issue[]; more: boolean }> {
  const token = await login();
  const headers = { Accept: "application/vnd.github+json", ...(token && { Authorization: `Bearer ${token}` }) };
  const issues: Issue[] = [];
  for (let page = 1; page <= PAGES; page++) {
    const url = `${GITHUB}/repos/${repo}/issues?state=open&per_page=100&page=${page}`;
    const res = await fetch(url, { headers, signal: AbortSignal.timeout(10_000) });
    if (res.status === 404) throw new Error(`GitHub has no repo ${repo}, or the login may not see it.`);
    if (!res.ok) throw new Error(`GitHub refuses the list of issues: ${res.status}`);
    const list = (await res.json()) as { number: number; title: string; html_url: string; pull_request?: object }[];
    // For GitHub, a pull request is an issue too.
    for (const { number, title, html_url, pull_request } of list)
      if (!pull_request) issues.push({ number, title, url: html_url });
    if (list.length < 100) return { issues, more: false };
  }
  return { issues, more: true };
}

const keyOf = (repo: string, number: number) => `session ${repo}#${number}`;

async function show(): Promise<Shown> {
  const settings = await store.get<Settings>("settings");
  if (!settings) throw new Error("Nobody has chosen a repo yet.");
  const { issues, more } = await issuesOf(settings.repo);
  const keys = new Set(await store.keys());
  for (const issue of issues) {
    const key = keyOf(settings.repo, issue.number);
    if (keys.has(key)) issue.session = await store.get<string>(key);
  }
  return { settings, issues, more };
}

export default (() => {
  addFunction("show", show);
  addFunction("settings", () => store.get<Settings>("settings"));
  addFunction("save", async (settings: Settings) => {
    if (!/^[\w.-]+\/[\w.-]+$/.test(settings.repo)) throw new Error("A repo is written as owner/name.");
    await store.set("settings", settings);
    sendUpdate("changed");
  });
  addFunction("started", async (repo: string, number: number, session: string) => {
    await store.set(keyOf(repo, number), session);
    sendUpdate("changed");
  });
}) satisfies Program;
