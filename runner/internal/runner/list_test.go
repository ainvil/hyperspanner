package runner

import (
	"encoding/json"
	"math/rand/v2"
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
