package runner

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestListLeavesOutTheOldestArchived(t *testing.T) {
	for range 100 {
		entries := make([]entry, rand.IntN(5))
		archived := make([]archivedEntry, rand.IntN(200))
		for i := range archived {
			archived[i].ID = strconv.Itoa(i) // the newest first
		}
		limit := rand.IntN(40000)
		body := listBody(entries, archived, limit)
		var got struct {
			Sessions []entry
			Archived []archivedEntry
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Sessions) != len(entries) || got.Archived == nil || len(body) > limit && len(got.Archived) > 0 {
			t.Fatalf("with the limit %d, %d and %d sessions became %d and %d in %d bytes", limit, len(entries), len(archived), len(got.Sessions), len(got.Archived), len(body))
		}
		for i, e := range got.Archived {
			if e.ID != strconv.Itoa(i) {
				t.Fatalf("the list has %s in place %d", e.ID, i)
			}
		}
		if whole := listBody(entries, archived, 1<<30); len(whole) <= limit && len(got.Archived) != len(archived) {
			t.Fatalf("%d of %d archived sessions are missing, though the limit %d has room", len(archived)-len(got.Archived), len(archived), limit)
		}
	}
}

// The server takes a session that moves from one list to the other for an archived one, so it must never be in both or in neither.
func TestListsHaveEachSessionOnce(t *testing.T) {
	r := &Runner{StateDir: t.TempDir(), sessions: map[string]session{}}
	if err := os.MkdirAll(filepath.Dir(r.sessionPath("x")), 0o700); err != nil {
		t.Fatal(err)
	}
	const count = 5
	for i := range count {
		if err := r.put(session{ID: strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error)
	go func() {
		for range 300 {
			s := session{ID: strconv.Itoa(rand.IntN(count))}
			if rand.IntN(2) == 0 {
				s.Archive = &archive{Step: stepArchived}
			}
			if err := r.put(s); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		_, entries, archived := r.lists()
		seen := map[string]int{}
		for _, e := range entries {
			seen[e.ID]++
		}
		for _, s := range archived {
			seen[s.ID]++
		}
		for i := range count {
			if n := seen[strconv.Itoa(i)]; n != 1 {
				t.Fatalf("the session %d is %d times in the lists", i, n)
			}
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
	}
}
