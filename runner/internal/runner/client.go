package runner

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// ProtocolVersion is the `v` of the runner's welcome (runner/docs/protocol.md).
const ProtocolVersion = 2

// hostWriteTimeout ends the connection to a host that has stopped reading.
// Until then, that host holds up the client's other sessions.
const hostWriteTimeout = 10 * time.Second

// client is one connected program: an app or another machine that came through the server, or a command on this machine.
type client struct {
	r *Runner
	origin
	changed chan struct{} // the list of sessions or of terminals has changed
	gone    chan struct{} // closed once the client sends no more

	writing       sync.Mutex // guards conn's output and the next four
	conn          io.ReadWriteCloser
	sent          int  // the version of the list of sessions that the client has
	sentTerminals int  // the same for the terminals
	passes        bool // the client now speaks with another machine, and gets nothing of this runner

	attaching sync.Mutex // held by attach and detach

	mu    sync.Mutex
	conns map[target]*targetConn

	saved *sessionsProcess // nil unless the person has the list of saved sessions open; whose turn it is may use it
}

// origin is where a client comes from: this machine, or through the server.
type origin struct {
	local   bool   // it came over the Unix socket
	app     string // its name on the server, if it is an app
	machine named  // empty unless it is the runner of another machine
	server  bool   // it is the server itself
	plugins bool   // it is the plugin host: a server part of a plugin asks, and can do no more than forPlugins
}

// target is what a client can be attached to: the chat host of a session, or a terminal.
type target struct {
	kind string // "session" or "terminal", as in the records to it and from it
	id   string
}

// targetConn is a client's own connection to a session's host or to a terminal.
type targetConn struct {
	conn  net.Conn
	ended chan struct{} // closed once nothing more of it goes to the client
}

type request struct {
	T       string          `json:"t"`
	ID      json.RawMessage `json:"id"`
	Op      string          `json:"op"`
	Session string          `json:"session"`
	Folder  string          `json:"folder"`
	File    string          `json:"file"`
	Query   string          `json:"query"`
	Refresh bool            `json:"refresh"`
	Server  string          `json:"server"`
	Token   string          `json:"token"`

	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	On     *bool  `json:"on"`

	Terminal string `json:"terminal"`
	terminalSize

	Lose bool `json:"lose"`

	Archived *time.Time `json:"archived"` // for remove: which archive of the session the person wants to delete

	By        *ref   `json:"by"` // the session or the plugin that asks, or nil if the person does
	Message   string `json:"message"`
	Text      string `json:"text"`
	Mode      string `json:"mode"`
	Report    *bool  `json:"report"`
	Questions int    `json:"questions"`
	Now       bool   `json:"now"`
	Stop      bool   `json:"stop"`
	Machine   string `json:"machine"` // the one to ask in place of this one
	From      string `json:"from"`    // a name for `by`, if that is on another machine

	// These are for create_machine. Attempt is the same in a repeat of the request.
	Attempt string          `json:"attempt"`
	Name    string          `json:"name"`
	Size    json.RawMessage `json:"size"`

	// These are for call_tool.
	Plugin    string          `json:"plugin"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`

	Project string `json:"project"` // for the operations in projectOps

	// These are for start_session and read_session.
	Title  string `json:"title"`
	Model  string `json:"model"`
	Before string `json:"before"`

	turn turn
}

// turn puts requests in the order in which they came: each waits for the one before it.
type turn struct {
	before <-chan struct{}
	done   chan struct{}
}

// record is a line with a record of the runner itself.
func record(rec any) []byte {
	b, err := json.Marshal(map[string]any{"rec": rec})
	if err != nil {
		panic(err) // the runner makes these records itself
	}
	return append(b, '\n')
}

