package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"time"
)

// ProtocolVersion is the `v` of the runner's welcome (runner/docs/protocol.md).
const ProtocolVersion = 1

// hostWriteTimeout ends the connection to a host that has stopped reading.
// Until then, that host holds up the client's other sessions.
const hostWriteTimeout = 10 * time.Second

// client is one connected program: an app, through the command connect.
type client struct {
	r       *Runner
	changed chan struct{} // the list of sessions or of mods has changed

	writing  sync.Mutex // guards conn's output, sent and sentMods
	conn     net.Conn
	sent     int // the version of the list of sessions that the client has
	sentMods int // the same for the mods

	attaching sync.Mutex // held by attach and detach

	mu    sync.Mutex
	hosts map[string]*hostConn // by session ID

	saved *sessionsProcess // nil unless the person has the list of saved sessions open; whose turn it is may use it
}

// hostConn is a client's own connection to a session's host.
type hostConn struct {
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
	Mod     string          `json:"mod"`
	Hash    string          `json:"hash"`
	Offset  int             `json:"offset"`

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

func (r *Runner) serveClient(conn net.Conn) {
	c := &client{r: r, conn: conn, changed: make(chan struct{}, 1), hosts: map[string]*hostConn{}}
	c.send(record(map[string]any{"t": "welcome", "v": ProtocolVersion, "version": r.Version}))
	r.mu.Lock()
	r.clients[c] = true
	r.mu.Unlock()
	r.refresh() // nothing did while no client was connected
	c.sendLists()
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-c.changed:
				c.sendLists()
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
			Session *string         `json:"session"`
			Rec     json.RawMessage `json:"rec"`
		}
		if err := json.Unmarshal(line, &env); err != nil || env.Rec == nil {
			log.Printf("dropped a client's record of %d bytes, which is not {\"rec\": …}: %v", len(line), err)
			continue
		}
		if env.Session != nil {
			c.toHost(*env.Session, env.Rec)
			continue
		}
		var q request
		if err := json.Unmarshal(env.Rec, &q); err != nil || q.T != "req" {
			log.Printf("dropped a client's record that is not a request: %v", err)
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
	// What it asked for is still done and answered.
	requests.Wait()
	c.closeSaved()
	r.mu.Lock()
	delete(r.clients, c)
	r.mu.Unlock()
	close(done)
	conn.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, h := range c.hosts {
		h.conn.Close()
	}
}

func (c *client) request(q request) {
	data, err := c.do(q)
	res := map[string]any{"t": "res", "id": q.ID, "ok": true, "data": data}
	if err != nil {
		log.Printf("%s %q: %v", q.Op, q.Session, err)
		res = map[string]any{"t": "res", "id": q.ID, "ok": false, "error": err.Error()}
	}
	// As with a host, the client has an operation's effects before its answer.
	c.r.refresh()
	c.sendLists()
	c.send(record(res))
}

// do returns the answer's data.
func (c *client) do(q request) (any, error) {
	switch q.Op {
	case "saved_sessions":
		return c.savedSessions(q)
	case "close_saved_sessions":
		<-q.turn.before
		defer close(q.turn.done)
		c.closeSaved()
		return struct{}{}, nil
	case "mod_code":
		code, bytes, err := c.r.mods.piece(q.Mod, q.Hash, q.Offset)
		return map[string]any{"code": code, "bytes": bytes}, err
	}
	return struct{}{}, c.doWithSession(q)
}

func (c *client) doWithSession(q request) error {
	if !validID.MatchString(q.Session) {
		return errors.New("a session's ID has 1 to 40 letters, digits, - and _")
	}
	switch q.Op {
	case "start":
		return c.r.start(q.Session, q.Folder, q.File)
	case "open":
		return c.r.open(q.Session)
	case "close":
		return c.r.close(q.Session)
	case "remove":
		return c.r.remove(q.Session)
	case "attach":
		return c.attach(q.Session)
	case "detach":
		c.attaching.Lock()
		defer c.attaching.Unlock()
		c.detach(q.Session)
		return nil
	}
	return fmt.Errorf("the runner has no operation %q", q.Op)
}

// send writes one line.
// An error needs no answer here: the client is gone, and reading from it ends too.
func (c *client) send(line []byte) {
	c.writing.Lock()
	defer c.writing.Unlock()
	c.conn.Write(line)
}

// sendLists sends the newest lists of sessions and mods, unless the client has them.
func (c *client) sendLists() {
	c.writing.Lock()
	defer c.writing.Unlock()
	c.r.mu.Lock()
	list, version := c.r.list, c.r.version
	c.r.mu.Unlock()
	if version != c.sent {
		c.sent = version
		c.conn.Write(list)
	}
	c.r.mods.mu.Lock()
	list, version = c.r.mods.list, c.r.mods.version
	c.r.mods.mu.Unlock()
	if version != c.sentMods {
		c.sentMods = version
		c.conn.Write(list)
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
	c.detach(id)
	host, running := c.r.readHost(id)
	if !running {
		return errors.New("the chat host of this session does not run")
	}
	conn, err := net.Dial("unix", host.Socket)
	if err != nil {
		return err
	}
	h := &hostConn{conn: conn, ended: make(chan struct{})}
	c.mu.Lock()
	c.hosts[id] = h
	c.mu.Unlock()
	go c.fromHost(id, h)
	return nil
}

// detach ends the connection to the session's host, if there is one.
// After it, nothing more of that connection reaches the client.
func (c *client) detach(id string) {
	c.mu.Lock()
	h := c.hosts[id]
	delete(c.hosts, id)
	c.mu.Unlock()
	if h != nil {
		h.conn.Close()
		<-h.ended
	}
}

func (c *client) fromHost(id string, h *hostConn) {
	defer close(h.ended)
	in := bufio.NewReader(h.conn)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			break
		}
		// The content passes unread, so the runner knows nothing about pi.
		b := make([]byte, 0, len(line)+len(id)+24)
		b = append(b, `{"session":"`+id+`","rec":`...)
		b = append(b, bytes.TrimRight(line, "\r\n")...)
		c.send(append(b, '}', '\n'))
	}
	h.conn.Close()
	c.mu.Lock()
	lost := c.hosts[id] == h // else the client detached
	if lost {
		delete(c.hosts, id)
	}
	c.mu.Unlock()
	if lost {
		c.sendDetached(id)
	}
}

func (c *client) toHost(id string, rec []byte) {
	c.mu.Lock()
	h := c.hosts[id]
	c.mu.Unlock()
	if h == nil {
		c.sendDetached(id)
		return
	}
	h.conn.SetWriteDeadline(time.Now().Add(hostWriteTimeout))
	if _, err := h.conn.Write(append(bytes.Clone(rec), '\n')); err != nil {
		h.conn.Close() // fromHost then tells the client
	}
}

// sendDetached tells the client that it has no connection to the session's host.
func (c *client) sendDetached(id string) {
	c.send(record(map[string]any{"t": "detached", "session": id}))
}
