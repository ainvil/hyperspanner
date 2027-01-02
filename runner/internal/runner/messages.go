package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// hostProtocol is the version of the chat host's protocol that the runner speaks (host/docs/protocol.md).
const hostProtocol = 2

// ref names a session, or a plugin by its ID. The machine is empty for the runner's own, and for a plugin, which has no session either.
type ref struct {
	Machine string `json:"machine"`
	Session string `json:"session"`
	Plugin  string `json:"plugin,omitempty"`
}

// message is what became of a message (host/docs/protocol.md, "What became of a message").
type message struct {
	Questions []string `json:"questions,omitempty"`
	End       string   `json:"end,omitempty"` // done, failed, stopped or lost
	known     bool     // the host has written it down
	taken     bool     // pi has it
	kept      bool     // the chat's next host sends it, if this one ends before pi has it
}

// finish ends a message as the chat's next host would, for a host that does not run any more.
func (m message) finish() message {
	if m.End == "" {
		m.End = "lost"
		if m.taken {
			m.End = "failed"
		}
	}
	return m
}

// messagesFile is a host's file as the runner read it last.
// A host only adds to its file, so one of the same size and time has not changed.
type messagesFile struct {
	size     int64
	modified time.Time
	messages map[string]message
}

// readMessages returns what became of each message that the session's hosts got. The caller must not change it.
func (r *Runner) readMessages(id string) (map[string]message, error) {
	path := filepath.Join(r.StateDir, "messages", id+".jsonl")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if f, ok := r.messages.Load(id); ok {
		if f := f.(messagesFile); f.size == info.Size() && f.modified.Equal(info.ModTime()) {
			return f.messages, nil
		}
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	messages := map[string]message{}
	for line := range strings.Lines(string(b)) {
		var l struct {
			ID       string  `json:"id"`
			Open     bool    `json:"open"`
			Kept     bool    `json:"kept"`
			Taken    bool    `json:"taken"`
			Question *string `json:"question"`
			End      string  `json:"end"`
		}
		if json.Unmarshal([]byte(line), &l) != nil || l.ID == "" {
			continue // empty, or cut off
		}
		m := messages[l.ID]
		m.known = m.known || l.Open
		m.taken = m.taken || l.Taken
		m.kept = m.kept || l.Kept
		if l.Question != nil {
			m.Questions = append(m.Questions, *l.Question)
		}
		if m.End == "" {
			m.End = l.End
		}
		messages[l.ID] = m
	}
	// If the file has grown since the Stat, its size differs the next time.
	r.messages.Store(id, messagesFile{info.Size(), info.ModTime(), messages})
	return messages, nil
}

// What the answer to await_message calls the session of the message.
const (
	stateOpen    = "open"
	stateClosed  = "closed"
	stateRemoved = "removed"
)

// stateArchived is only for the text of a report. For await_message, such a session is removed.
const stateArchived = "archived"

// cutOff says whether a message that has no end yet has ended with its host.
// If the host has left a question open, the run goes on with the person's answer.
// A message that the host kept goes on with the next host, unless the session is closed.
func (m message) cutOff(runs, asks, open bool) bool {
	return !runs && !(m.taken && asks) && !(m.waits() && open)
}

// waits says whether the message still waits in the queue of its chat, also if no host runs.
func (m message) waits() bool { return m.kept && !m.taken && m.End == "" }

// startHostsOfQueues starts a host for each open session that has none, but has messages of other sessions or plugins in
// its queue. Nobody may look at such a session, and its next host sends them.
func (r *Runner) startHostsOfQueues() {
	type attempt struct {
		pause     time.Duration
		notBefore time.Time
	}
	attempts := map[string]attempt{}
	for range time.Tick(watchInterval) {
		r.mu.Lock()
		sessions := slices.Collect(maps.Values(r.sessions))
		r.mu.Unlock()
		for _, s := range sessions {
			if _, running := r.readHost(s.ID); running {
				continue
			}
			messages, err := r.readMessages(s.ID)
			if err != nil || !s.Open || !slices.ContainsFunc(slices.Collect(maps.Values(messages)), message.waits) {
				delete(attempts, s.ID)
				continue
			}
			last := attempts[s.ID]
			if time.Now().Before(last.notBefore) {
				continue
			}
			if err := r.startMissingHost(s.ID); err != nil && !errors.Is(err, errClosed) && !errors.Is(err, errAsleep) && !errors.Is(err, errDeleting) {
				log.Printf("could not start the chat host of %q for the messages in its queue: %v", s.ID, err)
			}
			// Also after a start that worked, since the host can end again before it has sent them.
			pause := min(max(2*last.pause, minReportPause), maxReportPause)
			attempts[s.ID] = attempt{pause, time.Now().Add(pause)}
		}
		maps.DeleteFunc(attempts, func(id string, _ attempt) bool { _, ok := r.get(id); return !ok })
	}
}

// whatBecame returns what became of a message so far, and the state of its session.
// A message has also ended if its host is gone: the host that was killed could not write that down, and the next one
// may start much later or never. A message in the queue that the next host sends has not ended.
// But if the run left a question open, the message ends only with the run that the person's answer starts.
func (r *Runner) whatBecame(session, id string) (message, string, error) {
	// A host that runs at neither time cannot have added anything to the file in between.
	_, before := r.readHost(session)
	messages, err := r.readMessages(session)
	h, after := r.readHost(session)
	r.mu.Lock()
	s, listed := r.sessions[session]
	removed, gone := r.removed[session]
	leaving := r.leaving[session]
	r.mu.Unlock()
	if gone || !listed || s.archived() { // the file may have been deleted before it was read
		return removed.messages[id], stateRemoved, nil // empty if the runner does not know it any more
	}
	if err != nil {
		return message{}, "", err
	}
	m := messages[id]
	if m.cutOff(before || after, len(h.Questions) > 0, s.Open) && (m.known || !s.Open) {
		m = m.finish()
	}
	if leaving != "" {
		return m, leaving, nil
	}
	if s.Open {
		return m, stateOpen, nil
	}
	return m, stateClosed, nil
}

// becameHere is whatBecame for stoppedBy.
func (r *Runner) becameHere(w wait) (message, error) {
	m, _, err := r.whatBecame(w.Session, w.Message)
	return m, err
}

// arriveTimeout is how long await_message waits for a message that an open session has not got. Its sender has given up by then.
const arriveTimeout = 30 * time.Second

// awaitMessage answers once the message has ended, or its run has asked more questions than the client has seen.
// With `now`, it answers at once.
func (c *client) awaitMessage(q request) (any, error) {
	if !validID.MatchString(q.Session) || q.Message == "" || q.Questions < 0 {
		return nil, errors.New("await_message needs a session, a message and how many of its questions were seen")
	}
	for since := time.Now(); ; {
		s, listed := c.r.get(q.Session) // one that is being removed still is, and its host can yet write down the end
		listed = listed && !s.archived()
		m, state, err := c.r.whatBecame(q.Session, q.Message)
		if err != nil {
			return nil, err
		}
		if !m.known && state == stateOpen && time.Since(since) > arriveTimeout {
			m.End = "lost"
		}
		if q.Now || m.End != "" || !listed || len(m.Questions) > q.Questions {
			unseen := append([]string{}, m.Questions[min(q.Questions, len(m.Questions)):]...)
			o := outcome{Questions: unseen, Session: state, Title: c.r.title(q.Session), Known: m.known}
			if m.End != "" {
				o.End = &m.End
			}
			return o, nil
		}
		select {
		case <-c.gone:
			return nil, errors.New("the connection ended before the message did")
		case <-time.After(watchInterval):
		}
	}
}

// refusal is an error that the host answered. After any other error, the host may have the request or not.
type refusal string

func (e refusal) Error() string { return string(e) }

// askHost sends a request to a host on a connection of its own, and returns the answer's data.
// It calls ready once the host listens to it, and sends nothing if that fails.
func askHost(h hostFile, req map[string]any, ready func() error) (json.RawMessage, error) {
	conn, err := net.Dial("unix", h.Socket)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	write := func(rec map[string]any) error {
		b, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		conn.SetWriteDeadline(time.Now().Add(hostWriteTimeout))
		_, err = conn.Write(append(b, '\n'))
		return err
	}
	in := bufio.NewReader(conn)
	type reply struct {
		T      string          `json:"t"`
		ID     string          `json:"id"`
		OK     bool            `json:"ok"`
		Data   json.RawMessage `json:"data"`
		Error  string          `json:"error"`
		Reason string          `json:"reason"`
	}
	// The host also sends what happens in the chat.
	next := func(kind string) (reply, error) {
		for {
			line, err := in.ReadBytes('\n')
			if err != nil {
				return reply{}, fmt.Errorf("the connection to the chat host ended: %w", err)
			}
			var rep reply
			if json.Unmarshal(line, &rep) != nil {
				continue // a snapshot, say, whose fields have other types
			}
			if rep.T == "refused" {
				return reply{}, refusal(rep.Reason)
			}
			if rep.T == kind {
				return rep, nil
			}
		}
	}

	if err := write(map[string]any{"t": "hello", "v": hostProtocol}); err != nil {
		return nil, err
	}
	conn.SetReadDeadline(time.Now().Add(hostWriteTimeout))
	if _, err := next("welcome"); err != nil {
		return nil, err
	}
	conn.SetReadDeadline(time.Time{}) // the host answers a message once pi has it, however long that takes
	if ready != nil {
		if err := ready(); err != nil {
			return nil, err
		}
	}
	req["t"], req["id"] = "req", "1"
	if err := write(req); err != nil {
		return nil, err
	}
	rep, err := next("res")
	if err != nil {
		return nil, err
	}
	if !rep.OK {
		return nil, refusal(rep.Error)
	}
	return rep.Data, nil
}