// serveClient talks to a program until its connection ends.
func (r *Runner) serveClient(conn io.ReadWriteCloser, from origin) {
	c := &client{r: r, origin: from, conn: conn, changed: make(chan struct{}, 1), gone: make(chan struct{}), conns: map[target]*targetConn{}}
	welcome := map[string]any{"t": "welcome", "v": ProtocolVersion, "version": r.Version}
	if c.local {
		r.mu.Lock()
		welcome["server"] = r.server
		r.mu.Unlock()
	}
	c.send(record(welcome))
	r.mu.Lock()
	r.clients[c] = true
	r.mu.Unlock()
	r.refresh() // nothing did while no client was connected
	c.sendList()
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-c.changed:
				c.sendList()
			case <-done:
				return
			}
		}
	}()

	var requests sync.WaitGroup
	lastTurn := make(chan struct{})
	close(lastTurn)
	in := bufio.NewReader(conn)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			break
		}
		var env struct {
			Session  *string         `json:"session"`
			Terminal *string         `json:"terminal"`
			Rec      json.RawMessage `json:"rec"`
		}
		if err := json.Unmarshal(line, &env); err != nil || env.Rec == nil {
			log.Printf("dropped a client's record of %d bytes, which is not {\"rec\": …}: %v", len(line), err)
			continue
		}
		if env.Session != nil {
			c.toTarget(target{"session", *env.Session}, env.Rec)
			continue
		}
		if env.Terminal != nil {
			c.toTarget(target{"terminal", *env.Terminal}, env.Rec)
			continue
		}
		var q request
		if err := json.Unmarshal(env.Rec, &q); err != nil || q.T != "req" {
			log.Printf("dropped a client's record that is not a request: %v", err)
			continue
		}
		if q.Op == "connect_machine" && c.local {
			if c.passOn(q, in) {
				break
			}
			continue
		}
		if q.Op == "saved_sessions" || q.Op == "close_saved_sessions" {
			q.turn = turn{lastTurn, make(chan struct{})}
			lastTurn = q.turn.done
		}
		// A start takes seconds, and the other sessions go on meanwhile.
		requests.Go(func() { c.request(q) })
	}

	// The client sends no more.
	// What it asked for is still done and answered, except that nobody waits for a message any more.
	close(c.gone)
	r.release(c) // not only after what it asked for, such as a script that takes long
	requests.Wait()
	c.closeSaved()
	r.mu.Lock()
	delete(r.clients, c)
	r.mu.Unlock()
	close(done)
	conn.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, h := range c.conns {
		h.conn.Close()
	}
}

func (c *client) request(q request) {
	if !slices.Contains(passive, q.Op) {
		done, err := c.r.beginFor(c, need{"operation", q.Session, q.Op})
		if errors.Is(err, errAsleep) && !c.local {
			c.conn.Close() // without an answer, so that the program asks again once the machine is awake
			return
		}
		if err != nil {
			c.answer(q, nil, err)
			return
		}
		defer done()
	}
	data, err := c.do(q)
	c.answer(q, data, err)
}

func (c *client) answer(q request, data any, err error) {
	about := cmp.Or(q.Terminal, q.Session)
	res := map[string]any{"t": "res", "id": q.ID, "ok": true, "data": data}
	if err != nil {
		log.Printf("%s %q%s: %v", q.Op, about, c.by(), err)
		res = map[string]any{"t": "res", "id": q.ID, "ok": false, "error": err.Error()}
		if _, ok := errors.AsType[unsure](err); ok {
			res["unsure"] = true
		}
		if lost, ok := errors.AsType[lostWorkError](err); ok {
			res["data"] = lost
		}
	} else if slices.Contains([]string{"start", "open", "close", "remove", "archive", "restore", "create_worktree", "set_guard", "start_session", "send_message", "stop_run", "create_machine", "start_machine", "stop_machine", "delete_machine", "link_plugin", "place_project", "update_project", "open_terminal", "close_terminal"}, q.Op) {
		log.Printf("%s %q%s", q.Op, about, c.by())
	}
	// As with a host, the client has an operation's effects before its answer.
	c.r.refresh()
	c.sendList()
	c.send(record(res))
}

// by names the app or machine in the log.
func (o origin) by() string {
	if o.local {
		return ""
	}
	return " by " + o.who()
}

func (o origin) who() string {
	if o.server {
		return "the server"
	}
	if o.plugins {
		return "the plugin host"
	}
	if o.machine.ID != "" {
		return fmt.Sprintf("the machine %q", o.machine.Name)
	}
	return fmt.Sprintf("the app %q", o.app)
}

// asker returns the session or the plugin that asks for something.
// Its machine is the one that the server named for this connection, whatever the request says.
func (c *client) asker(by *ref) (*ref, error) {
	if by == nil {
		return nil, nil
	}
	if by.Plugin != "" {
		if !wire.ValidRepoFolder(by.Plugin) {
			return nil, errNoPlugin
		}
		return &ref{Plugin: by.Plugin}, nil
	}
	if c.machine.ID == "" && by.Machine != "" {
		return nil, errors.New("the session that asks for this has to be on this machine")
	}
	if c.machine.ID != "" && !validID.MatchString(by.Session) {
		return nil, errNoAsker
	}
	return &ref{Machine: c.machine.ID, Session: by.Session}, nil
}

