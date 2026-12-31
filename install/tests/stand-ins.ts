import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

/** Puts a program `ssh` in front of the real one on the PATH, for install.sh and for the app. */
export function stubSsh(dir: string, script: string): void {
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(bin, "ssh"), `#!/bin/sh\n${script}\n`, { mode: 0o755 });
  process.env.PATH = `${bin}:${process.env.PATH}`;
}

/** Writes a copy of a release's install.sh to `file`, which downloads from the release's folder instead of GitHub. */
export function localInstaller(release: string, file: string): void {
  const script = readFileSync(join(release, "install.sh"), "utf8");
  const local = script.replace(/^RELEASE=https:.*$/m, `RELEASE='file://${release}'`);
  if (local === script) throw new Error("install.sh does not name the release's address where the test looks for it");
  writeFileSync(file, local);
}
