package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// newWebServer starts a server with the second domain *.apps.localhost.
func newWebServer(t *testing.T, allowed string) *testServer {
	t.Helper()
	s := newServer(t, allowed)
	s.stop()
	s.env["HYPERSPANNER_WEB_URL"] = "http://*.apps.localhost:" + s.port()
	s.start()
	return s
}

func (s *testServer) port() string { return s.url[strings.LastIndex(s.url, ":")+1:] }

// web returns the address of a port of a machine.
func (s *testServer) web(machine string, port int) string {
	return fmt.Sprintf("http://%d--%s.apps.localhost:%s", port, machine, s.port())
}

// webBrowser is a browser that finds the names of the second domain here.
func (s *testServer) webBrowser() *http.Client {
	b := browser(s.t)
	b.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if strings.Contains(address, ".apps.localhost:") {
			address = strings.TrimPrefix(s.url, "http://")
		}
		return new(net.Dialer).DialContext(ctx, network, address)
	}}
	s.t.Cleanup(b.CloseIdleConnections)
	return b
}

func request(t *testing.T, method, address string, body io.Reader, headers ...string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, address, body)
	check(t, err)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return req
}

// clicked has the headers of a browser after a click on a link of another site.
var clicked = []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}

// visit opens an address as from a link, follows the redirects, and signs in at the login provider if that asks. It returns the addresses on the way too.
func (s *testServer) visit(b *http.Client, sub, address string) (last reply, way []string) {
	s.t.Helper()
	for range 10 {
		way = append(way, address)
		if strings.HasPrefix(address, issuer) {
			last = post(s.t, b, address, url.Values{"sub": {sub}})
		} else {
			last = do(s.t, b, request(s.t, "GET", address, nil, clicked...))
		}
		if last.StatusCode != http.StatusSeeOther {
			return last, way
		}
		address = last.location()
	}
	s.t.Fatalf("the redirects do not end: %q", way)
	return
}

// webMachine is a machine with a real runner.
func (a testApp) webMachine(name string) *realRunner {
	a.s.t.Helper()
	m := a.addMachine(name)
	r := newRunner(a.s.t)
	r.mustJoin(m)
	eventually(a.s.t, 5*time.Second, "the runner is connected", func() bool { return a.connected(m.id) })
	return r
}

// serve starts a web server on this machine.
func serve(t *testing.T, listen string, handle http.HandlerFunc) (port int) {
	t.Helper()
	l, err := net.Listen("tcp", listen)
	check(t, err)
	web := httptest.NewUnstartedServer(handle)
	web.Listener.Close()
	web.Listener = l
	web.Start()
	t.Cleanup(func() { web.CloseClientConnections(); web.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

// echo is a web server that says what it gets.
func echo(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "" {
		conn, err := websocket.Accept(w, r, nil) // which checks the origin against the host
		if err != nil {
			return
		}
		conn.SetReadLimit(-1)
		for {
			kind, message, err := conn.Read(context.Background())
			if err != nil || conn.Write(context.Background(), kind, message) != nil {
				return
			}
		}
	}
	http.SetCookie(w, &http.Cookie{Name: "theme", Value: "dark", Path: "/"})
	body, _ := io.ReadAll(r.Body)
	json.NewEncoder(w).Encode(echoed{r.Method, r.Host, r.RequestURI, r.Header.Get("X-Forwarded-Proto"), strings.Join(r.Header["Cookie"], "|"), string(body)})
}

type echoed struct{ Method, Host, URI, Proto, Cookie, Body string }

func (r reply) echoed(t *testing.T) (e echoed) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.body), &e); err != nil {
		t.Fatalf("the web server did not answer, but (%d):\n%s", r.StatusCode, r.body)
	}
	return e
}

func (s *testServer) webSocket(b *http.Client, address, origin string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	headers := http.Header{}
	if origin != "" {
		headers.Set("Origin", origin)
	}
	return websocket.Dial(ctx, address, &websocket.DialOptions{HTTPClient: b, HTTPHeader: headers})
}

