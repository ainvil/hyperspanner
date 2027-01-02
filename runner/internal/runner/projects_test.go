package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// A server that does not answer must not cost the clone of the person's repo: a script can have left something there.
func TestFetchKeepsClone(t *testing.T) {
	r := &Runner{StateDir: t.TempDir()}
	left := filepath.Join(r.repoDir(), "left")
	if err := os.MkdirAll(r.repoDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &setup{r: r, server: savedServer{Address: "http://127.0.0.1:1"}, list: wire.MachineProjects{Main: "0123456789012345678901234567890123456789"}}
	s.state.Projects = map[string]wire.Setup{}
	if _, err := s.fetch(t.Context()); err == nil {
		t.Error("the fetch worked without a server")
	}
	if _, err := os.Stat(left); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(r.repoDir() + newClone); err == nil {
		t.Error("the new clone is still there")
	}
}
