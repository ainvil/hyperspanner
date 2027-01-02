package runner

import (
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// TestDueAtTheEdges has the times that a test with a real runner cannot hit to the second.
// The other rules have theirs in server/internal/server/updates_test.go.
func TestDueAtTheEdges(t *testing.T) {
	now := time.Date(2030, 1, 15, 12, 0, 0, 0, time.UTC)
	list := wire.MachineProjects{Main: "m", Projects: []wire.MachineProject{{Name: "a", ScriptFolder: wire.ScriptFolder{Folder: "f", Every: 7}}}}
	for _, test := range []struct {
		what      string
		kept      *keptSetup
		unfetched bool
		runs, due bool
	}{
		{"the first time", nil, false, true, true},
		{"a second before its time", &keptSetup{Folder: "f", Ran: now.Add(time.Second - 7*day)}, false, false, false},
		{"at its time", &keptSetup{Folder: "f", Ran: now.Add(-7 * day)}, false, true, true},
		{"less than a day after a failure", &keptSetup{Folder: "f", Ran: now.Add(-9 * day), Failed: &failedRun{Attempt: "f ", At: now.Add(time.Second - day)}}, false, false, false},
		{"a day after a failure", &keptSetup{Folder: "f", Ran: now.Add(-9 * day), Failed: &failedRun{Attempt: "f ", At: now.Add(-day)}}, false, true, true},
		{"after a run that was cut off", &keptSetup{Ran: now}, false, true, true},
		{"before the next try of a fetch", nil, true, false, false}, // and the machine can sleep
	} {
		s := &setup{r: &Runner{StateDir: t.TempDir()}, list: list, kept: map[string]*keptSetup{}, left: map[string]*wire.Left{}}
		if test.kept != nil {
			s.kept["projects/a"] = test.kept
		}
		if test.unfetched {
			s.unfetched, s.again = errNotHere, now.Add(time.Second)
		}
		next, due := s.next(now, func() bool { return false })
		if (next != nil) != test.runs || due != test.due {
			t.Errorf("%s: it runs %v, due %v", test.what, next != nil, due)
		}
	}
}
