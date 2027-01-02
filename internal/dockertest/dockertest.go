// Package dockertest starts the servers that tests need in Docker.
package dockertest

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"sync"
)

// The first process of the container is this shell, and not the server.
// It ends once its input closes, and Docker then kills the server and removes the container.
// The server's output goes to the container's log only.
const untilInputCloses = `echo started; docker-entrypoint.sh "$@" </dev/null >&2 & cat`

// inputs has those of the containers that run. Go closes a file that nothing refers to any more, such as after a test that does not keep stop.
var inputs sync.Map

// Start runs an image whose entrypoint is `docker-entrypoint.sh`, and returns the name of its container once that runs.
// The server in it may need longer until it answers.
// The container ends with `stop`, and also with this process, however that ends: this process holds the container's input open.
// The options are those of `docker run`, which can take the values of variables from env.
func Start(env, options []string, image string, args ...string) (container string, stop func(), err error) {
	container = "hyperspanner-test-" + rand.Text()
	all := append([]string{"run", "--rm", "--interactive", "--attach", "stdin", "--attach", "stdout", "--name", container, "--entrypoint", "sh"}, options...)
	all = append(append(all, image, "-c", untilInputCloses, "sh"), args...)
	run := exec.Command("docker", all...)
	run.Env = append(os.Environ(), env...)
	run.Stderr = os.Stderr // Docker tells there that it downloads the image
	stdin, err := run.StdinPipe()
	if err != nil {
		return "", nil, err
	}
	stdout, err := run.StdoutPipe()
	if err != nil {
		return "", nil, err
	}
	if err := run.Start(); err != nil {
		return "", nil, err
	}
	inputs.Store(container, stdin)
	stop = func() {
		inputs.Delete(container)
		stdin.Close()
		run.Wait() // until Docker has removed the container
	}
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		stdin.Close()
		return "", nil, fmt.Errorf("docker run %s: %w", image, run.Wait())
	}
	return container, stop, nil
}
