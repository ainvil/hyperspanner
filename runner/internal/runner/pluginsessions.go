package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// What the programs of plugins do with sessions and machines: first how a program asks, and then what a runner does for it.
// The server lists the sessions and the machines. For all else, there is a connection to the runner of the session's machine.

// aboutSessions are the operations of a program that sessionsFrom does (program/records.ts).
var aboutSessions = []string{"machines", "sessions", "start_session", "read_session", "send_message", "stop_run", "archive_session"}

func isAboutSessions(op string) bool { return slices.Contains(aboutSessions, op) }

// sessionsFrom does it for a program of a plugin host or of a runner.
type sessionsFrom struct {
	server savedServer
	below  string // how the addresses for its key begin
	// These two are for a machine part, which reaches the sessions beside it without the server.
	self   string
	runner *Runner
}

// Outside of a runner, the ID of a session names its machine too, as in the app.
func sessionID(machine, session string) string { return machine + "/" + session }

// pluginSession is a session as a program gets it, with the names that the app has for the same.
type pluginSession struct {
	ID              string    `json:"id"`
	Machine         string    `json:"machine"`
	Folder          string    `json:"folder"`
	Project         string    `json:"project,omitempty"`
	Open            bool      `json:"open"`
	Running         bool      `json:"running"`
	Title           *string   `json:"title"`
	Phase           *string   `json:"phase"`
	Asks            bool      `json:"asks"`
	Created         time.Time `json:"created"`
	StartedBy       *string   `json:"startedBy"`
	StartedByPlugin *string   `json:"startedByPlugin"`
	// These two are nil if the runner or the chat host of the session is too old to send them.
	Runs      *runCounts       `json:"runs"`
	Worktrees []listedWorktree `json:"worktrees"`
}

// pluginMachine is a machine as a program gets it.
type pluginMachine struct {
	named
	Connected bool `json:"connected"`
	Asleep    bool `json:"asleep"`
	Self      bool `json:"self"` // the program runs on it, which one of a plugin host never does
}

func (e entry) forPlugin(machine string) pluginSession {
	s := pluginSession{ID: sessionID(machine, e.ID), Machine: machine, Folder: e.Folder, Project: e.Project, Open: e.Open, Running: e.Running, Title: e.Title, Phase: e.Phase, Asks: e.Asks, Created: e.Created, Runs: e.Runs, Worktrees: e.Worktrees}
	if by := e.StartedBy; by != nil && by.Plugin != "" {
		s.StartedByPlugin = &by.Plugin
	} else if by != nil {
		s.StartedBy = new(by.in(machine))
	}
	return s
}

