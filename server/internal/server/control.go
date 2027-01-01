package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// ProtocolVersion is the `v` of the server's welcome (server/docs/protocol.md).
const ProtocolVersion = 1

const (
	pingEvery   = 5 * time.Second
	pongTimeout = 15 * time.Second
	checkEvery  = 30 * time.Second
	// closeTimeout is how long the other end has to answer the end of its connection.
	closeTimeout = 500 * time.Millisecond
)

// The reasons for which the server itself ends a connection.
var (
	closeRemoved = websocket.CloseError{Code: 4001, Reason: "removed"}
	closeStop    = websocket.CloseError{Code: websocket.StatusServiceRestart, Reason: "the server is stopping"}
)

// conns holds the open connections, so that removing an app can end them.
type conns struct {
	mu      sync.Mutex
	stopped bool
	open    map[string]map[*context.CancelCauseFunc]struct{} // by the app's ID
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

// end ends all connections of an app.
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

// control is the control connection of an app.
func (s *server) control(w http.ResponseWriter, r *http.Request, app App) {
	// Not from the request, whose context has no meaning for a WebSocket.
	ctx, end := context.WithCancelCause(context.Background())
	defer end(nil)
	release, ok := s.conns.add(app.ID, end)
	if !ok {
		fail(w, refusedStop)
		return
	}
	defer release()
	// A removal between the first check and add did not find this connection.
	if _, err := s.authorize(r); err != nil {
		fail(w, err)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		slog.Warn("no WebSocket", "app", app.ID, "error", err)
		return
	}
	slog.Info("app connected", "app", app.ID, "name", app.Name)

	// Unlike ctx, this lasts until the close has gone out: a write or read whose context ends cuts the connection.
	using, stopUsing := context.WithCancel(context.Background())
	defer stopUsing()
	go func() {
		for {
			// An app sends no records yet. Reading also takes in its pongs and its close.
			if _, _, err := conn.Read(using); err != nil {
				end(err)
				return
			}
		}
	}()
	go func() {
		writing, cancel := context.WithTimeout(using, pongTimeout)
		defer cancel()
		err := wsjson.Write(writing, conn, map[string]any{"t": "welcome", "v": ProtocolVersion, "version": s.Version})
		if err == nil {
			err = ping(using, conn)
		}
		end(err)
	}()
	go s.keepChecking(ctx, r, end)

	<-ctx.Done()
	why := context.Cause(ctx)
	// Only the server's own reasons have this type unwrapped.
	if own, ok := why.(websocket.CloseError); ok {
		// Close waits for the other end longer than a removed app may stay connected,
		// and without any limit for the rest of a message that the other end has begun.
		time.AfterFunc(closeTimeout, func() { r.Context().Value(netConn{}).(net.Conn).Close() })
		conn.Close(own.Code, own.Reason)
	} else {
		conn.CloseNow()
	}
	slog.Info("app lost", "app", app.ID, "name", app.Name, "why", why)
}

// keepChecking counts an open connection as use of the app's token.
// It also ends the connection of an app whose removal this server did not see to its end,
// as when the database's answer to the removal was lost.
func (s *server) keepChecking(ctx context.Context, r *http.Request, end context.CancelCauseFunc) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		_, err := s.authorize(r)
		var why *refusal
		if errors.As(err, &why) {
			end(websocket.CloseError{Code: closeRemoved.Code, Reason: why.Code})
		} else if err != nil {
			slog.Error("could not check the token of an open connection", "error", err)
		}
	}
}

// ping returns once the other end has not answered a ping in time, or ctx has ended.
// Somebody has to read from conn meanwhile.
func ping(ctx context.Context, conn *websocket.Conn) error {
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		waiting, cancel := context.WithTimeout(ctx, pongTimeout)
		err := conn.Ping(waiting)
		cancel()
		if err != nil {
			return fmt.Errorf("no answer to a ping: %w", err)
		}
	}
}
