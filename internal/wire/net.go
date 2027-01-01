package wire

import (
	"errors"
	"net"
	"sync"
	"time"
)

const (
	// giveUp is how long the other end can send nothing at all while this end reads.
	giveUp = 15 * time.Second
	// maxWaiting is how much can wait to go out. More than that are pings of an end that does not read the answers.
	maxWaiting = 256 << 10
	// closeTimeout is how long the other end has to take the rest and to answer the end of its connection.
	closeTimeout = 500 * time.Millisecond
)

var errTooMuchWaits = errors.New("the other end does not read")

// netConn is the network connection under a WebSocket.
//
// Its Write does not wait for the other end.
// The WebSocket library cuts a connection if a ping or a pong takes longer than five seconds to write,
// which is normal behind the data for an end that reads slowly.
// So Conn.Write, which sends a stream, first waits for room, and records, pings and pongs do not.
//
// Its Read gives up if nothing comes, whether data, a ping or a pong.
// The limit is off while nobody reads, since an end that is not read cannot show that it is there.
// A failed Read also ends the writing, which could otherwise wait for a lost end for many minutes.
type netConn struct {
	net.Conn

	mu      sync.Mutex
	changed *sync.Cond
	waiting []byte
	writing bool  // flush is writing what it has taken from waiting
	err     error // why nothing more goes out
}

func newNetConn(conn net.Conn) *netConn {
	n := &netConn{Conn: conn}
	n.changed = sync.NewCond(&n.mu)
	go n.flush()
	return n
}

func (n *netConn) flush() {
	var taken []byte
	n.mu.Lock()
	defer n.mu.Unlock()
	for {
		for len(n.waiting) == 0 && n.err == nil {
			n.changed.Wait()
		}
		if n.err != nil {
			return
		}
		taken, n.waiting = n.waiting, taken[:0]
		n.writing = true
		n.changed.Broadcast()
		n.mu.Unlock()
		_, err := n.Conn.Write(taken)
		n.mu.Lock()
		n.writing = false
		if n.err == nil {
			n.err = err
		}
		n.changed.Broadcast()
	}
}

func (n *netConn) Write(p []byte) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err == nil && len(n.waiting)+len(p) > maxWaiting {
		n.err = errTooMuchWaits
		n.changed.Broadcast()
	}
	if n.err != nil {
		return 0, n.err
	}
	n.waiting = append(n.waiting, p...)
	n.changed.Broadcast()
	return len(p), nil
}

// waitForRoom returns once the last data has begun to go out.
func (n *netConn) waitForRoom() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	for len(n.waiting) > 0 && n.err == nil {
		n.changed.Wait()
	}
	return n.err
}

func (n *netConn) Read(p []byte) (int, error) {
	err := n.Conn.SetReadDeadline(time.Now().Add(giveUp))
	if err != nil {
		return 0, err
	}
	read, err := n.Conn.Read(p)
	if err != nil {
		n.cut()
	}
	return read, err
}

// Close first lets out what waits, such as the WebSocket's own close.
func (n *netConn) Close() error {
	late := time.AfterFunc(closeTimeout, n.cut)
	defer late.Stop()
	n.mu.Lock()
	for (len(n.waiting) > 0 || n.writing) && n.err == nil {
		n.changed.Wait()
	}
	n.mu.Unlock()
	n.cut()
	return nil
}

func (n *netConn) cut() {
	n.Conn.Close()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err == nil {
		n.err = net.ErrClosed
	}
	n.changed.Broadcast()
}

// The deadlines are the connection's own business.
// TLS sets one for writing when it ends, which would stop flush.

func (n *netConn) SetDeadline(time.Time) error      { return nil }
func (n *netConn) SetReadDeadline(time.Time) error  { return nil }
func (n *netConn) SetWriteDeadline(time.Time) error { return nil }