// sendEvent passes an event of the server on to all programs that run now.
func (h *pluginHost) sendEvent(event json.RawMessage) {
	var q struct {
		Type    string         `json:"type"`
		On      string         `json:"on"` // the machine of the session
		Session *entry         `json:"session"`
		Machine *pluginMachine `json:"machine"`
	}
	if err := json.Unmarshal(event, &q); err != nil {
		log.Printf("could not read an event: %v", err)
		return
	}
	said := map[string]any{"type": q.Type}
	if q.Session != nil {
		said["session"] = q.Session.forPlugin(q.On)
	}
	if q.Machine != nil {
		said["machine"] = q.Machine
	}
	event, err := json.Marshal(said)
	if err != nil {
		panic(err) // the types have nothing that JSON lacks
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.programs {
		if run, _ := p.running(); run != nil {
			run.event(event)
		}
	}
}

// in returns the ID of a session that a runner of this machine names.
func (r ref) in(machine string) string {
	if r.Machine != "" {
		machine = r.Machine
	}
	return sessionID(machine, r.Session)
}

func (f sessionsFrom) ask(ctx context.Context, plugin string, q programRecord) (json.RawMessage, error) {
	var in struct {
		Machine, Session, Folder, Message, Title, Model, Before string
		AfterRun, Wake                                          bool
	}
	if len(q.Value) > 0 {
		if err := json.Unmarshal(q.Value, &in); err != nil {
			return nil, fmt.Errorf("the request is damaged: %w", err)
		}
	}
	switch q.Op {
	case "machines":
		return f.machines(ctx)
	case "sessions":
		return f.sessions(ctx, in.Machine)
	}
	machine, session, wake := in.Machine, rand.Text(), true
	if q.Op != "start_session" {
		if machine, session, _ = strings.Cut(in.Session, "/"); machine == "" || !validID.MatchString(session) {
			return nil, fmt.Errorf("%q is not the ID of a session", in.Session)
		}
	}
	req := map[string]any{"op": q.Op, "session": session, "by": ref{Plugin: plugin}}
	switch q.Op {
	case "start_session":
		req["folder"], req["text"], req["title"], req["model"] = in.Folder, in.Message, in.Title, in.Model
	case "send_message":
		req["message"], req["text"] = rand.Text(), in.Message
		if in.AfterRun {
			req["mode"] = "followUp"
		}
	case "read_session":
		req["before"], wake = in.Before, in.Wake
	case "archive_session":
		req["op"] = "archive"
	}
	data, err := f.askRunner(ctx, machine, wake, req)
	if err != nil {
		return nil, err
	}
	switch q.Op {
	case "start_session":
		return json.Marshal(sessionID(machine, session))
	case "read_session":
		var c conversation
		if err := json.Unmarshal(data, &c); err != nil {
			return nil, err
		}
		for i, it := range c.Items {
			if it.FromSession != nil {
				c.Items[i].FromSessionID, c.Items[i].FromSession = it.FromSession.in(machine), nil
			}
		}
		return json.Marshal(c)
	case "archive_session":
		var done struct{ Warnings json.RawMessage }
		err := json.Unmarshal(data, &done)
		return done.Warnings, err
	}
	return nil, nil
}

func (f sessionsFrom) machines(ctx context.Context) (json.RawMessage, error) {
	b, err := fetch(ctx, f.server, http.MethodGet, f.below+"/machines", nil)
	if err != nil {
		return nil, err
	}
	var list struct{ Machines []pluginMachine }
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	for i := range list.Machines {
		list.Machines[i].Self = list.Machines[i].ID == f.self
	}
	return json.Marshal(list.Machines)
}

// sessions lists those of one machine, or of all that the program may reach.
func (f sessionsFrom) sessions(ctx context.Context, machine string) (json.RawMessage, error) {
	path := f.below + "/sessions"
	if machine != "" {
		path += "?machine=" + url.QueryEscape(machine)
	}
	b, err := fetch(ctx, f.server, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Machines []struct {
			ID       string
			Sessions []entry
		}
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	all := []pluginSession{}
	for _, m := range list.Machines {
		for _, e := range m.Sessions {
			all = append(all, e.forPlugin(m.ID))
		}
	}
	return json.Marshal(all)
}

// askRunner asks the runner of a machine, on a connection of its own.
// A machine that goes to sleep ends its connections. The IDs in the request let a repeat neither start a second session nor send a message twice.
func (f sessionsFrom) askRunner(ctx context.Context, machine string, wake bool, req map[string]any) (data json.RawMessage, err error) {
	for try := 1; ; try++ {
		var c *toolConn
		if c, err = f.reach(ctx, machine, wake); err == nil {
			data, err = c.ask(req)
			c.close()
		}
		if !errors.Is(err, errLost) || ctx.Err() != nil {
			return data, err
		}
		if try == sendTries {
			return nil, errors.New("the connection to the machine ended before its answer, so this may be done or not")
		}
	}
}

// reach connects to the runner of a machine.
func (f sessionsFrom) reach(ctx context.Context, machine string, wake bool) (*toolConn, error) {
	if machine == "" {
		return nil, errors.New("the ID of the machine is missing")
	}
	if f.runner != nil && machine == f.self {
		return f.runner.reachSelf(ctx)
	}
	conn, err := dialOther(ctx, f.server, f.below, machine, wake)
	if err != nil {
		return nil, err
	}
	return greeted(ctx, conn)
}

// What a runner does.

// forPlugins is all that the plugin host can ask for. It cannot attach to a session: there, a message could pass for one of the person.
var forPlugins = []string{"start_session", "read_session", "send_message", "stop_run", "archive"}

var (
	errNoPlugin    = errors.New("`by` does not have the ID of a plugin")
	errOnlyPlugins = errors.New("a plugin cannot do this, or `by` does not name it")
)

const (
	// maxPluginActs is how often a plugin can start a session or send a message on this machine within pluginActsTime.
	// The limit of open sessions does not stop one that archives what it has started, nor the host's limit of runs one that writes to an agent that works.
	maxPluginActs  = 100
	pluginActsTime = time.Hour
)

// pluginActs has the times at which each plugin has done so, the oldest first.
type pluginActs struct {
	mu   sync.Mutex
	when map[string][]time.Time
}

// countPlugin refuses what a plugin has done too often, and lets through all that others ask for.
func (r *Runner) countPlugin(by *ref) error {
	if by == nil || by.Plugin == "" {
		return nil
	}
	a := &r.acts
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	when := slices.DeleteFunc(a.when[by.Plugin], func(at time.Time) bool { return now.Sub(at) >= pluginActsTime })
	if len(when) >= maxPluginActs {
		return fmt.Errorf("this plugin has started sessions and sent messages %d times within an hour on this machine, which is the limit", len(when))
	}
	if a.when == nil {
		a.when = map[string][]time.Time{}
	}
	a.when[by.Plugin] = append(when, now)
	return nil
}

// countMessage is countPlugin for a message. A repeat does not count again, and the sender learns that the message has arrived.
func (r *Runner) countMessage(q request) error {
	if q.By == nil || q.By.Plugin == "" {
		return nil
	}
	if m, _, err := r.whatBecame(q.Session, q.Message); err == nil && m.known {
		return nil
	}
	return r.countPlugin(q.By)
}

// reachSelf connects to this runner, as a program on this machine does.
func (r *Runner) reachSelf(ctx context.Context) (*toolConn, error) {
	conn, err := net.Dial("unix", socketPath(r.StateDir))
	if err != nil {
		return nil, err
	}
	return greeted(ctx, conn)
}

// startSession starts a session for a plugin and sends its first message, which has the ID of the session.
// If the agent does not get the message, the session goes again. A repeat does nothing twice.
func (r *Runner) startSession(q request) error {
	if q.By == nil || q.By.Plugin == "" {
		return errNoPlugin
	}
	if !validID.MatchString(q.Session) {
		return errBadID
	}
	if strings.TrimSpace(q.Text) == "" {
		return errors.New("the new session needs a message")
	}
	arrived := func() bool {
		m, _, err := r.whatBecame(q.Session, q.Session)
		return err == nil && m.known
	}
	if s, ok := r.get(q.Session); ok {
		if s.StartedBy == nil || *s.StartedBy != *q.By {
			return errors.New("there is a session with this ID already")
		}
		if arrived() {
			return nil
		}
	}
	if err := r.countPlugin(q.By); err != nil {
		return err
	}
	c, err := r.reachSelf(context.Background())
	if err != nil {
		return err
	}
	defer c.close()
	if err = c.startSilent(q.Session, *q.By, startArgs{Folder: q.Folder, Title: q.Title, Model: q.Model}); err != nil {
		if arrived() { // with another try of the same request
			return nil
		}
	} else if _, err = r.sendMessage(request{Session: q.Session, By: q.By, Message: q.Session, Text: q.Text}); err == nil {
		return nil
	}
	return errors.Join(err, r.remove(q.Session, nil))
}

// maxConversation is how many bytes of text an answer to read_session has at most, unless its last item alone is longer.
const maxConversation = 512 << 10

// conversation is a part of the timeline of a session, without what the agent thinks and without the output of tools.
type conversation struct {
	Title    *string            `json:"title"`
	Phase    *string            `json:"phase"`
	Question *string            `json:"question"` // that the session asks the person now
	Items    []conversationItem `json:"items"`
	HasOlder bool               `json:"hasOlder"`
}

// conversationItem has the names of an item of the timeline (host/docs/protocol.md, "Item").
type conversationItem struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	Created       time.Time `json:"created"`
	Text          string    `json:"text"` // for a tool, the title of the call
	Status        string    `json:"status,omitempty"`
	Error         string    `json:"error,omitempty"`
	From          string    `json:"from,omitempty"`
	FromPlugin    string    `json:"fromPlugin,omitempty"`
	FromSession   *ref      `json:"fromSession,omitempty"`
	FromSessionID string    `json:"fromSessionId,omitempty"` // for a program, in place of FromSession
}

func (i item) forConversation() (s conversationItem, ok bool) {
	s = conversationItem{ID: i.ID, Kind: i.Kind, Created: time.UnixMilli(i.Time).UTC(), Text: i.Text, Error: i.Error}
	switch i.Kind {
	case "user":
		s.Text, s.From, s.FromPlugin, s.FromSession = i.written(), i.From, i.FromPlugin, i.FromSession
	case "assistant":
		return s, i.Text != "" || i.Error != ""
	case "tool":
		s.Text, s.Status = i.Title, i.Status
	case "notice", "custom":
		s.Kind = "notice"
	default:
		return s, false
	}
	return s, true
}

// readSession returns the end of a session's timeline, or what comes before the item `before`.
// It starts the chat host if the session is open and none runs, as after the machine has slept.
func (r *Runner) readSession(q request) (any, error) {
	if _, err := r.hostFor(q.Session); errors.Is(err, errNoHost) {
		err = r.startMissingHost(q.Session)
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	c, err := r.reachSelf(context.Background())
	if err != nil {
		return nil, err
	}
	defer c.close()
	_, now, err := c.attach(q.Session)
	if err != nil {
		return nil, err
	}
	h, _ := r.readHost(q.Session)
	answer := conversation{Title: h.Title, Phase: now.State.Phase, Items: []conversationItem{}, HasOlder: now.HasOlder}
	if d := now.State.Dialog; d != nil {
		answer.Question = &d.Title
	}
	items := now.Items
	if q.Before != "" {
		b, err := c.request(q.Session, map[string]any{"op": "history", "before": q.Before})
		if err != nil {
			return nil, err
		}
		var page struct {
			Items    []item
			HasOlder bool
		}
		if err := json.Unmarshal(b, &page); err != nil {
			return nil, err
		}
		items, answer.HasOlder = page.Items, page.HasOlder
	}
	size := 0
	for _, i := range slices.Backward(items) {
		s, ok := i.forConversation()
		if !ok {
			continue
		}
		if size += len(s.Text) + len(s.Error); size > maxConversation && len(answer.Items) > 0 {
			answer.HasOlder = true
			break
		}
		answer.Items = append(answer.Items, s)
	}
	slices.Reverse(answer.Items)
	return answer, nil
}