// do returns the answer's data.
func (c *client) do(q request) (any, error) {
	var err error
	if q.By, err = c.asker(q.By); err != nil {
		return nil, err
	}
	if c.plugins && (!slices.Contains(forPlugins, q.Op) || q.By == nil || q.By.Plugin == "") {
		return nil, errOnlyPlugins
	}
	if slices.Contains(projectOps, q.Op) { // the server finds the machine for these
		if !c.local {
			return nil, errOnlyHere
		}
		return c.r.doWithProjects(q)
	}
	if q.Machine != "" {
		return c.doOnMachine(q)
	}
	switch q.Op {
	case "list_machines":
		if !c.local {
			return nil, errors.New("only a program on this machine can list the machines here")
		}
		return c.r.listMachines()
	case "create_machine":
		if !c.local {
			return nil, errOnlyHere
		}
		return c.r.manageMachine(q)
	case "list_plugins":
		if !c.local {
			return nil, errOnlyHere
		}
		return c.r.listPlugins()
	case "link_plugin":
		if !c.local {
			return nil, errOnlyHere
		}
		return c.r.linkPlugin(q)
	case "saved_sessions":
		return c.savedSessions(q)
	case "close_saved_sessions":
		<-q.turn.before
		defer close(q.turn.done)
		c.closeSaved()
		return struct{}{}, nil
	case "join":
		// An app on one server must not lead the runner to another one.
		if !c.local {
			return nil, errors.New("only a program on this machine can join a server")
		}
		machine, err := c.r.join(q.Server, q.Token)
		return map[string]any{"machine": machine}, err
	case "hold", "find_loss":
		if !c.local && !c.server {
			return nil, errOnlyServer
		}
		if q.Op == "hold" {
			return struct{}{}, c.hold()
		}
		return c.r.findLoss(c, q.Stop)
	case "run_start":
		return c.runStart(q.Session)
	case "agent_parts":
		return c.agentParts(q.Session)
	case "list_tools":
		return c.pluginTools()
	case "call_tool":
		return c.callPluginTool(q)
	case "create_worktree":
		return c.r.createWorktree(q)
	case "open", "archive", "restore":
		return c.r.doWithWarnings(q)
	case "archived_sessions":
		return map[string]any{"sessions": c.r.archivedSessions()}, nil
	case "start_session":
		return struct{}{}, c.r.startSession(q)
	case "read_session":
		return c.r.readSession(q)
	case "send_message":
		if err := c.r.countMessage(q); err != nil {
			return nil, err
		}
		return c.r.sendMessage(q)
	case "await_message":
		return c.awaitMessage(q)
	}
	if strings.HasSuffix(q.Op, "_terminal") {
		return struct{}{}, c.doWithTerminal(q)
	}
	return struct{}{}, c.doWithSession(q)
}

var errOnlyHere = errors.New("only a program on this machine can reach another one from here")

// doOnMachine does what needs this runner too: it keeps the messages that its sessions wait for.
// For all else, a program connects to the other machine with connect_machine.
func (c *client) doOnMachine(q request) (any, error) {
	if !c.local {
		return nil, errOnlyHere
	}
	switch q.Op {
	case "send_message":
		return c.r.sendToMachine(q)
	case "stop_run", "close", "archive":
		return c.r.endOnMachine(q)
	case "get_machine", "start_machine", "stop_machine", "delete_machine":
		return c.r.manageMachine(q)
	}
	return nil, fmt.Errorf("the operation %q does not take a machine", q.Op)
}

func (c *client) doWithTerminal(q request) error {
	if !validID.MatchString(q.Terminal) {
		return errBadTerminalID
	}
	switch q.Op {
	case "open_terminal":
		return c.r.openTerminal(q)
	case "close_terminal":
		return c.r.closeTerminal(q.Terminal)
	case "attach_terminal":
		return c.attachTerminal(q.Terminal)
	case "detach_terminal":
		c.attaching.Lock()
		defer c.attaching.Unlock()
		c.detach(target{"terminal", q.Terminal})
		return nil
	}
	return fmt.Errorf("the runner has no operation %q", q.Op)
}

