package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The runner connects out to the server, as server/docs/protocol.md says.

// controlVersion is the `v` of the runner's hello.
const controlVersion = 7

const (
	// After a lost connection, the runner waits from retryFirst up to retryMost.
	retryFirst = time.Second
	retryMost  = 10 * time.Second
	// retrySameKey is the wait if another runner with the same key is connected, as after a VM was cloned.
	retrySameKey = time.Minute
	dialTimeout  = 10 * time.Second
)

// savedServer is what the runner keeps about its server, in server.json.
type savedServer struct {
	Address string `json:"address"`
	Key     string `json:"key"`
}

// serverState is how the runner stands with its server, for a program on this machine.
type serverState struct {
	Reached bool   `json:"reached"`           // at least once since the runner's start
	Error   string `json:"error,omitempty"`   // why the last try failed or the last connection ended
	Machine string `json:"machine,omitempty"` // the ID that this machine had there last
	Web     string `json:"web,omitempty"`     // the form of its web addresses, such as https://{port}--dev-box.apps.example.com, or empty if the server has none
}

func (r *Runner) noteServer(change func(*serverState)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(&r.server)
}

func (r *Runner) serverPath() string { return serverPath(r.StateDir) }

func serverPath(stateDir string) string { return filepath.Join(stateDir, "server.json") }

// Join has the running runner of the state folder join the server, with the token in the first line of in.
// It returns the machine's name on the server.
func Join(stateDir, address string, in io.Reader) (machine string, err error) {
	token, err := bufio.NewReader(io.LimitReader(in, 4096)).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	// The answer comes after the records that every program gets.
	request := record(map[string]any{"t": "req", "id": "join", "op": "join", "server": address, "token": strings.TrimSpace(token)})
	conn, err := net.Dial("unix", socketPath(stateDir))
	if err != nil {
		return "", fmt.Errorf("the runner does not answer: %w", err)
	}
	defer conn.Close()
	if _, err := conn.Write(request); err != nil {
		return "", err
	}
	conn.(*net.UnixConn).CloseWrite() // the runner still answers, and then ends the connection
	out, err := io.ReadAll(conn)
	if err != nil {
		return "", err
	}
	for line := range bytes.Lines(out) {
		var answer struct {
			Rec struct {
				T     string
				OK    bool
				Error string
				Data  struct{ Machine string }
			}
		}
		if json.Unmarshal(line, &answer) != nil || answer.Rec.T != "res" {
			continue
		}
		if !answer.Rec.OK {
			return "", errors.New(answer.Rec.Error)
		}
		return answer.Rec.Data.Machine, nil
	}
	return "", errors.New("the runner did not answer")
}

// join exchanges the token for a key, and goes over to the server that gave it.
func (r *Runner) join(address, token string) (machine string, err error) {
	r.joining.Lock()
	defer r.joining.Unlock()
	u, err := wire.ParseAddress(address)
	if err == nil && strings.Trim(u.Path, "/") != "" {
		err = errors.New("it cannot have a path")
	}
	if err != nil {
		return "", fmt.Errorf("the server's address does not work: %w", err)
	}
	if token == "" {
		return "", errors.New("the token is missing")
	}
	s := savedServer{Address: u.Scheme + "://" + u.Host}
	s.Key, machine, err = exchange(s.Address+"/api/runner/join", token)
	if err != nil {
		return "", fmt.Errorf("could not join the server: %w", err)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	if err := writeFile(r.serverPath(), append(b, '\n')); err != nil { // with mode 0600
		return "", fmt.Errorf("could not save the key, so the token is used up: %w", err)
	}
	log.Printf("joined the server %s as %q", s.Address, machine)
	r.reach(s)
	return machine, nil
}

// exchange returns the key that the address of the server gives for a token, and the name of its machine.
func exchange(address, token string) (key, machine string, err error) {
	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return "", "", err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: wire.NoRedirect}
	res, err := client.Post(address, "application/json", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", wire.ReadRefusal(res)
	}
	var got struct {
		Key     string
		Machine struct{ Name string }
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&got); err != nil || got.Key == "" {
		return "", "", errors.New("the address does not answer like a server of Hyperspanner")
	}
	return got.Key, got.Machine.Name, nil
}

