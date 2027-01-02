package runner

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestCloneCommand has a shell read the command, and then another one the helper in it, as git does.
func TestCloneCommand(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	words := func(script string) []string {
		t.Helper()
		out, err := exec.Command("sh", "-c", `show() { printf '%s\n' "$@"; }; show `+script).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	}
	for _, dir := range []string{"/home/ada/.local/state/hyperspanner", "/home/ada/it's a \"dir\"; $HOME `x` *"} {
		command, err := cloneCommand("https://hyperspanner.example.com", dir)
		if err != nil {
			t.Fatal(err)
		}
		got := words(command)
		if len(got) != 7 || strings.Join(got[:4], " ") != "git clone --config credential.helper=" || got[6] != "https://hyperspanner.example.com/repo.git" {
			t.Fatalf("%s has the words %q", command, got)
		}
		helper, ok := strings.CutPrefix(got[5], "credential.helper=!")
		if in := words(helper); !ok || strings.Join(in, "\n") != strings.Join([]string{program, "credential", "--state-dir", dir}, "\n") {
			t.Errorf("the helper of %s has the words %q", command, in)
		}
	}
}
