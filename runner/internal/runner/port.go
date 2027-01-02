package runner

import (
	"context"
	"io"
	"log"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// portTimeout is how long a program on this machine has to take a connection. The server waits for ten seconds in all.
const portTimeout = 3 * time.Second

// dialPort connects to a port of this machine, and never to another computer.
func dialPort(ctx context.Context, port int) (conn net.Conn, err error) {
	ctx, cancel := context.WithTimeout(ctx, portTimeout)
	defer cancel()
	for _, host := range []string{"127.0.0.1", "::1"} {
		if conn, err = new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
			return conn, nil
		}
	}
	return nil, err
}

// servePort joins the connection with this ID to a port of this machine. If nothing listens there, it says so on the control connection.
func servePort(ctx context.Context, s savedServer, control *wire.Conn, id string, port int) {
	local, err := dialPort(ctx, port)
	if err != nil {
		// Not in the log, since a page can look again every few seconds.
		control.WriteRecord(map[string]any{"t": "connect", "id": id, "error": err.Error()})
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
		if _, err := io.Copy(conn, local); err != nil || conn.EndWriting() != nil {
			conn.Close()
		}
	})
	io.Copy(local, conn)
	io.Copy(io.Discard, conn) // the program may have read enough, and still be answering
	// The server has ended the connection.
	local.Close()
	back.Wait()
}
