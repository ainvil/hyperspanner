import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { once } from "node:events";

/**
 * Starts the container, and removes it once the input closes, which also happens if something kills the test program.
 * The shell does both, so that a kill while the container starts leaves nothing behind either.
 * It ignores SIGPIPE, which would end it before the removal if nobody reads that the container has started.
 */
const UNTIL_INPUT_CLOSES = `trap "" PIPE
docker run --detach --name "$0" "$@" >/dev/null && echo started 2>/dev/null && cat
docker rm --force --volumes "$0" >/dev/null`;

/**
 * Starts an image whose first process has to be its own, such as systemd, in a container that can restart.
 * The container ends with `stop`, and also with this process, unless something kills the shell too.
 */
export async function startContainer(options: string[], image: string) {
  const container = `hyperspanner-test-${randomBytes(16).toString("hex")}`;
  // In a session of its own, since Ctrl+C in a terminal also reaches the other processes of this one.
  const shell = spawn("sh", ["-c", UNTIL_INPUT_CLOSES, container, ...options, image], {
    detached: true,
    stdio: ["pipe", "pipe", "inherit"],
  });
  const exited = once(shell, "exit");
  const failed = exited.then(() => assert.fail(`docker run ${image} failed`));
  await Promise.race([once(shell.stdout, "data"), failed]);
  const stop = async () => {
    shell.stdin.end();
    const [code] = await exited;
    assert.equal(code, 0, `${container} is left`);
  };
  return { container, stop };
}
