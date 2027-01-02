package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// What happens on a person's machines, for the server parts of their plugins. The server tells the plugin host, which passes it on.
// Nobody keeps an event: one that comes while the plugin host is away is lost, and the plugins look for themselves afterwards.
// An event can have the title of a session, which is the person's text: no log here may have one.

const (
	sessionStarted   = "session_started"
	sessionFinished  = "session_finished" // a run has ended without an error
	sessionFailed    = "session_failed"   // a run has ended with one
	sessionAsks      = "session_asks"     // a run asks the person something
	sessionArchived  = "session_archived"
	machineCreated   = "machine_created" // also one that the person has added
	machineConnected = "machine_connected"
	machineSleeps    = "machine_sleeps"
	machineDeleted   = "machine_deleted" // also one that was only taken from the list
	eventsMissed     = "events_missed"   // something has happened, and nobody knows what
)

const (
	// maxRepeats is how many events of one kind a new list brings for one session, in case its counts are wrong.
	maxRepeats = 100
	// maxEvent leaves room for the rest of a record.
	maxEvent = 30 << 10
	// returnsWithin is how long after its start the server expects the runners that were connected to the last one.
	returnsWithin = 2 * time.Minute
)

// event has a machine, or a session and the ID of its machine.
type event struct {
	Type    string        `json:"type"`
	Machine *otherMachine `json:"machine,omitempty"`
	On      string        `json:"on,omitempty"`
	Session *eventSession `json:"session,omitempty"`
}

// eventSession is what a plugin gets of a session in a runner's list, and what the server needs to find out what is new.
// An archived one lacks some of it.
type eventSession struct {
	ID        string          `json:"id"`
	Folder    string          `json:"folder"`
	Project   string          `json:"project,omitempty"`
	Open      bool            `json:"open"`
	Running   bool            `json:"running"`
	Title     *string         `json:"title"`
	Phase     *string         `json:"phase"`
	Asks      bool            `json:"asks"`
	Created   json.RawMessage `json:"created,omitempty"`
	StartedBy json.RawMessage `json:"startedBy,omitempty"`
	Worktrees json.RawMessage `json:"worktrees,omitempty"`
	// Runs is nil if the session's chat host or its runner is too old.
	Runs *struct {
		Finished  int `json:"finished"`
		Failed    int `json:"failed"`
		Questions int `json:"questions"`
	} `json:"runs,omitempty"`
}

type eventLists struct{ Sessions, Archived []eventSession }

// byID returns the sessions of both lists by their IDs.
func (l eventLists) byID() map[string]eventSession {
	all := map[string]eventSession{}
	for _, s := range slices.Concat(l.Archived, l.Sessions) {
		all[s.ID] = s
	}
	return all
}

// sessionEvents finds out what has happened on a machine between its last list and the new one.
// Without a last list, nothing is new: a runner that comes from another server can bring old sessions.
func sessionEvents(machine string, before, after []byte) (events []event, err error) {
	if before == nil {
		return nil, nil
	}
	var old, now eventLists
	if err := errors.Join(json.Unmarshal(before, &old), json.Unmarshal(after, &now)); err != nil {
		return nil, err
	}
	known, open := old.byID(), map[string]bool{}
	for _, s := range old.Sessions {
		open[s.ID] = true
	}
	tell := func(kind string, s eventSession, times int) {
		for range min(times, maxRepeats) {
			events = append(events, event{Type: kind, On: machine, Session: &s})
		}
	}
	look := func(s eventSession) {
		last, ok := known[s.ID]
		if !ok {
			tell(sessionStarted, s, 1)
		}
		if s.Runs == nil || ok && last.Runs == nil {
			return // nobody knows what is new
		}
		runs := *s.Runs
		if ok {
			runs.Finished -= last.Runs.Finished
			runs.Failed -= last.Runs.Failed
			runs.Questions -= last.Runs.Questions
		}
		tell(sessionAsks, s, runs.Questions)
		tell(sessionFailed, s, runs.Failed)
		tell(sessionFinished, s, runs.Finished)
	}
	for _, s := range now.Sessions {
		look(s)
	}
	// The one whose archiving began last comes first. After one that was there already, an unknown one is not new:
	// a runner leaves out the oldest if the list gets too long, and they can come back.
	var archived []eventSession
	there := false
	for _, s := range now.Archived {
		if _, ok := known[s.ID]; open[s.ID] || !ok && !there {
			archived = append(archived, s)
		} else if ok {
			there = true
		}
	}
	for _, s := range slices.Backward(archived) {
		look(s)
		tell(sessionArchived, s, 1)
	}
	return events, nil
}

// tellEvents does not wait for the plugin host.
func (s *server) tellEvents(owner string, events ...event) {
	for _, e := range events {
		b, err := json.Marshal(e)
		if err == nil && len(b) > maxEvent && e.Session != nil {
			short := *e.Session
			short.Title = nil
			e.Session = &short
			b, err = json.Marshal(e)
		}
		if err == nil && len(b) > maxEvent {
			err = errors.New("it is too long")
		}
		if err == nil {
			b, err = wire.JSONWith(map[string]string{"t": "event"}, "event", b)
		}
		if err != nil {
			slog.Error("could not tell the plugin host of an event", "type", e.Type, "person", owner, "error", err)
			continue
		}
		s.updates.queue(pluginHost{owner}.key(), b)
	}
}

// tellSessionEvents is for after a machine's list was replaced.
func (s *server) tellSessionEvents(m Machine, before, after []byte) {
	if s.hosts.get(m.owner) == nil {
		return
	}
	events, err := sessionEvents(m.ID, before, after)
	if err != nil {
		slog.Error("could not find out what is new in a list", "machine", m.ID, "error", err)
		events = []event{{Type: eventsMissed}}
	}
	s.tellEvents(m.owner, events...)
}

func (s *server) tellMachineEvent(kind string, m Machine) {
	o := s.otherMachine(m)
	o.Connected = o.Connected && kind != machineDeleted
	o.Asleep = o.Asleep && kind != machineDeleted
	s.tellEvents(m.owner, event{Type: kind, Machine: &o})
}

// noteConnected writes down that a runner has connected, and tells the plugins. It does not if the last server had the connection, and the runner only comes back to this one.
func (s *server) noteConnected(m Machine) {
	s.noting.Lock()
	defer s.noting.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	was, err := s.store.setConnected(ctx, m.ID, true)
	if err != nil {
		slog.Error("could not note that a machine is connected", "machine", m.ID, "error", err)
		return
	}
	if !was || time.Since(s.started) > returnsWithin {
		s.tellMachineEvent(machineConnected, m)
	}
}

// noteLost is for after the end of c. If the server itself has ended it to stop, the machine counts as connected.
func (s *server) noteLost(m Machine, c *runnerLink) {
	if context.Cause(c.ctx) == closeStop {
		return
	}
	s.noting.Lock()
	defer s.noting.Unlock()
	if s.runners.get(m.ID) != nil {
		return // another connection has taken its place
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.store.setConnected(ctx, m.ID, false); err != nil {
		slog.Error("could not note that a machine is not connected", "machine", m.ID, "error", err)
	}
}

// setConnected returns what it was before.
func (s *store) setConnected(ctx context.Context, id string, connected bool) (was bool, err error) {
	err = s.db.QueryRow(ctx, `
		UPDATE machines SET connected = $2 FROM (SELECT id, connected FROM machines WHERE id = $1 FOR UPDATE) AS last
		WHERE machines.id = last.id RETURNING last.connected`, id, connected).Scan(&was)
	return was, err
}
