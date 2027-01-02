package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// ProtocolVersion is the `v` of the server's welcome (server/docs/protocol.md).
const ProtocolVersion = 1

const checkEvery = 30 * time.Second

// The reasons for which the server itself ends a connection.
var (
	closeRemoved  = websocket.CloseError{Code: wire.CloseRefused, Reason: "removed"}
	closeReplaced = websocket.CloseError{Code: wire.CloseRefused, Reason: refusedUnknownKey.Code}
	closeStop     = websocket.CloseError{Code: websocket.StatusServiceRestart, Reason: "the server is stopping"}
)

// conns holds the open connections, so that removing an app or a machine can end them.
type conns struct {
	mu      sync.Mutex
	stopped bool
	open    map[string]map[*context.CancelCauseFunc]struct{} // by the ID of the app or machine, or by toOthers
	running sync.WaitGroup
}

// add notes a connection, which end and shut then end through cancel.
// It returns false if the server is stopping, and otherwise the function to call once the connection has ended.
func (c *conns) add(id string, cancel context.CancelCauseFunc) (release func(), ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return nil, false
	}
	if c.open == nil {
		c.open = map[string]map[*context.CancelCauseFunc]struct{}{}
	}
	if c.open[id] == nil {
		c.open[id] = map[*context.CancelCauseFunc]struct{}{}
	}
	c.open[id][&cancel] = struct{}{}
	c.running.Add(1)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.open[id], &cancel)
		if len(c.open[id]) == 0 {
			delete(c.open, id)
		}
		c.running.Done()
	}, true
}

// end ends all connections of an app or a machine.
func (c *conns) end(id string, why error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for cancel := range c.open[id] {
		(*cancel)(why)
	}
}

// shut ends all connections, refuses new ones, and waits until the old ones have ended.
func (c *conns) shut() {
	c.mu.Lock()
	c.stopped = true
	for _, open := range c.open {
		for cancel := range open {
			(*cancel)(closeStop)
		}
	}
	c.mu.Unlock()
	c.running.Wait()
}

// link is one WebSocket of an app or a runner, from before the server accepts it.
type link struct {
	ctx     context.Context // ends with the link, and its cause says why
	end     context.CancelCauseFunc
	release func()
	conn    *wire.Conn    // nil until accept
	closed  chan struct{} // closed once conn has ended
}

// newLink registers a link under a key of conns. The check looks again at the token or key behind it, and at what it allows.
// The caller has to close it.
func (s *server) newLink(key string, check func() error) (*link, error) {
	// Not from the request, whose context has no meaning for a WebSocket.
	ctx, end := context.WithCancelCause(context.Background())
	release, ok := s.conns.add(key, end)
	if !ok {
		end(nil)
		return nil, refusedStop
	}
	// A removal between the first check and add did not find this link.
	if err := check(); err != nil {
		end(nil)
		release()
		return nil, err
	}
	go keepChecking(ctx, check, end)
	return &link{ctx: ctx, end: end, release: release, closed: make(chan struct{})}, nil
}

// accept opens the WebSocket, or answers the request with an error.
func (l *link) accept(w http.ResponseWriter, r *http.Request) error {
	conn, err := wire.Accept(w, r)
	if err != nil {
		return err
	}
	l.conn = conn
	go func() {
		<-l.ctx.Done()
		// Only the server's own reasons have the type that gives the other end a code.
		conn.End(context.Cause(l.ctx))
		close(l.closed)
	}()
	go func() { l.end(conn.KeepPinging(l.ctx)) }()
	return nil
}

// close ends the link if it has not ended, and waits for it.
func (l *link) close() {
	l.end(nil)
	if l.conn != nil {
		<-l.closed
	}
	l.release()
}

// ignoreRecords reads until the link ends. Reading also takes in the pongs and the close.
func (l *link) ignoreRecords() {
	for {
		var record json.RawMessage
		if err := l.conn.ReadRecord(context.Background(), &record); err != nil {
			l.end(err)
			return
		}
	}
}

func (s *server) welcome() map[string]any {
	return map[string]any{"t": "welcome", "v": ProtocolVersion, "version": s.Version}
}

// checkApp returns the check of an app's token for newLink.
func (s *server) checkApp(r *http.Request) func() error {
	return func() error { _, err := s.authorize(r); return err }
}

// appControl is the control connection of an app.
func (s *server) appControl(w http.ResponseWriter, r *http.Request, app App) {
	l, err := s.newLink(app.ID, s.checkApp(r))
	if err != nil {
		fail(w, err)
		return
	}
	defer l.close()
	if err := l.accept(w, r); err != nil {
		slog.Warn("no WebSocket", "app", app.ID, "error", err)
		return
	}
	slog.Info("app connected", "app", app.ID, "name", app.Name)
	if err := l.conn.WriteRecord(s.welcome()); err != nil {
		l.end(err)
	}
	s.updates.follow(l, app.owner) // before the lists, which tell the app that it can ask the plugins for their state
	go s.sendLists(l, app.owner)
	l.ignoreRecords() // an app sends none yet
	slog.Info("app lost", "app", app.ID, "name", app.Name, "why", context.Cause(l.ctx))
}

// keepChecking counts an open connection as use of an app's token.
// It also ends the connection of an app or a machine whose removal this server did not see to its end,
// as when the database's answer to the removal was lost.
func keepChecking(ctx context.Context, check func() error, end context.CancelCauseFunc) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		err := check()
		var why *refusal
		if errors.As(err, &why) {
			end(websocket.CloseError{Code: wire.CloseRefused, Reason: why.Code})
		} else if err != nil {
			slog.Error("could not check the token or key of an open connection", "error", err)
		}
	}
}