// readServer reads what the runner keeps about its server. Without one, the error is an os.ErrNotExist.
func readServer(path string) (s savedServer, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil || s.Key == "" {
		return s, fmt.Errorf("%s is damaged", path) // without the error, which could quote the key
	}
	if _, err := wire.ParseAddress(s.Address); err != nil {
		return s, fmt.Errorf("the address in %s: %w", path, err)
	}
	return s, nil
}

// reachSaved connects to the server that the runner has joined before, if there is one.
func (r *Runner) reachSaved() error {
	s, err := readServer(r.serverPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	r.joining.Lock()
	defer r.joining.Unlock()
	r.reach(s)
	return nil
}

// reach connects to a server, and ends all connections to the last one.
// The caller holds r.joining.
func (r *Runner) reach(s savedServer) {
	if r.leave != nil {
		r.leave()
	}
	ctx, leave := context.WithCancel(context.Background())
	r.leave = leave
	go r.stayConnected(ctx, s)
}

// stayConnected keeps the control connection open, until ctx ends or the server says that the machine was removed.
func (r *Runner) stayConnected(ctx context.Context, s savedServer) {
	wait := retryFirst
	var last string
	for {
		connected, err := r.control(ctx, s)
		if ctx.Err() != nil {
			return
		}
		r.noteServer(func(s *serverState) { s.Error = err.Error() })
		if connected {
			wait, last = retryFirst, ""
		}
		pause := wait
		wait = min(2*wait, retryMost)
		switch refusedWith(err) {
		case "removed":
			log.Printf("the machine was removed on the server %s: the runner does not connect again until the next join", s.Address)
			r.parts.endAll()
			return
		case "same_key":
			pause = retrySameKey
		}
		if text := err.Error(); text != last {
			log.Printf("not connected to the server %s, and tries again: %s", s.Address, text)
			last = text
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// refusedWith returns the code with which the server refused or ended a connection, or the empty text.
func refusedWith(err error) string {
	var refusal *wire.Refusal
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	var closed websocket.CloseError
	if errors.As(err, &closed) && closed.Code == wire.CloseRefused {
		return closed.Reason
	}
	return ""
}

func dial(ctx context.Context, limit time.Duration, s savedServer, path string) (*wire.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return wire.Dial(ctx, s.Address+path, s.Key)
}

// signal has whoever reads the channel look again. If they have yet to take the last signal, they see this change too.
func signal(changed chan<- struct{}) {
	select {
	case changed <- struct{}{}:
	default:
	}
}

// control opens the control connection, serves the apps there, sends the sources of the plugins and sets up the projects that the server names, and sends the list of sessions, until it ends.
// The error says why it ended.
func (r *Runner) control(ctx context.Context, s savedServer) (connected bool, err error) {
	conn, err := dial(ctx, dialTimeout, s, "/api/runner/control")
	if err != nil {
		return false, err
	}
	whileOpen, end := context.WithCancel(ctx)
	defer end()
	defer keep(ctx, conn)()
	pluginsChanged, projectsChanged, partsChanged := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
	go sendPlugins(whileOpen, s, pluginsChanged)
	go readAgain(whileOpen, s, "/api/runner/projects", "projects", projectsChanged, func(list wire.MachineProjects) { r.projects.want(s, list) })
	go r.parts.follow(whileOpen, s, partsChanged)
	if err := conn.WriteRecord(map[string]any{"t": "hello", "v": controlVersion, "version": r.Version}); err != nil {
		return false, err
	}
	defer r.parts.reach(conn)()
	orders := make(chan func(), 16)
	defer close(orders)
	go func() {
		for do := range orders {
			do()
		}
	}()
	for {
		var q struct {
			T, ID, App, Folder, Version, SHA256, Plugin, Hash, Key, Project string
			Asleep                                                          bool   // the server shuts the machine down
			Server                                                          bool   // the server itself wants the connection
			Plugins                                                         bool   // the plugin host does
			For                                                             string // what the connection is for, or empty for the runner itself
			Port                                                            int
			Machine                                                         struct { // in the welcome this one, and in a connect the one that asks
				named
				Web string // only in the welcome
			}
		}
		if err := conn.ReadRecord(context.Background(), &q); err != nil {
			return connected, err
		}
		switch q.T {
		case "welcome":
			connected = true
			log.Printf("connected to the server %s", s.Address)
			r.noteServer(func(s *serverState) { *s = serverState{Reached: true, Machine: q.Machine.ID, Web: q.Machine.Web} })
			defer r.setOnServer(&onServer{ctx, s})()
			r.setAsleep(q.Asleep)
			go r.keepListOnServer(whileOpen, s)
			go r.sendNeeds(whileOpen, conn)
			go r.sendSetups(whileOpen, s)
			r.offered(&offer{ctx: whileOpen, conn: conn, server: s.Address, version: q.Version, sha256: q.SHA256})
		case "sleep": // in order with the next, but not in the way of a connect
			orders <- func() {
				needs := r.fallAsleep(whileOpen)
				log.Printf("the server asks whether the machine can sleep: %d reasons against it", len(needs))
				conn.WriteRecord(map[string]any{"t": "sleep", "id": q.ID, "needs": append([]need{}, needs[:min(len(needs), maxNeeds)]...)})
			}
		case "wake":
			orders <- func() { r.setAsleep(false) }
		case "update":
			r.updateAgain()
		case "connect":
			switch q.For {
			case "":
				go r.serveOther(ctx, s, q.ID, origin{app: q.App, machine: q.Machine.named, server: q.Server, plugins: q.Plugins})
			case "port":
				go servePort(ctx, s, conn, q.ID, q.Port)
			case "ssh":
				go r.serveSSH(ctx, s, conn, q.ID, q.Key)
			}
		case "plugins":
			signal(pluginsChanged)
		case "projects":
			signal(projectsChanged)
		case "parts":
			signal(partsChanged)
		case "call":
			go r.parts.answer(whileOpen, s, q.ID, q.Plugin, q.Hash)
		case "log":
			go r.parts.sendLog(whileOpen, s, q.ID, q.Plugin)
		case "output":
			go r.sendOutput(whileOpen, s, q.ID, q.Project)
		case "folder":
			go answerFolder(conn, q.ID, q.Folder)
		}
	}
}

// answerFolder tells the server the full path of a folder, or why the runner cannot use it.
func answerFolder(conn *wire.Conn, id, folder string) {
	answer := map[string]any{"t": "folder", "id": id}
	if path, err := findFolder(folder); err != nil {
		answer["error"] = err.Error()
	} else {
		answer["folder"] = path
	}
	if err := conn.WriteRecord(answer); err != nil {
		log.Printf("could not answer about the folder %q: %v", folder, err)
	}
}

// keep sends pings, and ends the connection with ctx or once the caller calls done.
func keep(ctx context.Context, conn *wire.Conn) (done func()) {
	ctx, done = context.WithCancel(ctx)
	context.AfterFunc(ctx, func() { conn.Close() })
	go func() {
		conn.KeepPinging(ctx)
		done()
	}()
	return done
}

// serveOther opens the connection with this ID, which the server joins to that of an app or of another machine.
func (r *Runner) serveOther(ctx context.Context, s savedServer, id string, from origin) {
	conn, err := dial(ctx, dialTimeout, s, "/api/runner/connect/"+url.PathEscape(id))
	if err != nil {
		log.Printf("could not open a connection for %s: %v", from.who(), err)
		return
	}
	defer keep(ctx, conn)()
	log.Printf("%s connects", from.who())
	r.serveClient(conn, from)
	log.Printf("%s has left", from.who())
}
