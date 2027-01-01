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
	r.refresh()                                // nothing did if neither a client nor the server was connected
	sent, wait, problem := 0, listInterval, "" // the first list has the version 1
	for {
		r.mu.Lock()
		version, entries := r.version, r.entries
		r.mu.Unlock()
		if version != sent {
			// The archived sessions change only together with the others.
			err := putList(ctx, s, listBody(entries, r.archivedSessions(), wire.MaxListBytes))
			switch {
			case ctx.Err() != nil:
				return
			case err == nil:
				sent, wait, problem = version, listInterval, ""
				r.setListSent(version)
			default:
				wait = min(2*wait, retryMost)
				if text := err.Error(); text != problem {
					log.Printf("could not send the list of sessions to the server, and tries again: %s", text)
					problem = text
				}
			}
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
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

func putList(ctx context.Context, s savedServer, body []byte) error {
	// Longer than the server takes for it, so that this request never ends after the next one.
	ctx, cancel := context.WithTimeout(ctx, wire.UploadTimeout+30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPut, "/api/runner/sessions", "application/json", body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return wire.ReadRefusal(res)
	}
	return nil
}
