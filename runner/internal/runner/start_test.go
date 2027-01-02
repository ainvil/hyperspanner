package runner

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/programtest"
)

// pi returns the process of the session's pi and its variables, or 0 if none runs.
func (s *service) pi(session string) (pid int, env map[string]string) {
	for _, p := range s.scopes()[session] {
		if p.name != "pi" {
			continue
		}
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", p.pid))
		env = map[string]string{}
		for line := range strings.SplitSeq(string(b), "\x00") {
			name, value, _ := strings.Cut(line, "=")
			env[name] = value
		}
		if env["PI_CHAT_ID"] == session { // the host also runs `pi --version`, without it
			return p.pid, env
		}
	}
	return 0, nil
}

// newPi waits until a pi other than the last one has started.
func (s *service) newPi(session string, last int) (pid int, env map[string]string) {
	s.t.Helper()
	s.eventually("a new pi runs", func() bool {
		pid, env = s.pi(session)
		return pid != 0 && pid != last && s.phase(session) == "idle"
	})
	return pid, env
}

func (s *service) active(scope string) bool {
	return exec.Command("systemctl", "--user", "--quiet", "is-active", s.scope(scope)).Run() == nil
}

// notOnDisk searches the home folder of the test, which also has the state folder, and the runner's log.
func (s *service) notOnDisk(value string) {
	s.t.Helper()
	if value == "" {
		s.t.Fatal("there is no value to search for")
	}
	files := 0
	filepath.WalkDir(s.home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files++
			if b, _ := os.ReadFile(path); strings.Contains(string(b), value) {
				s.t.Errorf("the value is in %s", path)
			}
		}
		return nil
	})
	if files == 0 {
		s.t.Error("the search found no files")
	}
	out, err := exec.Command("journalctl", "--user", "--no-pager", "-u", s.unit).CombinedOutput()
	if err != nil || strings.Contains(string(out), value) {
		s.t.Errorf("the value is in the runner's log, or there is none: %v", err)
	}
}

// The value of TOKEN is new in each run. The script itself does not have it, so that a search of the disk does not find it there.
const newToken = `
echo run >>"$HOME/runs"
token="token-$(cat /proc/sys/kernel/random/uuid)"
`

func TestStart(t *testing.T) {
	s := newService(t)
	s.quickAnswers()
	project := s.folder("projects/x")
	s.scriptNamed(s.home, "start", "exit 1") // the nearer one counts
	s.scriptNamed(s.folder("projects"), "start", newToken+`
printf 'TOKEN=%s\nFOLDER=%s\nID=%s\n' "$token" "$PWD" "$HYPERSPANNER_SESSION_ID" >"$HYPERSPANNER_ENV_FILE"`)
	a := s.connect()
	a.must("start", "one", project)
	a.attach("one")

	seen := map[string]bool{}
	pid := 0
	check := func() {
		t.Helper()
		var env map[string]string
		pid, env = s.newPi("one", pid)
		token := env["TOKEN"]
		if !strings.HasPrefix(token, "token-") || seen[token] {
			t.Errorf("TOKEN is %q, after %v", token, seen)
		}
		seen[token] = true
		if env["FOLDER"] != project || env["ID"] != "one" {
			t.Errorf("the script ran in %q for the session %q", env["FOLDER"], env["ID"])
		}
		if n := strings.Count(read(t, filepath.Join(s.home, "runs")), "run"); n != len(seen) {
			t.Errorf("the script ran %d times for %d starts of pi", n, len(seen))
		}
	}
	check()
	a.prompt("one", "/reload")
	check()
	syscall.Kill(pid, syscall.SIGKILL)
	s.eventually("the host sees the end of pi", func() bool { return s.phase("one") == "exited" })
	a.prompt("one", "after the end of pi")
	check()
	s.eventually("the answer", func() bool { _, texts := a.timeline("one"); return len(texts) == 2 })
	a.must("close", "one")
	a.must("open", "one")
	check()

	for token := range seen {
		s.notOnDisk(token)
	}
	if exists(s.startFile("one")) {
		t.Error("the file with the variables is still there")
	}
	a.must("remove", "one")
	s.noFilesOf("one")
}

// Without the script, the runner does not even read the login shell's environment.
func TestNoStart(t *testing.T) {
	s := newService(t)
	profile := filepath.Join(s.home, ".profile")
	write(t, profile, read(t, profile)+"echo login >>\"$HOME/logins\"\n")
	a := s.connect()
	a.must("start", "one", s.home)
	a.attach("one")
	pid, _ := s.newPi("one", 0)
	before := read(t, filepath.Join(s.home, "logins"))
	a.prompt("one", "/reload")
	s.newPi("one", pid)
	if after := read(t, filepath.Join(s.home, "logins")); after != before {
		t.Errorf("the start of pi ran the login shell: %q, and before %q", after, before)
	}
	if exists(s.scriptOutput("one", "start")) {
		t.Error("there is an output of a script")
	}
}

