import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { once } from "node:events";
import { startShell } from "../../app/tests/e2e/program.ts";

/**
 * Starts the container, and removes it once the input closes, which also happens if something kills the test program.
 * The shell does both, so that a kill while the container starts leaves nothing behind either.
 * It ignores SIGPIPE, which would end it before the removal if nobody reads that the container has started.
 */
const UNTIL_INPUT_CLOSES = `trap "" PIPE
docker run --detach --name "$@" >/dev/null && echo started 2>/dev/null && cat
docker rm --force --volumes "$1" >/dev/null`;

/**
 * Starts an image whose first process has to be its own, such as systemd, in a container that can restart.
 * The container ends with `stop`, and also with this process, unless something kills the shell too.
 */
export async function startContainer(options: string[], image: string) {
  const container = `hyperspanner-test-${randomBytes(16).toString("hex")}`;
  const shell = startShell(UNTIL_INPUT_CLOSES, [container, ...options, image]);
  const failed = shell.exited.then(() => assert.fail(`docker run ${image} failed`));
  await Promise.race([once(shell.stdout, "data"), failed]);
  const stop = async () => {
    assert.equal(await shell.stop(), 0, `${container} is left`);
  };
  return { container, stop };
}
