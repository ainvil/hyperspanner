package runner

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The server keeps a copy of the list of sessions, for the time in which this machine is not connected.

// listInterval is the least time between two requests with the list, so that changes that follow each other quickly go in one.
const listInterval = time.Second

// keepListOnServer sends the list to the server now and after each change, until ctx ends.
func (r *Runner) keepListOnServer(ctx context.Context, s savedServer) {
	r.setListSent(0)
	r.refresh() // nothing did if neither a client nor the server was connected
	keepSending(ctx, "the list of sessions", func(sent int) (int, error) {
		version, entries, archived := r.lists()
		if version == sent {
			return sent, nil
		}
		err := putBody(ctx, s, "/api/runner/sessions", listBody(entries, r.archivedEntries(archived), wire.MaxListBytes))
		if err == nil {
			r.setListSent(version)
		}
		return version, err
	})
}

// lists returns each session in one of the two, also while it is being archived or restored. The version changes with both.
func (r *Runner) lists() (version int, entries []entry, archived []session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.archived {
		if _, ok := r.sessions[s.ID]; ok { // nobody has deleted it since
			archived = append(archived, s)
		}
	}
	return r.version, r.entries, archived
}

func (r *Runner) setListSent(version int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listSent = version
}

// listBody leaves out the sessions that were archived first if the list has more than limit bytes.
func listBody(entries []entry, archived []archivedEntry, limit int) []byte {
	for {
		body, err := json.Marshal(map[string]any{"sessions": entries, "archived": archived})
		if err != nil {
			panic(err) // the types have nothing that JSON lacks
		}
		if len(body) <= limit || len(archived) == 0 {
			return body
		}
		archived = archived[:len(archived)/2]
	}
}

// keepSending calls send now and after each change, until ctx ends.
// The function send gets the version that the server has, which is 0 at first. It sends a newer one if there is one, and returns its version.
func keepSending(ctx context.Context, what string, send func(sent int) (version int, err error)) {
	sent, wait, problem := 0, listInterval, ""
	for {
		version, err := send(sent)
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			sent, wait, problem = version, listInterval, ""
		default:
			wait = min(2*wait, retryMost)
			if text := err.Error(); text != problem {
				log.Printf("could not send %s to the server, and tries again: %s", what, text)
				problem = text
			}
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

func putBody(ctx context.Context, s savedServer, path string, body []byte) error {
	// Longer than the server takes for it, so that this request never ends after the next one.
	ctx, cancel := context.WithTimeout(ctx, wire.UploadTimeout+30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPut, path, "application/json", body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return wire.ReadRefusal(res)
	}
	return nil
}
