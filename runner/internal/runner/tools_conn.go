package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
)

// toolConn is a connection to a runner, for the tools and for what this runner asks that of another machine.
// Each tool call has its own, so a call works again as soon as the runner does.
type toolConn struct {
	conn     io.ReadWriteCloser
	in       *bufio.Reader
	stop     func() bool // ends the watch for the end of the call, if there is one
	ids      int
	own      string  // the ID of the machine of the agent on its server, if its runner knows that
	machine  string  // the machine at the other end, or empty for the agent's own
	sessions []entry // the list when the call began, oldest session first
}

// toolRecord is a record of the runner, or of the host of the session that it names.
type toolRecord struct {
	Session string `json:"session"`
	Rec     struct {
		T        string          `json:"t"`
		V        int             `json:"v"`
		ID       string          `json:"id"`
		OK       bool            `json:"ok"`
		Unsure   bool            `json:"unsure"`
		Data     json.RawMessage `json:"data"`
		Error    string          `json:"error"`
		Reason   string          `json:"reason"`
		Session  string          `json:"session"`
		Sessions []entry         `json:"sessions"`
		Server   serverState     `json:"server"`
		Host     struct {
			StartedAt int64 `json:"startedAt"`
		} `json:"host"`
		snapshot
	} `json:"rec"`
}

// snapshot is what the tools read of a chat host's snapshot or patch (host/docs/protocol.md).
type snapshot struct {
	State struct {
		Phase          *string `json:"phase"`
		HistoryPending *bool   `json:"historyPending"`
		Dialog         *struct {
			Title string `json:"title"`
		} `json:"dialog"`
	} `json:"state"`
	Items    []item `json:"items"`
	HasOlder bool   `json:"hasOlder"`
}

func newToolConn(conn io.ReadWriteCloser) *toolConn {
	return &toolConn{conn: conn, in: bufio.NewReader(conn)}
}

var errOtherVersion = errors.New("the runner of the other machine has another version: one of the two has yet to update itself")

// greet takes in the records with which a runner begins.
func (c *toolConn) greet() error {
	welcome, err := c.next("", "welcome")
	if err != nil {
		return err
	}
	if welcome.Rec.V != ProtocolVersion {
		return errOtherVersion
	}
	list, err := c.next("", "sessions")
	c.own, c.sessions = welcome.Rec.Server.Machine, list.Rec.Sessions
	return err
}

// reach connects to the runner of the agent's machine. Its error is for the agent.
// The connection also ends with the call.
func (t *tools) reach(ctx context.Context) (*toolConn, error) {
	conn, err := net.Dial("unix", socketPath(t.stateDir))
	if err != nil {
		return nil, fmt.Errorf("could not reach the runner of this machine, which may be starting again: %w. Try again in a few seconds", err)
	}
	c, err := greeted(ctx, conn)
	if err == errOtherVersion {
		err = refusal("the runner was updated, and does not know these tools any more. The person has to close this session and open it again")
	}
	return c, err
}

// greeted makes a connection to a runner ready for requests. It ends with the context.
func greeted(ctx context.Context, conn io.ReadWriteCloser) (*toolConn, error) {
	c := newToolConn(conn)
	c.stop = context.AfterFunc(ctx, func() { conn.Close() })
	if err := c.greet(); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

// reachMachine connects to the runner of a machine, which is the agent's own if it is empty.
func (t *tools) reachMachine(ctx context.Context, machine string) (*toolConn, error) {
	c, err := t.reach(ctx)
	if err != nil {
		return nil, err
	}
	if machine = c.other(machine); machine == "" {
		return c, nil
	}
	done := showProgress(ctx, mayStart)
	_, err = c.ask(map[string]any{"op": "connect_machine", "machine": machine})
	done()
	if err == nil {
		err = c.greet()
	}
	if err != nil {
		c.close()
		// Not a refusal of the call itself, which may be a repeat of one that was not refused.
		return nil, fmt.Errorf("could not reach the machine %s: %s", machine, err)
	}
	c.machine = machine
	return c, nil
}

// other returns the machine as the runner's requests name it: the agent's own one is empty.
func (c *toolConn) other(machine string) string {
	if machine == c.own {
		return ""
	}
	return machine
}

func (c *toolConn) close() {
	if c.stop != nil {
		c.stop()
	}
	c.conn.Close()
}

// errLost is for a connection that ended before the runner's answer.
var errLost = errors.New("the connection to the runner ended before its answer, so this may be done or not. Call the tool again with the same arguments: nothing is done twice")

// next returns the next record of one of these kinds, from the host of a session, or from the runner if session is empty.
func (c *toolConn) next(session string, kinds ...string) (toolRecord, error) {
	for {
		line, err := c.in.ReadBytes('\n')
		if err != nil {
			return toolRecord{}, errLost
		}
		var r toolRecord
		if err := json.Unmarshal(line, &r); err != nil {
			return toolRecord{}, fmt.Errorf("could not read a record of the runner: %w", err)
		}
		switch {
		case r.Session == session && slices.Contains(kinds, r.Rec.T):
			return r, nil
		case session != "" && r.Session == session && r.Rec.T == "refused":
			return toolRecord{}, refusal(r.Rec.Reason)
		case session != "" && r.Session == "" && r.Rec.T == "detached" && r.Rec.Session == session:
			return toolRecord{}, refusal("the chat host of this session ended")
		}
	}
}

func (c *toolConn) send(v map[string]any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		return errLost
	}
	return nil
}

