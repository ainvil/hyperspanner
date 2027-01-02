package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/ainvil/hyperspanner/internal/dockertest"
	"github.com/ainvil/hyperspanner/internal/programtest"
)

// The tests run the real program against the fake login provider and a PostgreSQL in Docker.
// Each test has a server and a database of its own.
// To make time pass, a test changes the times in the database.

const clientSecret = "the-client-secret"

var (
	program       string // the server
	runnerProgram string
	fakeBackend   string
	issuer        string // of the fake login provider
	postgres      string // the URL of the PostgreSQL, without a database
)

// releaseFiles stand in for the release that the server gives out.
var releaseFiles = map[string]string{
	"install.sh":        "SERVER='@SERVER@' # the app\n",
	"install-runner.sh": "SERVER='@SERVER@' # the runner\n",
	linuxArchive:        "the runner and the chat host",
	macArchive:          strings.Repeat("the app ", 8<<20), // more than waits in the buffers of a connection
}

func TestMain(m *testing.M) {
	if os.Getenv(sshProxyAddress) != "" { // ssh runs this program to reach a machine
		if err := proxySSH(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	code, err := runTests(m)
	if err != nil {
		log.Fatal(err)
	}
	os.Exit(code)
}

func runTests(m *testing.M) (int, error) {
	dir, err := os.MkdirTemp("", "hyperspanner-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	program = filepath.Join(dir, "hyperspanner-server")
	fakeLogin := filepath.Join(dir, "fake-login")
	runnerProgram = filepath.Join(dir, "hyperspanner-runner")
	fakeBackend = filepath.Join(dir, "fake-backend")
	versions := map[string]string{program: "dev", runnerProgram: "another"}
	for out, source := range map[string]string{
		program: "../../cmd/hyperspanner-server", fakeLogin: "../../tests/fake-login", fakeBackend: "../../tests/fake-backend", runnerProgram: "../../../runner/cmd/hyperspanner-runner",
	} {
		// The server calls its backend more often than a real one, a minute without use takes a second, use counts for three, and a machine has five to start. A minute of a script that sets up a project takes three.
		// The machine part of a plugin ends after four seconds without a call, and has less memory, since a test fills it.
		// A runner of another version than the server's, which does not update itself, since it is not installed.
		if text, err := exec.Command("go", "build", "-ldflags", "-X main.version="+versions[out]+" -X github.com/ainvil/hyperspanner/runner/internal/runner.partIdle=4s -X github.com/ainvil/hyperspanner/runner/internal/runner.partMemory=160M -X github.com/ainvil/hyperspanner/server/internal/server.pace=200ms -X github.com/ainvil/hyperspanner/server/internal/server.minute=1s -X github.com/ainvil/hyperspanner/server/internal/server.startLasts=5s -X github.com/ainvil/hyperspanner/runner/internal/runner.useLasts=3s -X github.com/ainvil/hyperspanner/runner/internal/runner.setupMinute=3s", "-o", out, source).CombinedOutput(); err != nil {
			return 0, fmt.Errorf("go build %s: %w\n%s", source, err, text)
		}
	}

	release := filepath.Join(dir, "release")
	if err := os.Mkdir(release, 0o700); err != nil {
		return 0, err
	}
	for name, text := range releaseFiles {
		if err := os.WriteFile(filepath.Join(release, name), []byte(text), 0o600); err != nil {
			return 0, err
		}
	}

	login := programtest.Bind(exec.Command(fakeLogin, "--client-secret", clientSecret))
	login.Stderr = os.Stderr
	stdout, err := login.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := login.Start(); err != nil {
		return 0, err
	}
	defer login.Wait()
	defer login.Process.Kill()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		return 0, err
	}
	issuer = strings.TrimSpace(line)

	stop, err := startPostgres()
	if err != nil {
		return 0, err
	}
	defer stop()
	return m.Run(), nil
}

func startPostgres() (stop func(), err error) {
	password := rand.Text()
	container, stop, err := dockertest.Start([]string{"POSTGRES_PASSWORD=" + password},
		[]string{"--publish", "127.0.0.1::5432", "--tmpfs", "/var/lib/postgresql/data", "--env", "POSTGRES_PASSWORD"}, "postgres:17-alpine", "postgres", "-c", "fsync=off")
	if err != nil {
		return nil, fmt.Errorf("the tests need Docker for a PostgreSQL: %w", err)
	}
	address, err := exec.Command("docker", "port", container, "5432/tcp").Output()
	if err != nil {
		stop()
		return nil, err
	}
	postgres = "postgres://postgres:" + password + "@" + strings.TrimSpace(string(address))
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		db, err := pgx.Connect(context.Background(), postgres)
		if err == nil {
			db.Close(context.Background())
			return stop, nil
		}
		if time.Now().After(deadline) {
			stop()
			return nil, err
		}
	}
}

// testServer is a running server with a database of its own.
type testServer struct {
	t    *testing.T
	url  string // as the tests reach it
	env  map[string]string
	db   *pgx.Conn
	log  *safeBuffer
	proc *exec.Cmd
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// newServer starts a server on which the people with these `sub`s can sign in.
func newServer(t *testing.T, allowed string) *testServer {
	t.Helper()
	return newServerWith(t, allowed, nil)
}

// newServerWith also gives the server these variables.
func newServerWith(t *testing.T, allowed string, more map[string]string) *testServer {
	t.Helper()
	t.Parallel()
	ctx := context.Background()
	name := "test_" + strings.ToLower(rand.Text())
	admin, err := pgx.Connect(ctx, postgres)
	check(t, err)
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	check(t, err)
	db, err := pgx.Connect(ctx, postgres+"/"+name)
	check(t, err)
	t.Cleanup(func() { db.Close(ctx) })

	listen := fmt.Sprintf("127.0.0.1:%d", ownPort(t))
	s := &testServer{t: t, url: "http://" + listen, db: db, log: &safeBuffer{}, env: map[string]string{
		"HYPERSPANNER_LISTEN":             listen,
		"HYPERSPANNER_PUBLIC_URL":         "http://" + listen,
		"HYPERSPANNER_DATABASE_URL":       postgres + "/" + name,
		"HYPERSPANNER_OIDC_ISSUER":        issuer,
		"HYPERSPANNER_OIDC_CLIENT_ID":     "hyperspanner",
		"HYPERSPANNER_OIDC_CLIENT_SECRET": clientSecret,
		"HYPERSPANNER_OIDC_SCOPES":        "openid",
		"HYPERSPANNER_ALLOWED_SUBS":       allowed,
	}}
	maps.Copy(s.env, more)
	t.Cleanup(func() {
		s.stop()
		if t.Failed() {
			t.Logf("the server's log:\n%s", s.log)
		}
	})
	s.start()
	return s
}

// ownPort returns a port of 127.0.0.1 on which a program of this test can listen, and listen again after a restart.
// On Linux, a socket holds the port without listening on it until the test ends, so nobody who asks for a free port gets it.
// The program can still listen there, since Go sets SO_REUSEADDR on its sockets, as this one does.
func ownPort(t *testing.T) int {
	t.Helper()
	syscall.ForkLock.RLock()
	socket, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(socket)
	}
	syscall.ForkLock.RUnlock()
	check(t, err)
	release := func() { syscall.Close(socket) }
	if runtime.GOOS == "linux" {
		t.Cleanup(release)
	} else {
		defer release() // another program can take the port, but this one could not listen beside the socket
	}
	check(t, syscall.SetsockoptInt(socket, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1))
	check(t, syscall.Bind(socket, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}))
	address, err := syscall.Getsockname(socket)
	check(t, err)
	return address.(*syscall.SockaddrInet4).Port
}

