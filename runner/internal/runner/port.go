package runner

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/url"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// portTimeout is how long a program on this machine has to take a connection. The server waits for ten seconds in all.
const portTimeout = 3 * time.Second

// dialPort connects to a port of this machine, and never to another computer.
func dialPort(ctx context.Context, port int) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, portTimeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		// A machine without IPv6 has an error of its own here, which says nothing about the port.
		if six, noSix := new(net.Dialer).DialContext(ctx, "tcp6", net.JoinHostPort("::1", strconv.Itoa(port))); noSix == nil {
			return six, nil
		}
	}
	return conn, err
}

// servePort joins the connection with this ID to a port of this machine. If that does not work, it says so on the control connection.
func servePort(ctx context.Context, s savedServer, control *wire.Conn, id string, port int) {
	local, err := dialPort(ctx, port)
	if err != nil {
		answer := map[string]any{"t": "connect", "id": id}
		// That nothing listens is not in the log, since a page can look again every few seconds.
		if !errors.Is(err, syscall.ECONNREFUSED) {
			log.Printf("could not connect to port %d: %v", port, err)
			answer["error"] = wire.ErrorText(err)
		}
		control.WriteRecord(answer)
		return
	}
	defer local.Close()
	conn, err := dial(ctx, dialTimeout, s, "/api/runner/connect/"+url.PathEscape(id))
	if err != nil {
		log.Printf("could not open a connection to port %d: %v", port, err)
		return
	}
	defer keep(ctx, conn)()
	var back sync.WaitGroup
	back.Go(func() {
		_, err := io.Copy(conn, local)
		if err == nil {
			err = conn.EndWriting()
		}
		if err != nil {
			// Not as a normal end, with which half an answer could look whole.
			conn.End(websocket.CloseError{Code: websocket.StatusInternalError})
		}
	})
	io.Copy(local, conn)
	io.Copy(io.Discard, conn) // the program may have read enough, and still be answering
	// The server has ended the connection.
	local.Close()
	back.Wait()
}