// ask sends a request to the runner and returns the answer's data.
// A refusal is an answer too. After any other error, the runner may have done it or not.
func (c *toolConn) ask(req map[string]any) (json.RawMessage, error) {
	return c.request("", req)
}

// request does the same with the host of a session that the call is attached to, or with the runner if session is empty.
func (c *toolConn) request(session string, req map[string]any) (json.RawMessage, error) {
	id, err := c.sendRequest(session, req)
	if err != nil {
		return nil, err
	}
	for {
		r, err := c.next(session, "res")
		if err != nil {
			return nil, err
		}
		if r.Rec.ID != id {
			continue
		}
		if r.Rec.Unsure {
			return nil, errors.New(r.Rec.Error)
		}
		if !r.Rec.OK {
			return nil, refusal(r.Rec.Error)
		}
		return r.Rec.Data, nil
	}
}

func (c *toolConn) sendRequest(session string, req map[string]any) (id string, err error) {
	c.ids++
	id = strconv.Itoa(c.ids)
	req["t"], req["id"] = "req", id
	env := map[string]any{"rec": req}
	if session != "" {
		env["session"] = session
	}
	return id, c.send(env)
}

// session returns a session of the list.
func (c *toolConn) session(id string) (entry, error) {
	for _, e := range c.sessions {
		if e.ID == id {
			return e, nil
		}
	}
	return entry{}, errNoSession
}

// attach connects to the session's host and returns its timeline, once pi has loaded that, and when the host started.
func (c *toolConn) attach(id string) (host int64, s snapshot, err error) {
	for {
		if _, err := c.ask(map[string]any{"op": "attach", "session": id}); err != nil {
			return 0, snapshot{}, err
		}
		if err := c.send(map[string]any{"session": id, "rec": map[string]any{"t": "hello", "v": hostProtocol}}); err != nil {
			return 0, snapshot{}, err
		}
		welcome, err := c.next(id, "welcome")
		if err != nil {
			return 0, snapshot{}, err
		}
		r, err := c.next(id, "snapshot")
		if err != nil {
			return 0, snapshot{}, err
		}
		if pending := r.Rec.State.HistoryPending; pending == nil || !*pending {
			return welcome.Rec.Host.StartedAt, r.Rec.snapshot, nil
		}
		// A new snapshot comes with the history, or a patch says that there will be none. Either way, a new connection gets all.
		for pending := true; pending; {
			if r, err = c.next(id, "snapshot", "patch"); err != nil {
				return 0, snapshot{}, err
			}
			if now := r.Rec.State.HistoryPending; now != nil {
				pending = *now
			}
		}
	}
}

// setModel puts the session's agent on a model, which is named as provider/id.
func (c *toolConn) setModel(session, model string) error {
	b, err := c.request(session, map[string]any{"op": "models"})
	if err != nil {
		return err
	}
	var data struct {
		Models []struct{ Provider, ID string }
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return err
	}
	var names []string
	for _, m := range data.Models {
		name := m.Provider + "/" + m.ID
		if name == model {
			_, err := c.request(session, map[string]any{"op": "set_model", "provider": m.Provider, "modelId": m.ID})
			return err
		}
		names = append(names, name)
	}
	return refusal(fmt.Sprintf("there is no model %q. These are the models: %s", model, strings.Join(names, ", ")))
}