func TestStartFails(t *testing.T) {
	s := newService(t)
	// A later line of a secret can have a = too, and the error must not show it.
	s.scriptNamed(s.home, "start", newToken+`
echo "$token" >"$XDG_RUNTIME_DIR/`+filepath.Base(s.home)+`"
if [ -e "$HOME/lines" ]; then printf 'TOKEN=a\n%s=\n' "$token" >"$HYPERSPANNER_ENV_FILE"; exit; fi
echo "TOKEN=$token" >"$HYPERSPANNER_ENV_FILE"
echo "vault: no login" >&2
exit 3`)
	known := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), filepath.Base(s.home))
	t.Cleanup(func() { os.Remove(known) })
	a := s.connect()
	a.must("start", "one", s.home)
	a.attach("one")
	shows := func(want ...string) {
		t.Helper()
		s.eventually(fmt.Sprintf("a notice with %q", want), func() bool {
			for _, r := range a.fromHost("one") {
				for _, list := range []any{r["items"], r["upsert"]} {
					list, _ := list.([]any)
					for _, it := range list {
						it := it.(map[string]any)
						text, _ := it["text"].(string)
						if it["kind"] == "notice" && containsAll(text, want) {
							return true
						}
					}
				}
			}
			return false
		})
	}
	shows("without the variables", "exit status 3", "vault: no login")
	pid, env := s.newPi("one", 0)
	if _, ok := env["TOKEN"]; ok {
		t.Error("pi has a variable of a script that has failed")
	}
	s.notOnDisk(strings.TrimSpace(read(t, known)))

	write(t, filepath.Join(s.home, "lines"), "")
	a.prompt("one", "/reload")
	shows("without the variables", "line 2 of HYPERSPANNER_ENV_FILE")
	if _, env := s.newPi("one", pid); env["TOKEN"] != "" {
		t.Error("pi has a variable of a script that has failed")
	}
	s.notOnDisk(strings.TrimSpace(read(t, known)))
}

func containsAll(text string, parts []string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}

func TestStartTakesTooLong(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	r := &Runner{Config: Config{StateDir: filepath.Join(home, "state")}, startTimeout: time.Second}
	programtest.BindUnits(r.scope("*"), r.slice())
	t.Cleanup(func() { exec.Command("systemctl", "--user", "stop", r.slice()).Run() })
	s := &service{t: t, Runner: Runner{Config: r.Config}, home: home}
	s.scriptNamed(home, "start", `echo TOKEN=x >"$HYPERSPANNER_ENV_FILE"; echo the end of the output; sleep 1000`)
	variables, err := r.startVariables(t.Context(), session{ID: "one", Folder: home})
	if err == nil || !containsAll(err.Error(), []string{"longer than 1s", "the end of the output"}) || variables != nil {
		t.Errorf("the variables are %v, and the error is %v", variables, err)
	}
	if s.active(startScope("one")) || exists(r.startFile("one")) {
		t.Error("the script goes on, or its file is still there")
	}
}

// The script runs while the runner is killed, while setup runs, and while the session is closed.
func TestStartIsCutOff(t *testing.T) {
	s := newService(t)
	repo := s.repo("projects/x")
	s.script(repo, `touch "$HOME/setup-runs"; until [ -e "$HOME/go" ]; do sleep 0.1; done`)
	s.scriptNamed(repo, "start", newToken+`
echo "TOKEN=$token" >"$HYPERSPANNER_ENV_FILE"
if [ -e "$HOME/slow" ]; then sleep 1000; fi`)
	a := s.connect()
	a.must("start", "one", repo)
	a.attach("one")
	pid, _ := s.newPi("one", 0)
	slow := filepath.Join(s.home, "slow")
	waits := func() (token string) {
		t.Helper()
		s.eventually("the script has written its variables", func() bool {
			b, _ := os.ReadFile(s.startFile("one"))
			_, token, _ = strings.Cut(strings.TrimSpace(string(b)), "TOKEN=")
			return token != ""
		})
		return token
	}

	setup := a.sendWorktree("one", repo, "b1", "")
	s.eventually("setup runs", func() bool { return exists(filepath.Join(s.home, "setup-runs")) })
	a.prompt("one", "/reload")
	pid, _ = s.newPi("one", pid)
	write(t, filepath.Join(s.home, "go"), "")
	if _, err := a.answer(setup); err != "" {
		t.Errorf("setup did not go on beside start: %s", err)
	}

	write(t, slow, "")
	a.prompt("one", "/reload")
	first := waits()
	s.kill("runner")
	s.notOnDisk(first)
	if err := os.Remove(slow); err != nil {
		t.Fatal(err)
	}
	s.start()
	_, env := s.newPi("one", pid)
	if token := env["TOKEN"]; token == "" || token == first {
		t.Errorf("TOKEN is %q, and was %q as the runner was killed", token, first)
	}
	s.notOnDisk(first)
	s.notOnDisk(env["TOKEN"])

	write(t, slow, "")
	a = s.connect()
	a.attach("one")
	a.prompt("one", "/reload")
	last := waits()
	a.must("close", "one")
	if s.active(startScope("one")) || exists(s.startFile("one")) {
		t.Error("after the close, the script goes on, or its file is still there")
	}
	if pid, _ := s.pi("one"); pid != 0 {
		t.Error("pi started after the close")
	}
	s.notOnDisk(last)
}