func TestWebAddress(t *testing.T) {
	s := newWebServer(t, "ada")
	app := s.signIn("ada", "Mac")
	r := app.webMachine("Dev box")
	port := serve(t, "127.0.0.1:0", echo)
	address := s.web("dev-box", port)
	b := s.webBrowser()

	const path = "/a%2Fb//c?x=1;y=%zz&next=/d"
	res, way := s.visit(b, "ada", address+path)
	got := res.echoed(t)
	host := strings.TrimPrefix(address, "http://")
	equal(t, got, echoed{"GET", host, path, "http", "", ""})
	equal(t, way[0], way[len(way)-1])
	if !strings.HasPrefix(way[1], s.url+"/login/web?") || !strings.HasPrefix(way[2], issuer) {
		t.Errorf("the way was %q", way)
	}

	// The web server gets its own cookie, but not that of the login.
	res = do(t, b, request(t, "POST", address+"/form", strings.NewReader("name=ada"), "Origin", address, "Sec-Fetch-Site", "same-origin"))
	equal(t, res.echoed(t), echoed{"POST", host, "/form", "http", "theme=dark", "name=ada"})
	equal(t, res.Header.Get("Cache-Control"), "")

	// The browser is signed in already, so the login provider is not asked for another port. This one has only IPv6.
	six := serve(t, "[::1]:0", echo)
	res, way = s.visit(b, "ada", s.web("dev-box", six)+"/")
	equal(t, res.echoed(t).URI, "/")
	equal(t, len(way), 4)
	if strings.Contains(strings.Join(way, " "), issuer) {
		t.Errorf("the way was %q", way)
	}

	// The address stays when the person renames the machine, and its page has it.
	equal(t, app.call("PATCH", "/api/machines/"+app.machines()[0].ID, `{"name":"Laptop"}`).StatusCode, http.StatusOK)
	res, _ = s.visit(b, "ada", address+"/")
	equal(t, res.echoed(t).URI, "/")
	s.openPages("ada").open(pathOf(app.machines()[0].ID), s.web("dev-box", 5173))

	// Nothing listens.
	free, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	closed := free.Addr().(*net.TCPAddr).Port
	free.Close()
	res, _ = s.visit(b, "ada", s.web("dev-box", closed)+"/x")
	equal(t, res.StatusCode, http.StatusBadGateway)
	equal(t, res.Header.Get("Refresh"), refreshAfter)
	if !strings.Contains(res.body, fmt.Sprintf("Nothing listens on port %d", closed)) || !strings.Contains(res.body, "“Laptop”") {
		t.Errorf("the page says\n%s", res.body)
	}
	serve(t, fmt.Sprintf("127.0.0.1:%d", closed), echo)
	res, _ = s.visit(b, "ada", s.web("dev-box", closed)+"/x")
	equal(t, res.echoed(t).URI, "/x")

	// The machine is gone for a while.
	r.stop()
	eventually(t, 5*time.Second, "the runner is not connected", func() bool { return !app.connected(app.machines()[0].ID) })
	res, _ = s.visit(b, "ada", address+"/")
	equal(t, res.StatusCode, http.StatusServiceUnavailable)
	equal(t, res.Header.Get("Refresh"), refreshAfter)

	log := s.log.String() + r.log.String()
	for _, c := range append(b.Jar.Cookies(request(t, "GET", address, nil).URL), b.Jar.Cookies(request(t, "GET", s.url, nil).URL)...) {
		if c.Name != "theme" && strings.Contains(log, c.Value) {
			t.Errorf("a log has the cookie %s", c.Name)
		}
	}
}