func (s *testServer) start() {
	s.t.Helper()
	s.proc = programtest.Bind(exec.Command(program))
	s.proc.Stderr = s.log
	for name, value := range s.env {
		s.proc.Env = append(s.proc.Env, name+"="+value)
	}
	check(s.t, s.proc.Start())
	eventually(s.t, 10*time.Second, "the server is healthy", func() bool {
		res, err := http.Get(s.url + "/health")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
}

func (s *testServer) stop() {
	if s.proc != nil {
		s.proc.Process.Signal(syscall.SIGTERM)
		s.proc.Wait()
		s.proc = nil
	}
}

// sql changes the database behind the server's back.
func (s *testServer) sql(query string, args ...any) {
	s.t.Helper()
	_, err := s.db.Exec(context.Background(), query, args...)
	check(s.t, err)
}

// browser is a person's browser, which stops at each redirect.
func browser(t *testing.T) *http.Client {
	jar, err := cookiejar.New(nil)
	check(t, err)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// reply is an answer whose body has been read.
type reply struct {
	*http.Response
	body string
}

func (r reply) location() string { return r.Header.Get("Location") }

func do(t *testing.T, client *http.Client, req *http.Request) reply {
	t.Helper()
	res, err := client.Do(req)
	check(t, err)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	check(t, err)
	return reply{res, string(body)}
}

func get(t *testing.T, client *http.Client, address string) reply {
	t.Helper()
	req, err := http.NewRequest("GET", address, nil)
	check(t, err)
	return do(t, client, req)
}

func post(t *testing.T, client *http.Client, address string, form url.Values) reply {
	t.Helper()
	req, err := http.NewRequest("POST", address, strings.NewReader(form.Encode()))
	check(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return do(t, client, req)
}

func (s *testServer) loginAddress(verifier, name string) string {
	return s.url + "/login?" + url.Values{
		"name": {name}, "code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)},
	}.Encode()
}

// toConfirm goes from the login page through the provider, and returns the server's answer to the callback.
func (s *testServer) toConfirm(person *http.Client, sub, verifier, name string) reply {
	s.t.Helper()
	toProvider := get(s.t, person, s.loginAddress(verifier, name))
	equal(s.t, toProvider.StatusCode, http.StatusSeeOther)
	back := post(s.t, person, toProvider.location(), url.Values{"sub": {sub}})
	equal(s.t, back.StatusCode, http.StatusSeeOther)
	return get(s.t, person, back.location())
}

var secretField = regexp.MustCompile(`name="secret" value="([^"]+)"`)

func pageSecret(t *testing.T, page reply) string {
	t.Helper()
	match := secretField.FindStringSubmatch(page.body)
	if match == nil {
		t.Fatalf("the page has no form (%d):\n%s", page.StatusCode, page.body)
	}
	return html.UnescapeString(match[1])
}

// appCode goes through the whole sign-in in the browser, and returns the app's code.
func (s *testServer) appCode(sub, verifier, name string) string {
	s.t.Helper()
	person := browser(s.t)
	page := s.toConfirm(person, sub, verifier, name)
	equal(s.t, page.StatusCode, http.StatusOK)
	toApp := post(s.t, person, s.url+"/login/confirm", url.Values{"secret": {pageSecret(s.t, page)}})
	return codeOnPage(s.t, toApp)
}

// codeOnPage returns the app's code from the last page, which opens the app by itself and has a link to it.
func codeOnPage(t *testing.T, page reply) string {
	t.Helper()
	equal(t, page.StatusCode, http.StatusOK)
	address, ok := strings.CutPrefix(page.Header.Get("Refresh"), "0; url=")
	code, isApp := strings.CutPrefix(address, "hyperspanner://signin?code=")
	if !ok || !isApp || !strings.Contains(page.body, `<a href="`+address+`">`) {
		t.Fatalf("the page goes to %q:\n%s", address, page.body)
	}
	return code
}

func (s *testServer) exchange(code, verifier string) reply {
	s.t.Helper()
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": verifier})
	req, err := http.NewRequest("POST", s.url+"/login/token", bytes.NewReader(body))
	check(s.t, err)
	return do(s.t, http.DefaultClient, req)
}

type testApp struct {
	s     *testServer
	id    string
	token string
}

// signIn signs in an app of this person.
func (s *testServer) signIn(sub, name string) testApp {
	s.t.Helper()
	verifier := oauth2.GenerateVerifier()
	res := s.exchange(s.appCode(sub, verifier, name), verifier)
	equal(s.t, res.StatusCode, http.StatusOK)
	var got struct {
		Token string
		App   App
	}
	check(s.t, json.Unmarshal([]byte(res.body), &got))
	equal(s.t, got.App.Name, name)
	return testApp{s, got.App.ID, got.Token}
}

func (a testApp) call(method, path string, body ...string) reply {
	a.s.t.Helper()
	req, err := http.NewRequest(method, a.s.url+path, strings.NewReader(strings.Join(body, "")))
	check(a.s.t, err)
	req.Header.Set("Authorization", "Bearer "+a.token)
	return do(a.s.t, http.DefaultClient, req)
}

// refusedWith returns the code of a refusal, or the empty text.
func (r reply) refusedWith() string {
	var got struct{ Code string }
	json.Unmarshal([]byte(r.body), &got)
	return got.Code
}

const controlPath = "/api/app/control"

func (a testApp) dial(opts websocket.DialOptions) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	opts.HTTPHeader = http.Header{"Authorization": {"Bearer " + a.token}}
	return websocket.Dial(ctx, a.s.url+controlPath, &opts)
}

// connect opens a control connection, and reads the welcome and the first lists of machines, plugins and projects.
func (a testApp) connect(opts websocket.DialOptions) *websocket.Conn {
	a.s.t.Helper()
	conn := a.welcomed(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, list := range []string{"machines", "plugins", "projects", "requests", "project_requests"} {
		_, record, err := conn.Read(ctx)
		check(a.s.t, err)
		equal(a.s.t, strings.HasPrefix(string(record), `{"`+list+`":[`), true)
	}
	return conn
}

// welcomed opens a control connection and reads the welcome.
func (a testApp) welcomed(opts websocket.DialOptions) *websocket.Conn {
	a.s.t.Helper()
	conn, _, err := a.dial(opts)
	check(a.s.t, err)
	a.s.t.Cleanup(func() { conn.CloseNow() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, record, err := conn.Read(ctx)
	check(a.s.t, err)
	equal(a.s.t, string(record), `{"t":"welcome","v":1,"version":"dev"}`+"\n")
	return conn
}

// connectDeaf opens a control connection that answers neither a ping nor the end of the connection.
func (a testApp) connectDeaf() net.Conn {
	a.s.t.Helper()
	return a.connectDeafTo(controlPath)
}

func (a testApp) connectDeafTo(path string) net.Conn {
	a.s.t.Helper()
	address := strings.TrimPrefix(a.s.url, "http://")
	conn, err := net.Dial("tcp", address)
	check(a.s.t, err)
	a.s.t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", path, address, a.token)
	head := make([]byte, 12)
	_, err = io.ReadFull(conn, head)
	check(a.s.t, err)
	equal(a.s.t, string(head), "HTTP/1.1 101")
	return conn
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func eventually(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not within %v: %s", within, what)
		}
	}
}
