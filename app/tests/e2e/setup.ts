import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

/** Builds the runner once for all tests, which find it through RUNNER. */
export default function build(): () => void {
  const dir = mkdtempSync(join(tmpdir(), "hs-runner-"));
  process.env.RUNNER = join(dir, "hyperspanner-runner");
  execFileSync("go", ["build", "-o", process.env.RUNNER, "./runner/cmd/hyperspanner-runner"], {
    cwd: join(import.meta.dirname, "../../.."),
    stdio: "inherit",
  });
  return () => rmSync(dir, { recursive: true, force: true });
}