func TestWebSocketAtWebAddress(t *testing.T) {
	s := newWebServer(t, "ada")
	app := s.signIn("ada", "Mac")
	app.webMachine("box")
	left := make(chan struct{})
	port := serve(t, "127.0.0.1:0", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			conn, _, _ := w.(http.Hijacker).Hijack()
			io.WriteString(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nhalf")
			time.Sleep(200 * time.Millisecond)
			conn.(*net.TCPConn).SetLinger(0) // so that it breaks off
			conn.Close()
			return
		}
		if r.URL.Path == "/not-http" {
			conn, _, _ := w.(http.Hijacker).Hijack()
			io.WriteString(conn, "hello\r\n")
			conn.Close()
			return
		}
		if r.URL.Path == "/zeros" {
			io.Copy(w, zeros{})
			close(left)
			return
		}
		if r.URL.Path == "/endless" {
			w.Write([]byte("begun\n"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		echo(w, r)
	})
	address := s.web("box", port)
	b := s.webBrowser()
	s.visit(b, "ada", address+"/")

	conn, _, err := s.webSocket(b, address+"/socket", address)
	check(t, err)
	conn.SetReadLimit(-1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, size := range []int{0, 1, 1 << 20} {
		message := bytes.Repeat([]byte("x"), size)
		check(t, conn.Write(ctx, websocket.MessageText, message))
		_, back, err := conn.Read(ctx)
		check(t, err)
		equal(t, bytes.Equal(back, message), true)
	}
	for _, origin := range []string{"", "null", "https://evil.example", s.url, s.web("box", 1), s.web("other", port)} {
		if _, res, err := s.webSocket(b, address+"/socket", origin); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
			t.Errorf("a WebSocket from %q: %v", origin, err)
		}
	}

	// Half an answer does not look whole.
	res, err := b.Do(request(t, "GET", address+"/broken", nil))
	check(t, err)
	half, err := io.ReadAll(res.Body)
	res.Body.Close()
	if string(half) != "half" || err == nil {
		t.Errorf("the browser got %q and %v", half, err)
	}
	wrong := do(t, b, request(t, "GET", address+"/not-http", nil))
	equal(t, wrong.StatusCode, http.StatusBadGateway)
	equal(t, strings.Contains(wrong.body, refusedNoAnswerOnPort.Text), true)

	// The person removes the browser.
	res, err = b.Do(request(t, "GET", address+"/endless", nil))
	check(t, err)
	defer res.Body.Close()
	endless := bufio.NewReader(res.Body)
	_, err = endless.ReadString('\n')
	check(t, err)
	var apps struct{ Apps []App }
	check(t, json.Unmarshal([]byte(app.call("GET", "/api/apps").body), &apps))
	// This answer is stuck, since the browser does not read it.
	stuck, err := b.Do(request(t, "GET", address+"/zeros", nil))
	check(t, err)
	defer stuck.Body.Close()
	time.Sleep(500 * time.Millisecond)
	for _, a := range apps.Apps {
		if a.ID != app.id {
			equal(t, app.call("DELETE", "/api/apps/"+a.ID).StatusCode, http.StatusNoContent)
		}
	}
	within(t, time.Second, "the open connections end", func() error {
		io.Copy(io.Discard, endless)
		conn.Read(ctx)
		return nil
	})
	check(t, ctx.Err())
	within(t, 5*time.Second, "the web server loses the browser", func() error { <-left; return nil })
	equal(t, do(t, b, request(t, "GET", address+"/x.js", nil, "Sec-Fetch-Site", "same-origin")).StatusCode, http.StatusUnauthorized)
	_, way := s.visit(b, "ada", address+"/")
	equal(t, strings.HasPrefix(way[2], issuer), true)
}

func TestWebAddressRefuses(t *testing.T) {
	s := newWebServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	r := app.webMachine("box")
	s.signIn("alan", "Mac").addMachine("alan")
	var asked atomic.Int32
	count := func(w http.ResponseWriter, r *http.Request) { asked.Add(1); echo(w, r) }
	port, other := serve(t, "127.0.0.1:0", count), serve(t, "127.0.0.1:0", count)
	address := s.web("box", port)
	b := s.webBrowser()
	s.visit(b, "ada", address+"/")
	equal(t, asked.Load(), 1)
	var secret *http.Cookie
	for _, c := range b.Jar.Cookies(request(t, "GET", address, nil).URL) {
		if c.Name == webCookie {
			secret = c
		}
	}

	// Without the cookie, no address of the server answers there either, and a token does not help.
	for _, route := range (&server{}).routes() {
		method, path, _ := strings.Cut(route.pattern, " ")
		path = strings.NewReplacer("{$}", "", "{", "", "}", "").Replace(path)
		res := do(t, s.webBrowser(), request(t, method, address+path, nil, "Authorization", "Bearer "+app.token))
		if res.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(res.body, "You are not signed in.") {
			t.Errorf("%s answers %d:\n%s", route.pattern, res.StatusCode, res.body)
		}
	}
	// Nobody learns which machines there are.
	for _, a := range []string{address, s.web("none", port), s.web("alan", port), s.web("box", 1)} {
		res := do(t, s.webBrowser(), request(t, "GET", a, nil, clicked...))
		equal(t, res.StatusCode, http.StatusSeeOther)
		equal(t, strings.HasPrefix(res.location(), s.url+"/login/web?"), true)
	}
	for _, part := range []string{"0--box", "05173--box", "65536--box", "99999--box", "5173-box", "5173--", "--box", "box", "5173--box-", "5173--a--b", "a.5173--box"} {
		res := do(t, b, request(t, "GET", strings.Replace(address, fmt.Sprintf("%d--box", port), part, 1), nil))
		equal(t, res.StatusCode, http.StatusNotFound)
	}
	equal(t, do(t, b, request(t, "GET", "http://apps.localhost:"+s.port()+"/settings", nil)).StatusCode, http.StatusNotFound)

	// Another person, and the machine of another person.
	res, _ := s.visit(s.webBrowser(), "alan", address+"/")
	equal(t, res.StatusCode, http.StatusNotFound)
	res, _ = s.visit(b, "ada", s.web("alan", port)+"/")
	equal(t, res.StatusCode, http.StatusNotFound)
	res, _ = s.visit(b, "ada", s.web("none", port)+"/")
	equal(t, res.StatusCode, http.StatusNotFound)

	// The cookie of another address, or of the server.
	pages := s.openPages("ada")
	for a, value := range map[string]string{s.web("box", other): secret.Value, s.web("alan", port): secret.Value, address: pages.cookie()} {
		res := do(t, s.webBrowser(), request(t, "GET", a, nil, "Cookie", webCookie+"="+value))
		equal(t, res.StatusCode, http.StatusUnauthorized)
	}
	// Nor does this cookie open the server's pages.
	res = do(t, s.webBrowser(), request(t, "GET", s.url+"/", nil, "Cookie", browserCookie+"="+secret.Value))
	equal(t, res.StatusCode, http.StatusUnauthorized)

	// Requests that a page of another address sends with the cookie.
	before := asked.Load()
	for _, site := range []string{"cross-site", "same-site"} { // the second is another web address, or the server
		for _, q := range [][]string{
			{"GET", "no-cors", "script"}, {"GET", "no-cors", "image"}, {"GET", "cors", "empty"}, {"GET", "navigate", "iframe"}, {"GET", "navigate", "embed"},
			{"HEAD", "no-cors", "empty"}, {"POST", "navigate", "document"}, {"DELETE", "cors", "empty"}, {"OPTIONS", "cors", "empty"},
		} {
			res := do(t, b, request(t, q[0], address+"/", nil, "Sec-Fetch-Site", site, "Sec-Fetch-Mode", q[1], "Sec-Fetch-Dest", q[2]))
			if res.StatusCode != http.StatusForbidden {
				t.Errorf("%s %v answers %d", site, q, res.StatusCode)
			}
		}
	}
	for _, origin := range []string{"https://evil.example", "null", s.url, s.web("box", other)} { // from an older browser
		equal(t, do(t, b, request(t, "POST", address+"/", nil, "Origin", origin)).StatusCode, http.StatusForbidden)
	}
	equal(t, asked.Load(), before)
	for _, site := range []string{"cross-site", "same-site", "none"} {
		equal(t, do(t, b, request(t, "GET", address+"/", nil, "Sec-Fetch-Site", site, "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document")).StatusCode, http.StatusOK)
	}

	// An older runner.
	r.stop()
	m := app.machines()[0]
	eventually(t, 5*time.Second, "the runner is not connected", func() bool { return !app.connected(m.ID) })
	(&testRunner{s: s, id: m.ID, key: app.newToken(m.ID).join().key, v: servesPorts - 1}).connect()
	res, _ = s.visit(b, "ada", address+"/")
	equal(t, res.StatusCode, http.StatusServiceUnavailable)
	if !strings.Contains(res.body, refusedOldForPorts.Text) {
		t.Errorf("the page says\n%s", res.body)
	}

	// The person removes the machine, and another one gets its name.
	equal(t, app.call("DELETE", "/api/machines/"+m.ID).StatusCode, http.StatusNoContent)
	app.addMachine("box").join()
	equal(t, do(t, b, request(t, "GET", address, nil)).StatusCode, http.StatusUnauthorized)
}

func TestCodeOfAWebLogin(t *testing.T) {
	s := newWebServer(t, "ada")
	app := s.signIn("ada", "Mac")
	app.webMachine("box")
	port, other := serve(t, "127.0.0.1:0", echo), serve(t, "127.0.0.1:0", echo)
	b := s.webBrowser()
	s.visit(b, "ada", s.web("box", port)+"/")
	// toCode goes as far as the address with the code.
	toCode := func(b *http.Client, address string) string {
		t.Helper()
		for range 3 {
			address = do(t, b, request(t, "GET", address, nil, clicked...)).location()
			if strings.Contains(address, webLoginPath) {
				return address
			}
		}
		t.Fatalf("there is no code, but %q", address)
		return ""
	}
	take := func(b *http.Client, address string) int {
		t.Helper()
		return do(t, b, request(t, "GET", address, nil, clicked...)).StatusCode
	}
	signedIn := func(b *http.Client, port int) bool {
		return do(t, b, request(t, "GET", s.web("box", port), nil)).StatusCode == http.StatusOK
	}

	target := s.web("box", other) + "/x"
	code := toCode(b, target)
	// It belongs to the browser and the address, and another browser does not use it up.
	equal(t, take(s.webBrowser(), code), http.StatusForbidden)
	stranger := s.webBrowser()
	do(t, stranger, request(t, "GET", target, nil, clicked...)) // has a state of its own
	equal(t, take(stranger, code), http.StatusForbidden)
	equal(t, take(b, strings.Replace(code, strconv.Itoa(other), strconv.Itoa(port), 1)), http.StatusSeeOther) // since it is signed in there
	equal(t, signedIn(b, other), false)
	equal(t, signedIn(stranger, other), false)
	// It is not a cookie.
	u, err := url.Parse(code)
	check(t, err)
	equal(t, do(t, s.webBrowser(), request(t, "GET", target, nil, "Cookie", webCookie+"="+u.Query().Get("code"))).StatusCode, http.StatusUnauthorized)
	// It works once. Later, the browser that has used it only goes on.
	equal(t, take(b, code), http.StatusSeeOther)
	equal(t, signedIn(b, other), true)
	equal(t, take(b, code), http.StatusSeeOther)
	s.sql(`DELETE FROM web_logins WHERE port = $1`, other)
	res := do(t, b, request(t, "GET", code, nil, clicked...))
	equal(t, res.StatusCode, http.StatusForbidden)
	if !strings.Contains(res.body, `<a href="`+target+`">Try again</a>`) {
		t.Errorf("the page says\n%s", res.body)
	}

	// Two tabs at once.
	first, second := toCode(b, target), toCode(b, target)
	equal(t, take(b, first), http.StatusSeeOther)
	equal(t, take(b, second), http.StatusSeeOther)

	s.sql(`DELETE FROM web_logins WHERE port = $1`, other)
	code = toCode(b, target)
	s.sql(`UPDATE web_logins SET expires = now() WHERE state_hash IS NOT NULL`)
	equal(t, take(b, code), http.StatusForbidden)

	// A login ends after 30 days, and with the browser's own.
	equal(t, signedIn(b, port), true)
	s.sql(`UPDATE apps SET used = now() - interval '31 days' WHERE browser`)
	equal(t, signedIn(b, port), false)
	s.sql(`UPDATE apps SET used = now() - interval '2 minutes' WHERE browser`)
	equal(t, signedIn(b, port), true)
	var fresh bool
	check(t, s.db.QueryRow(context.Background(), `SELECT used > now() - interval '1 minute' FROM apps WHERE browser`).Scan(&fresh))
	equal(t, fresh, true)
	s.sql(`UPDATE web_logins SET expires = now()`)
	equal(t, signedIn(b, port), false)

	// The path leads nowhere else, and a long one fits into the cookie of the sign-in.
	for _, path := range []string{"@evil.example/", "//evil.example/", "https://evil.example/", `/\evil.example`, ".evil.example/", ""} {
		u, err := url.Parse(toCode(b, target))
		check(t, err)
		q := u.Query()
		q.Set("path", path)
		u.RawQuery = q.Encode()
		res := do(t, b, request(t, "GET", u.String(), nil, clicked...))
		next, err := url.Parse(res.location())
		check(t, err)
		equal(t, next.Host, u.Host)
		s.sql(`DELETE FROM web_logins`)
	}
	for size, want := range map[int]string{maxWebPath: "/" + strings.Repeat("&", maxWebPath-1), maxWebPath + 1: "/"} {
		res, _ := s.visit(s.webBrowser(), "ada", s.web("box", port)+"/"+strings.Repeat("&", size-1))
		equal(t, res.echoed(t).URI, want)
	}

	for _, q := range []string{"", "address=x&path=/&state=" + strings.Repeat("A", 43), "address=1--box&path=x&state=" + strings.Repeat("A", 43), "address=1--box&path=/&state=A"} {
		equal(t, get(t, b, s.url+"/login/web?"+q).StatusCode, http.StatusBadRequest)
	}
}

// TestSlowWebTraffic has a large download that the browser reads late, and a large upload that the web server reads late, after the server's limit for other requests.
func TestSlowWebTraffic(t *testing.T) {
	s := newWebServer(t, "ada")
	r := s.signIn("ada", "Mac").webMachine("box")
	const size, late = 200 << 20, 33 * time.Second
	piece := make([]byte, 1<<20)
	var sent, got atomic.Int64
	port := serve(t, "127.0.0.1:0", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			time.Sleep(late)
			n, err := io.Copy(io.Discard, r.Body)
			fmt.Fprint(w, n, err)
			return
		}
		if r.URL.Path == "/until-the-end" {
			w.Header().Set("Connection", "close")
			w.Header().Set("Transfer-Encoding", "identity") // the end of the connection is that of the answer
		}
		for range size / len(piece) {
			n, err := w.Write(piece)
			if err != nil {
				return
			}
			sent.Add(int64(n))
		}
	})
	address := s.web("box", port)
	b := s.webBrowser()
	s.visit(b, "ada", address+"/")
	eventually(t, 20*time.Second, "the first page is sent", func() bool { return sent.Load() == size })
	sent.Store(0)

	serverBefore, runnerBefore := s.memory(), memoryOf(t, r.proc.Process.Pid)
	var downloads [2]*http.Response
	for i, path := range []string{"/", "/until-the-end"} {
		res, err := b.Do(request(t, "GET", address+path, nil))
		check(t, err)
		defer res.Body.Close()
		downloads[i] = res
	}
	type answer struct {
		body string
		err  error
	}
	uploaded := make(chan answer, 1)
	go func() {
		body := io.TeeReader(io.LimitReader(zeros{}, size), counter{&got})
		res, err := b.Do(request(t, "POST", address+"/", body, "Origin", address))
		if err != nil {
			uploaded <- answer{"", err}
			return
		}
		defer res.Body.Close()
		text, err := io.ReadAll(res.Body)
		uploaded <- answer{string(text), err}
	}()
	var serverMost, runnerMost int64
	look := func() {
		serverMost, runnerMost = max(serverMost, s.memory()), max(runnerMost, memoryOf(t, r.proc.Process.Pid))
	}
	for end := time.Now().Add(late - 3*time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		look()
	}
	if sent.Load() > size || got.Load() > size/2 {
		t.Errorf("%d MiB of the downloads and %d of the upload went to nobody", sent.Load()>>20, got.Load()>>20)
	}
	for _, res := range downloads {
		n, err := io.Copy(io.Discard, res.Body)
		check(t, err)
		equal(t, n, size)
		look()
	}
	up := <-uploaded
	look()
	check(t, up.err)
	equal(t, up.body, fmt.Sprint(size, nil))
	t.Logf("the memory grew by %d MiB in the server and %d MiB in the runner", (serverMost-serverBefore)>>20, (runnerMost-runnerBefore)>>20)
	if serverMost-serverBefore > 30<<20 || runnerMost-runnerBefore > 30<<20 {
		t.Error("that is too much")
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type counter struct{ n *atomic.Int64 }

func (c counter) Write(p []byte) (int, error) { c.n.Add(int64(len(p))); return len(p), nil }

func TestShortNames(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	long := strings.Repeat("x", 100)
	names := [][2]string{
		{"Dev box", "dev-box"}, {"dev_box!", "dev-box-2"}, {"dev box 2", "dev-box-2-2"}, {"DEV--BOX", "dev-box-3"}, {"开发机", "machine"}, {"…", "machine-2"}, {"--a.b--", "a-b"},
		{long, long[:56]}, {long + "y", long[:54] + "-2"}, {strings.Repeat("y", 53) + " zzz", strings.Repeat("y", 53) + "-zz"}, {strings.Repeat("y", 53) + " zz", strings.Repeat("y", 53) + "-2"},
	}
	check := func(what string) {
		t.Helper()
		rows, err := s.db.Query(context.Background(), `SELECT name, short_name FROM machines WHERE removed IS NULL ORDER BY created, id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for i := 0; rows.Next(); i++ {
			var got [2]string
			if err := rows.Scan(&got[0], &got[1]); err != nil {
				t.Fatal(err)
			}
			if got != names[i] {
				t.Errorf("%s: got %q, want %q", what, got, names[i])
			}
		}
	}
	for _, n := range names {
		if n[0] != long+"y" { // longer than the server takes
			app.addMachine(n[0])
			continue
		}
		s.sql(`INSERT INTO machines (owner, name, short_name) SELECT id, $1, new_short_name($1) FROM people`, n[0])
	}
	check("new machines")

	// An older database has machines without such names.
	s.stop()
	s.sql(`DROP TABLE web_logins; DROP FUNCTION new_short_name; ALTER TABLE machines DROP short_name; DELETE FROM schema_version WHERE version >= (SELECT max(version) FROM schema_version)`)
	s.start()
	check("after the update")

	// Any name gives one that works, and no two are the same.
	alphabet := []rune("aB9 -_.é机")
	for range 300 {
		name := make([]rune, 1+rand.IntN(70))
		for i := range name {
			name[i] = alphabet[rand.IntN(1+rand.IntN(len(alphabet)))]
		}
		s.sql(`INSERT INTO machines (owner, name, short_name) SELECT id, $1, new_short_name($1) FROM people`, string(name))
	}
	rows, err := s.db.Query(context.Background(), `SELECT short_name FROM machines`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var short string
		if err := rows.Scan(&short); err != nil {
			t.Fatal(err)
		}
		if a, ok := parseWebAddress("65535--" + short); !ok || a.machine != short || len(a.String()) > 63 || seen[short] {
			t.Errorf("the short name %q does not work", short)
		}
		seen[short] = true
	}
	equal(t, len(seen), len(names)+300)
}

// The app and the agents get the form of a machine's addresses, or nothing without a second domain.
func TestWebForm(t *testing.T) {
	check := func(t *testing.T, s *testServer, want string) {
		app := s.signIn("ada", "Mac")
		r := app.webMachine("Dev box")
		_, record, err := app.welcomed(websocket.DialOptions{}).Read(t.Context())
		equal(t, err, nil)
		var list struct{ Machines []namedMachine }
		equal(t, json.Unmarshal(record, &list), nil)
		equal(t, list.Machines[0].Web, want)
		equal(t, strings.Contains(string(record), `"web"`), want != "")

		l := app.lines(list.Machines[0].ID)
		l.send(`{"rec":{"t":"req","id":"1","op":"start","session":"one","folder":"~"}}`)
		l.until(`"id":"1"`, `"ok":true`)
		var env []string
		eventually(t, 20*time.Second, "pi runs", func() bool { env = r.piEnv("one"); return env != nil })
		var got []string
		for _, variable := range env {
			if strings.HasPrefix(variable, "HYPERSPANNER_WEB_ADDRESS") {
				got = append(got, variable)
			}
		}
		if want == "" {
			equal(t, len(got), 0)
		} else {
			equal(t, strings.Join(got, " "), "HYPERSPANNER_WEB_ADDRESS="+want)
		}
	}
	t.Run("with", func(t *testing.T) {
		s := newWebServer(t, "ada")
		check(t, s, "http://{port}--dev-box.apps.localhost:"+s.port())
	})
	t.Run("without", func(t *testing.T) { check(t, newServer(t, "ada"), "") })
}

// piEnv returns the environment of the session's pi, which its commands inherit, or nil if pi does not run.
func (r *realRunner) piEnv(session string) []string {
	files, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, file := range files {
		b, _ := os.ReadFile(file)
		env := strings.Split(string(b), "\x00")
		if slices.Contains(env, "PI_CHAT_ID="+session) && slices.Contains(env, "PI_CHAT_STATE_DIR="+r.state) {
			return env
		}
	}
	return nil
}

func TestWithoutSecondDomain(t *testing.T) {
	s := newServer(t, "ada")
	m := s.signIn("ada", "Mac").addMachine("box")
	b := s.webBrowser()
	equal(t, do(t, b, request(t, "GET", s.web("box", 1)+"/health", nil)).body, "ok\n") // as at any other name
	equal(t, get(t, b, s.url+"/login/web?address=1--box&path=/&state="+strings.Repeat("A", 43)).StatusCode, http.StatusBadRequest)
	if page := s.openPages("ada").open(pathOf(m.id)); regexp.MustCompile(`web server`).MatchString(page.body) {
		t.Errorf("the page has a web address:\n%s", page.body)
	}
}

func TestWebCookieOverHTTPS(t *testing.T) {
	s := newServer(t, "ada")
	s.stop()
	s.env["HYPERSPANNER_PUBLIC_URL"], s.env["HYPERSPANNER_WEB_URL"] = "https://hyperspanner.example", "https://*.apps.example"
	s.start()
	req := request(t, "GET", s.url+"/x", nil, clicked...)
	req.Host = "5173--box.apps.example"
	res := do(t, browser(t), req)
	cookie := res.Header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "__Host-hyperspanner-web-state=") || !strings.HasSuffix(cookie, "; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax") {
		t.Errorf("the cookie is %q", cookie)
	}
	equal(t, strings.HasPrefix(res.location(), "https://hyperspanner.example/login/web?"), true)

	s.sql(`INSERT INTO people (issuer, sub) VALUES ($1, 'ada')`, issuer)
	s.sql(`INSERT INTO machines (owner, name, short_name) SELECT id, 'box', 'box' FROM people`)
	s.sql(`INSERT INTO apps (owner, name, token_hash, browser) SELECT id, 'Firefox', $1, true FROM people`, hash("the-browser"))
	s.sql(`INSERT INTO web_logins SELECT $1, $2, apps.id, machines.id, 5173, now() + interval '1 minute' FROM apps, machines`, hash("the-code"), hash("the-state"))
	req = request(t, "GET", s.url+webLoginPath+"?path=/x&code=the-code", nil, append(clicked, "Cookie", "__Host-hyperspanner-web-state=the-state")...)
	req.Host = "5173--box.apps.example"
	res = do(t, browser(t), req)
	equal(t, res.location(), "https://5173--box.apps.example/x")
	cookie = res.Header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "__Host-hyperspanner-web=") || !strings.HasSuffix(cookie, "; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Lax") {
		t.Errorf("the cookie is %q", cookie)
	}
}

func memoryOf(t *testing.T, pid int) int64 {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	check(t, err)
	pages, err := strconv.ParseInt(strings.Fields(string(b))[1], 10, 64)
	check(t, err)
	return pages * int64(os.Getpagesize())
}