func (c *client) doWithSession(q request) error {
	if !validID.MatchString(q.Session) {
		return errBadID
	}
	switch q.Op {
	case "start":
		return c.r.start(q.Session, q.Folder, q.File, q.By)
	case "close":
		if q.By == nil {
			return c.r.close(q.Session)
		}
		return c.r.stoppedBy(q.By, "", q.Session, c.r.becameHere, func() error { return c.r.close(q.Session) })
	case "stop_run":
		return c.r.stopRun(q.Session, q.By)
	case "use":
		return c.r.use(q.Session)
	case "set_guard":
		return c.r.setGuard(q.Session, q.On)
	case "remove":
		if q.Archived != nil && q.By != nil {
			return errOnlyPerson
		}
		return c.r.remove(q.Session, q.Archived)
	case "attach":
		return c.attach(q.Session)
	case "detach":
		c.attaching.Lock()
		defer c.attaching.Unlock()
		c.detach(target{"session", q.Session})
		return nil
	}
	return fmt.Errorf("the runner has no operation %q", q.Op)
}

// send writes one line.
// An error needs no answer here: the client is gone, and reading from it ends too.
func (c *client) send(line []byte) {
	c.writing.Lock()
	defer c.writing.Unlock()
	if !c.passes {
		c.conn.Write(line)
	}
}

// sendList sends the newest lists of sessions and of terminals, unless the client has them.
func (c *client) sendList() {
	c.writing.Lock()
	defer c.writing.Unlock()
	c.r.mu.Lock()
	list, version := c.r.list, c.r.version
	terminals, terminalVersion := c.r.terminalList, c.r.terminalVersion
	c.r.mu.Unlock()
	if version != c.sent && !c.passes {
		c.sent = version
		c.conn.Write(list)
	}
	if terminalVersion != c.sentTerminals && !c.passes {
		c.sentTerminals = terminalVersion
		c.conn.Write(terminals)
	}
}

// attach connects the client to the session's host.
// The client then says hello to the host itself.
func (c *client) attach(id string) error {
	if _, ok := c.r.get(id); !ok {
		return errNoSession
	}
	c.attaching.Lock()
	defer c.attaching.Unlock()
	c.detach(target{"session", id})
	host, running := c.r.readHost(id)
	if !running {
		return errNoHost
	}
	return c.connect(target{"session", id}, host.Socket)
}

// connect opens the client's connection to this target, which has the socket. The caller holds c.attaching, and has called detach.
func (c *client) connect(to target, socket string) error {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	h := &targetConn{conn: conn, ended: make(chan struct{})}
	c.mu.Lock()
	c.conns[to] = h
	c.mu.Unlock()
	go c.fromTarget(to, h)
	return nil
}

// detach ends the connection to a session's host or to a terminal, if there is one.
// After it, nothing more of that connection reaches the client.
func (c *client) detach(from target) {
	c.mu.Lock()
	h := c.conns[from]
	delete(c.conns, from)
	c.mu.Unlock()
	if h != nil {
		h.conn.Close()
		<-h.ended
	}
}

func (c *client) fromTarget(from target, h *targetConn) {
	defer close(h.ended)
	in := bufio.NewReader(h.conn)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			break
		}
		// The content passes unread, so the runner knows nothing about pi.
		b := make([]byte, 0, len(line)+len(from.id)+25)
		b = append(b, `{"`+from.kind+`":"`+from.id+`","rec":`...)
		b = append(b, bytes.TrimRight(line, "\r\n")...)
		c.send(append(b, '}', '\n'))
	}
	h.conn.Close()
	c.mu.Lock()
	lost := c.conns[from] == h // else the client detached
	if lost {
		delete(c.conns, from)
	}
	c.mu.Unlock()
	if lost {
		if from.kind == "terminal" { // the list then says whether it has ended
			c.r.refresh()
			c.sendList()
		}
		c.sendDetached(from)
	}
}

func (c *client) toTarget(to target, rec []byte) {
	a := &c.r.awake
	a.gate.RLock()
	defer a.gate.RUnlock()
	if a.asleep {
		c.sendDetached(to)
		return
	}
	if to.kind == "terminal" {
		a.noteTyping(rec)
	} else {
		a.mu.Lock()
		a.record = time.Now()
		a.mu.Unlock()
	}
	c.mu.Lock()
	h := c.conns[to]
	c.mu.Unlock()
	if h == nil {
		c.sendDetached(to)
		return
	}
	h.conn.SetWriteDeadline(time.Now().Add(hostWriteTimeout))
	if _, err := h.conn.Write(append(bytes.Clone(rec), '\n')); err != nil {
		h.conn.Close() // fromTarget then tells the client
	}
}

// sendDetached tells the client that it has no connection to the session's host or to the terminal.
func (c *client) sendDetached(from target) {
	c.send(record(map[string]any{"t": "detached", from.kind: from.id}))
}
