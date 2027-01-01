package wire

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// serve returns the address of a server whose WebSockets go to handle.
func serve(t *testing.T, handle func(*Conn)) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := Accept(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		handle(conn)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func dial(t *testing.T, address string) *Conn {
	t.Helper()
	conn, err := Dial(context.Background(), address, "the-secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.End(nil) })
	return conn
}

func TestGivesUpOnASilentEnd(t *testing.T) {
	t.Parallel()
	conn := dial(t, serve(t, func(*Conn) {})) // as after a network cut: nothing comes, and nothing ends
	go conn.KeepPinging(t.Context())
	written := make(chan error, 1)
	go func() {
		_, err := conn.Write(make([]byte, 100<<20)) // more than the system takes
		written <- err
	}()
	began := time.Now()
	_, err := conn.Read(make([]byte, 1))
	var timeout net.Error
	if took := time.Since(began); !errors.As(err, &timeout) || !timeout.Timeout() || took < giveUp-time.Second || took > giveUp+2*time.Second {
		t.Errorf("Read gave up after %v with %v", took, err)
	}
	select {
	case err := <-written:
		if err == nil {
			t.Error("Write says that it worked")
		}
	case <-time.After(time.Second):
		t.Error("Write still waits for an end that is gone")
	}
}

// TestEndThatOnlyPings covers an end that reads nothing, whose pings would fill the memory with answers.
func TestEndThatOnlyPings(t *testing.T) {
	t.Parallel()
	ended := make(chan error, 1)
	address := strings.TrimPrefix(serve(t, func(conn *Conn) {
		_, err := io.Copy(io.Discard, conn)
		ended <- err
	}), "http://")
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+address+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	ping := make([]byte, 6+125)
	binary.BigEndian.PutUint16(ping, 0x89<<8|0x80|125) // a masked ping, with a mask of zeros
	go func() {
		pings := []byte(strings.Repeat(string(ping), 1000))
		for err := error(nil); err == nil; {
			_, err = conn.Write(pings)
		}
	}()
	select {
	case err := <-ended:
		if err == nil {
			t.Error("the connection ended in the normal way")
		}
	case <-time.After(20 * time.Second):
		t.Error("the connection is still open")
	}
}

func TestSecretFollowsNoRedirect(t *testing.T) {
	followed := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer elsewhere.Close()
	s := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer s.Close()
	if _, err := Dial(context.Background(), s.URL, "the-secret"); err == nil || followed {
		t.Errorf("Dial followed the redirect, or did not fail: %v", err)
	}
}

func TestRefusalIsSafeToPrint(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"code":"x","error":"no\na line\u001b[2J"}`)
	}))
	defer s.Close()
	if _, err := Dial(context.Background(), s.URL, "the-secret"); err == nil || !strings.HasSuffix(err.Error(), "no a line [2J") {
		t.Errorf("the error is %q", err)
	}
}

func TestParseAddress(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://server.example": true, "https://server.example:8443/": true,
		"http://localhost:1": true, "http://127.0.0.1:1": true, "http://[::1]:1": true,
		"http://server.example": false, "http://127.0.0.1.evil.example": false, "http://localhost.evil.example": false,
		"ws://127.0.0.1": false, "https://": false, "server.example": false, "": false,
		"https://a_b-c.example": true, "https://a'b.example": false, "https://a$(b).example": false, "https://a;b": false, "https://a&b": false,
		"https://user:word@server.example": false, "https://server.example?x": false, "https://server.example#x": false,
	} {
		if _, err := ParseAddress(address); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
}
