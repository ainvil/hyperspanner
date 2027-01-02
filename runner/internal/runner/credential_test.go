package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCredential has what git asks. The tests of the server use the command with the real git.
func TestCredential(t *testing.T) {
	dir := t.TempDir()
	save := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "server.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(action, asked string) (string, error) {
		var out strings.Builder
		err := Credential(dir, action, strings.NewReader(asked), &out)
		return out.String(), err
	}
	const ours = "protocol=https\nhost=hyperspanner.example:8443\n\n"
	if _, err := ask("get", ours); err == nil || !strings.Contains(err.Error(), "has not joined") {
		t.Errorf("without a server: %v", err)
	}
	save(`{"address":"https://hyperspanner.example:8443","key":"the-key"}`)
	for _, c := range []struct{ action, asked, want string }{
		{"get", ours, "username=hyperspanner\npassword=the-key\n"},
		{"get", "protocol=https\nhost=hyperspanner.example:8443\nusername=ada\npath=repo.git\nwwwauth[]=Basic realm=\"x\"\n", "username=hyperspanner\npassword=the-key\n"},
		{"get", "protocol=http\nhost=hyperspanner.example:8443\n\n", ""},
		{"get", "protocol=https\nhost=hyperspanner.example\n\n", ""},
		{"get", "protocol=https\nhost=github.com\n\n", ""},
		{"get", "", ""},
		{"store", ours, ""},
		{"erase", ours, ""},
	} {
		if got, err := ask(c.action, c.asked); err != nil || got != c.want {
			t.Errorf("%s %q: %q, %v", c.action, c.asked, got, err)
		}
	}
	save(`{"address":"https://hyperspanner.example:8443","key":"the-key`)
	if out, err := ask("get", ours); err == nil || strings.Contains(out+err.Error(), "the-key") {
		t.Errorf("a damaged file: %q, %v", out, err)
	}
}
