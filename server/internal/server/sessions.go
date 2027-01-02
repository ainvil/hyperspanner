package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The server keeps the last list of each machine's sessions, so that an app can show it while the machine is not connected.
// Titles are the person's text: no log and no error here may have one.

// sessionsKey is the key in changes of the lists of sessions of a person's machines.
func sessionsKey(owner string) string { return owner + " sessions" }

// saveSessions replaces the list of a machine with the one that its runner sends.
func (s *server) saveSessions(w http.ResponseWriter, r *http.Request, m Machine) {
	// The server has a shorter limit for other requests.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(wire.UploadTimeout)); err != nil {
		fail(w, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wire.MaxListBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		err = refusedRequest
	}
	if err != nil {
		fail(w, err)
		return
	}
	// The apps read what is in the two lists. A newer runner can send more about a session.
	var q struct {
		Sessions []json.RawMessage `json:"sessions"`
		Archived []json.RawMessage `json:"archived"`
	}
	if !utf8.Valid(body) || json.Unmarshal(body, &q) != nil || q.Sessions == nil || q.Archived == nil {
		fail(w, refusedRequest)
		return
	}
	// This ends if the runner goes away, so that it does not replace a newer list. The runner then sends the list again.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	backend := ""
	if s.backend != nil {
		backend = s.backend.name
	}
	waiting, before, err := s.store.saveSessions(ctx, m.ID, secretOf(r), body, backend)
	if err != nil {
		fail(w, err)
		return
	}
	s.tellSessionEvents(m, before, body)
	// Also if the request ends or the server stops: one that is about to go to sleep must not.
	waking, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, id := range waiting {
		if _, err := s.backend.wake(waking, m.owner, id); err != nil && !errors.Is(err, refusedNoMachine) {
			slog.Error("could not wake a machine for a report", "machine", id, "error", err)
		}
	}
	s.changes.tell(sessionsKey(m.owner))
	w.WriteHeader(http.StatusNoContent)
}

// machineSessions gives an app the last list of one of its person's machines.
func (s *server) machineSessions(w http.ResponseWriter, r *http.Request, app App) {
	list, err := s.store.sessions(r.Context(), app.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(list)
}

// runnerSessions gives the machine part of a plugin the sessions of its own machine, and those of the others if the person lets the machine reach them.
func (s *server) runnerSessions(w http.ResponseWriter, r *http.Request, m Machine) {
	machine := r.URL.Query().Get("machine")
	if !m.ReachesOthers {
		if machine != "" && machine != m.ID {
			fail(w, refusedNoPermission)
			return
		}
		machine = m.ID
	}
	s.openSessions(w, r, m.owner, machine)
}

// pluginHostSessions gives the server parts of plugins the sessions of all machines.
func (s *server) pluginHostSessions(w http.ResponseWriter, r *http.Request, h pluginHost) {
	s.openSessions(w, r, h.owner, r.URL.Query().Get("machine"))
}

// openSessions answers with the last lists of a person's machines, or of one of them, without what is archived.
// It asks no machine, so none wakes up.
func (s *server) openSessions(w http.ResponseWriter, r *http.Request, owner, machine string) {
	if machine != "" {
		if _, err := s.store.machine(r.Context(), owner, machine); err != nil {
			fail(w, err)
			return
		}
	}
	lists, err := s.store.openSessions(r.Context(), owner, machine)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machines": lists})
}

// tellSessions tells the app which machines have a list, and later which of the lists are new, until the link ends.
func (s *server) tellSessions(l *link, owner string) {
	told := map[string]int64{}
	s.afterChanges(l, sessionsKey(owner), func() error {
		ctx, cancel := context.WithTimeout(l.ctx, 5*time.Second)
		defer cancel()
		versions, err := s.store.sessionsVersions(ctx, owner)
		if err != nil {
			if l.ctx.Err() == nil {
				slog.Error("could not read which lists of sessions are new", "error", err)
			}
			return err
		}
		for _, v := range versions {
			if told[v.Machine] == v.Version {
				continue
			}
			if err := l.conn.WriteRecord(map[string]any{"t": "sessions_changed", "machine": v.Machine}); err != nil {
				return err
			}
			told[v.Machine] = v.Version
		}
		return nil
	})
}
