package server

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/dockertest"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// container is a machine of its own, which has systemd and Docker, and a user who may use sudo.
type container struct {
	t       *testing.T
	name    string
	folder  string   // on this computer, which the machine has too
	forward []string // the ports of this computer that the machine reaches
}

const machineImage = "hyperspanner-examples-test"

// newContainer starts one on which the addresses of these servers work, although they listen only on this computer.
func newContainer(t *testing.T, servers ...string) *container {
	t.Helper()
	file, err := os.Open("../../tests/machine/Dockerfile")
	check(t, err)
	defer file.Close()
	build := exec.Command("docker", "build", "--quiet", "--tag", machineImage, "-")
	build.Stdin = file
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("docker build: %v\n%s", err, out)
	}

	// Not t.TempDir(), whose path is too long for a socket.
	folder, err := os.MkdirTemp("", "hs-")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(folder) })
	check(t, os.Chmod(folder, 0o755))
	c := &container{t: t, folder: folder}
	for _, address := range servers {
		_, port, err := net.SplitHostPort(strings.TrimPrefix(address, "http://"))
		check(t, err)
		listener, err := net.Listen("unix", filepath.Join(folder, port))
		check(t, err)
		t.Cleanup(func() { listener.Close() })
		go passOn(listener, "127.0.0.1:"+port)
		c.forward = append(c.forward, port)
	}

	// Systemd needs --privileged, and so does a Docker in Docker.
	name, stop, err := dockertest.StartMachine([]string{"--privileged", "--volume", folder + ":/srv/test"}, machineImage)
	check(t, err)
	t.Cleanup(stop)
	c.name = name
	return c
}

// passOn gives each connection to an address.
func passOn(listener net.Listener, address string) {
	for {
		near, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer near.Close()
			far, err := net.Dial("tcp", address)
			if err != nil {
				return
			}
			defer far.Close()
			go func() {
				io.Copy(far, near)
				far.(*net.TCPConn).CloseWrite()
			}()
			io.Copy(near, far)
		}()
	}
}

// boot waits for systemd, and starts the runner and what leads to the servers of this computer.
func (c *container) boot() {
	c.t.Helper()
	c.until("the machine has started", func() bool {
		out, _ := exec.Command("docker", "exec", c.name, "systemctl", "is-system-running").Output()
		return strings.HasPrefix(string(out), "running") || strings.HasPrefix(string(out), "degraded")
	})
	for _, port := range c.forward {
		c.asRoot("systemd-run --quiet node /opt/forward.mjs " + port + " /srv/test/" + port)
	}
}

func (c *container) serve() {
	c.t.Helper()
	c.must("systemd-run --user --quiet --unit hyperspanner-runner .local/bin/hyperspanner-runner serve")
	c.until("the runner answers", func() bool {
		_, err := c.try("test -S .local/state/hyperspanner/sockets/runner.sock")
		return err == nil
	})
}

func (c *container) until(what string, ok func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(time.Minute); !ok(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("not within a minute: %s", what)
		}
	}
}

func (c *container) asRoot(command string) string {
	c.t.Helper()
	out, err := exec.Command("docker", "exec", c.name, "sh", "-euc", command).CombinedOutput()
	if err != nil {
		c.t.Fatalf("%s: %v\n%s", command, err, out)
	}
	return string(out)
}

// try runs a command in a new login shell of the user, which has the variables of a session.
func (c *container) try(command string, input ...string) (string, error) {
	cmd := exec.Command("docker", "exec", "--interactive", c.name, "su", "--login", "tester", "--command", "export XDG_RUNTIME_DIR=/run/user/$(id -u); "+command)
	cmd.Stdin = strings.NewReader(strings.Join(input, ""))
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (c *container) must(command string, input ...string) string {
	c.t.Helper()
	out, err := c.try(command, input...)
	if err != nil {
		c.t.Fatalf("%s: %v\n%s", command, err, out)
	}
	return out
}

// contents lists all that a second run of a script must not change: the packages, the services, the containers and the files of the user and the system.
func (c *container) contents() string {
	c.t.Helper()
	return c.asRoot(`dpkg-query --show
systemctl show --property=Id,MainPID,ActiveEnterTimestamp 'postgresql*' 'valkey*' docker.service
docker ps --all --quiet | xargs --no-run-if-empty docker inspect --format '{{.Id}} {{.State.StartedAt}}'
find /etc /usr/local /home/tester -path /home/tester/.local/state -prune -o -path /home/tester/.cache -prune -o -type f -print0 | sort --zero-terminated | xargs --null sha256sum
find /etc /usr/local /home/tester -path /home/tester/.local/state -prune -o -path /home/tester/.cache -prune -o -printf '%p %M %u %l\n' | sort`)
}

// TestProjectExamples runs the examples of project scripts in runner/docs/examples on one machine, each of them twice.
func TestProjectExamples(t *testing.T) {
	file := filepath.Join(t.TempDir(), "identity.pem")
	writeKey(t, file, 2048)
	s := newServerWith(t, "ada", map[string]string{"HYPERSPANNER_IDENTITY_KEY_FILE": file})
	app, bao := s.signIn("ada", "Mac"), newOpenBao(t)
	box := app.addMachine("box")
	c := newContainer(t, s.url, bao.url)

	// The runner has the real time limits for the scripts, and not the short ones of the other tests.
	runner := filepath.Join(c.folder, "hyperspanner-runner")
	if out, err := exec.Command("go", "build", "-o", runner, "../../../runner/cmd/hyperspanner-runner").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if out, err := exec.Command("docker", "cp", "../../../install/tests/forward.mjs", c.name+":/opt/forward.mjs").CombinedOutput(); err != nil {
		t.Fatalf("docker cp: %v\n%s", err, out)
	}
	c.boot()
	// This machine has the image already, and Docker Hub limits how many it gives out.
	if out, err := exec.Command("sh", "-c", `docker save postgres:17-alpine | docker exec --interactive "$0" docker load`, c.name).CombinedOutput(); err != nil {
		t.Fatalf("docker load: %v\n%s", err, out)
	}
	// The repos of the examples do not exist, so a folder stands in for GitHub.
	c.asRoot(`git config --system url./srv/repos/.insteadOf https://github.com/example/
git config --system safe.directory '*'
for name in shop blog site api; do git init --quiet --bare --initial-branch=main /srv/repos/$name.git; done`)
	c.must("mkdir --parents .local/bin && cp /srv/test/hyperspanner-runner .local/bin && echo 'export BAO_ADDR=" + bao.url + "' >>.profile")
	c.serve()
	c.must(".local/bin/hyperspanner-runner join "+s.url, box.token+"\n")
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := c.try("journalctl --user --unit hyperspanner-runner --no-pager; tail -n 50 .local/state/hyperspanner/setups/*.out .local/state/hyperspanner/setups/projects/*.out")
			t.Logf("on the machine:\n%s", out)
		}
	})

	// The rule in the docs for the project shop, and its secret.
	setup := docBlocks(t, "sh", setsUp)
	owner := regexp.MustCompile(`Its owner has the ID <code>([^<]+)</code>`).FindStringSubmatch(s.openPages("ada").open("/machines/" + box.id).body)
	if owner == nil {
		t.Fatal("the page of a machine does not show the ID of its owner")
	}
	bao.sh(strings.ReplaceAll(setup[0], "https://hyperspanner.example.com", s.url))
	bao.sh(strings.ReplaceAll(setup[3], "<ID>", owner[1]))
	bao.sh("bao kv put secret/shop token=the-one-of-shop")

	g := app.addMachine("git").join().git().clone()
	list := app.followProjects()
	personal := app.setupOfMachine(box.id)
	// ran waits until a script has worked after this time, and returns when.
	ran := func(name string, get func() *wire.Setup, since time.Time) time.Time {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
			s := get()
			if s != nil && s.State == wire.SetupFailed {
				t.Fatalf("%s: %s", name, s.Error)
			}
			if s != nil && s.State == wire.SetupDone && s.Ran != nil && s.Ran.After(since) {
				return *s.Ran
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s has not ended: %+v", name, s)
			}
		}
	}
	var personalRan time.Time
	examples := []struct {
		name     string
		projects []string
		works    func()
		gone     string // fails once the projects have left
	}{
		{"shell", []string{"api"}, func() {
			c.until("the database answers", func() bool {
				out, err := c.try("PGPASSWORD=api psql --host 127.0.0.1 --port 5433 --username postgres --tuples-only --no-align --command 'SELECT 42'")
				return err == nil && out == "42"
			})
		}, "docker volume inspect api_data"},
		{"mise", []string{"site"}, func() {
			c.until("the service answers", func() bool { out, err := c.try("valkey-cli ping"); return err == nil && out == "PONG" })
			equal(t, strings.HasPrefix(c.must("cd projects/site/site && node --version"), "v22."), true)
			equal(t, strings.HasPrefix(c.must("node --version"), "v24."), true) // the machine's own stays outside of the project
		}, "valkey-cli ping"},
		{"ansible", []string{"blog", "shop"}, func() {
			for _, name := range []string{"blog", "shop"} {
				c.until("the database "+name+" answers", func() bool {
					out, err := c.try("psql --tuples-only --no-align --command 'SELECT current_database()' " + name)
					return err == nil && out == name
				})
			}
			equal(t, c.must("cat .config/shop/token"), "the-one-of-shop")
			equal(t, c.must("stat --format %a .config/shop .config/shop/token"), "700\n600")
		}, "psql --command 'SELECT 1' blog || psql --command 'SELECT 1' shop || test -e .config/shop"},
	}
	for _, e := range examples {
		if out, err := exec.Command("cp", "--recursive", "../../../runner/docs/examples/"+e.name+"/.", g.dir).CombinedOutput(); err != nil {
			t.Fatalf("cp: %v\n%s", err, out)
		}
		g.commit(nil)
		g.accepts(app)
		for _, name := range e.projects {
			equal(t, app.place(name, box.id).StatusCode, http.StatusNoContent)
		}
		first := map[string]time.Time{}
		for _, name := range e.projects {
			first[name] = ran(name, app.setupOf(list, name), time.Time{})
		}
		e.works()

		before := c.contents()
		if _, err := os.Stat(filepath.Join(g.dir, "personal")); err == nil {
			personalRan = ran("personal", personal, personalRan)
			equal(t, app.call("POST", "/api/machines/"+box.id+"/personal/update", "").StatusCode, http.StatusNoContent)
			personalRan = ran("personal", personal, personalRan)
		}
		for _, name := range e.projects {
			equal(t, app.updates(name).StatusCode, http.StatusNoContent)
			ran(name, app.setupOf(list, name), first[name])
			if e.name == "ansible" {
				if out := c.must("cat .local/state/hyperspanner/setups/projects/" + name + ".setup.out"); !strings.Contains(out, " changed=0 ") {
					t.Errorf("the second run has changed something:\n%s", out)
				} else if strings.Contains(out, "the-one-of-shop") {
					t.Error("the output has the secret")
				}
			}
		}
		if after := c.contents(); after != before {
			t.Errorf("%s: the second run has changed something:\n%s", e.name, differences(t, before, after))
		}
		e.works()
	}

	// A machine that starts again runs no script, and still has the services.
	if out, err := exec.Command("docker", "restart", c.name).CombinedOutput(); err != nil {
		t.Fatalf("docker restart: %v\n%s", err, out)
	}
	c.boot()
	for _, e := range examples {
		e.works()
	}

	c.serve()
	eventually(t, 30*time.Second, "the runner is back", func() bool { return app.connected(box.id) })
	for _, e := range examples {
		for _, name := range e.projects {
			equal(t, app.takeOff(name).StatusCode, http.StatusNoContent)
			for deadline := time.Now().Add(2 * time.Minute); placesOf(list())[name] != ""; time.Sleep(200 * time.Millisecond) {
				if l := app.leaving(list, name); l != nil && l.Step == wire.LeavingAsks {
					equal(t, app.confirmsLeaving(name, l, "").StatusCode, http.StatusNoContent)
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s is still on the machine: %+v", name, app.leaving(list, name))
				}
			}
		}
		if out, err := c.try(e.gone); err == nil {
			t.Errorf("%s: the teardown has left something: %s", e.name, out)
		}
	}
}

// differences returns the lines in which two texts differ.
func differences(t *testing.T, before, after string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"before": before, "after": after} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	cmd := exec.Command("diff", "--unified=0", "before", "after")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Run() // fails if they differ
	return fmt.Sprintf("%.10000s", out.String())
}
