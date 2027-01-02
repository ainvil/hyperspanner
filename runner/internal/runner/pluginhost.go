package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The plugin host runs the server parts of all plugins of one person, in a container beside the server.
// It is this program in a mode of its own, and connects out to the server, as server/docs/protocol.md says.

// PluginHostToken is the variable with the token. The plugins do not get it.
const PluginHostToken = "HYPERSPANNER_PLUGIN_HOST_TOKEN"

type PluginHostConfig struct {
	Server   string // its public address
	Token    string // gives the plugin host its key, and can be used up
	StateDir string
	Node     string
	Version  string
}

// pluginHost has the programs of the server parts, by the IDs of their plugins.
type pluginHost struct {
	PluginHostConfig
	server   savedServer
	mu       sync.Mutex
	programs map[string]*pluginProgram
	conn     *wire.Conn // nil while the server is not reached
	lost     bool       // a connection has ended since the plugin host began
}

// savedHost is what the plugin host keeps, in plugin-host.json.
type savedHost struct {
	savedServer
	Token string `json:"token"` // the SHA-256 of the token that gave it the key
}

// ServePlugins runs the plugin host until ctx ends.
func ServePlugins(ctx context.Context, c PluginHostConfig) error {
	u, err := wire.ParseAddress(c.Server)
	if err == nil && strings.Trim(u.Path, "/") != "" {
		err = errors.New("it cannot have a path")
	}
	if err != nil {
		return fmt.Errorf("the server's address does not work: %w", err)
	}
	c.Server = u.Scheme + "://" + u.Host
	if c.StateDir, err = filepath.Abs(c.StateDir); err != nil {
		return err
	}
	h := &pluginHost{PluginHostConfig: c, programs: map[string]*pluginProgram{}}
	// What a plugin host before this one has left.
	if err := os.RemoveAll(h.programsDir()); err != nil {
		return err
	}
	s, err := h.join(ctx)
	if err != nil {
		return err
	}
	h.server = s
	h.stayConnected(ctx, s)
	h.endAll()
	return nil
}

func (h *pluginHost) programsDir() string { return filepath.Join(h.StateDir, "programs") }

// join returns the saved key, or exchanges a token that it has not used yet for a new one.
// Without either, it waits until ctx ends: whoever sets the variable starts the plugin host again.
func (h *pluginHost) join(ctx context.Context) (savedServer, error) {
	path := filepath.Join(h.StateDir, "plugin-host.json")
	var saved savedHost
	b, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(b, &saved) != nil {
		err = fmt.Errorf("%s is damaged", path) // without the error, which could quote the key
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return savedServer{}, err
	}
	hash := sha256.Sum256([]byte(h.Token))
	token := hex.EncodeToString(hash[:])
	joined := saved.Key != "" && saved.Address == h.Server
	if joined && (h.Token == "" || token == saved.Token) {
		return saved.savedServer, nil
	}
	for wait := retryFirst; h.Token != ""; wait = min(2*wait, retryMost) {
		key, _, err := exchange(h.Server+"/api/plugin-host/join", h.Token)
		if err == nil {
			saved = savedHost{savedServer{h.Server, key}, token}
			if b, err = json.Marshal(saved); err == nil {
				err = writeFile(path, append(b, '\n')) // with mode 0600
			}
			if err != nil {
				return savedServer{}, fmt.Errorf("could not save the key, so the token is used up: %w", err)
			}
			log.Printf("joined the server %s", h.Server)
			return saved.savedServer, nil
		}
		log.Printf("could not join the server %s: %v", h.Server, err)
		var why *wire.Refusal
		if errors.As(err, &why) && why.Code == "bad_token" {
			break
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return savedServer{}, nil
		}
	}
	if joined {
		return saved.savedServer, nil
	}
	log.Printf("waits for a token: get one on the page %s/plugin-host, set %s to it, and start the plugin host again", h.Server, PluginHostToken)
	<-ctx.Done()
	return savedServer{}, nil
}

// stayConnected keeps the control connection open until ctx ends.
// The programs go on without it, unless the server does not know the key any more: then another plugin host runs them.
func (h *pluginHost) stayConnected(ctx context.Context, s savedServer) {
	wait, last := retryFirst, ""
	for ctx.Err() == nil {
		connected, err := h.control(ctx, s)
		if ctx.Err() != nil {
			return
		}
		if connected {
			wait, last = retryFirst, ""
		}
		pause := wait
		wait = min(2*wait, retryMost)
		switch refusedWith(err) {
		case "unknown_key", "not_allowed":
			h.endAll()
			pause = retryMost
		case "same_key":
			pause = retrySameKey
		}
		if text := err.Error(); text != last {
			log.Printf("not connected to the server %s, and tries again: %s", s.Address, text)
			last = text
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
		}
	}
}

func (h *pluginHost) control(ctx context.Context, s savedServer) (connected bool, err error) {
	conn, err := dial(ctx, dialTimeout, s, "/api/plugin-host/control")
	if err != nil {
		return false, err
	}
	whileOpen, end := context.WithCancel(ctx)
	defer end()
	defer keep(ctx, conn)()
	changed := make(chan struct{}, 1)
	following := make(chan struct{})
	go func() {
		defer close(following)
		h.follow(whileOpen, s, changed)
	}()
	defer func() {
		end()
		<-following // only one at a time changes the programs
	}()
	if err := conn.WriteRecord(map[string]any{"t": "hello", "v": controlVersion, "version": h.Version}); err != nil {
		return false, err
	}
	defer h.reach(nil)
	for {
		var q struct {
			T, ID, Plugin string
			Event         json.RawMessage
		}
		if err := conn.ReadRecord(context.Background(), &q); err != nil {
			return connected, err
		}
		switch q.T {
		case "welcome":
			connected = true
			log.Printf("connected to the server %s", s.Address)
			h.reach(conn)
		case "plugins":
			select {
			case changed <- struct{}{}:
			default: // follow has yet to take the last one, and then reads the newest list
			}
		case "event":
			h.sendEvent(q.Event)
		case "log":
			go h.sendLog(whileOpen, s, q.ID, q.Plugin)
		case "call":
			go h.call(whileOpen, s, q.ID, q.Plugin)
		}
	}
}

// reach takes the connection over which the server hears how the programs are.
func (h *pluginHost) reach(conn *wire.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.conn = conn
	if conn == nil {
		h.lost = true
		return
	}
	for _, p := range h.programs {
		h.tell(p)
		if run, _ := p.running(); run != nil && h.lost {
			run.event(eventsMissed)
		}
	}
}

// tell needs h.mu. The server reads the state again with each new connection, so an error does not matter.
func (h *pluginHost) tell(p *pluginProgram) {
	if h.conn == nil {
		return
	}
	h.conn.WriteRecord(struct {
		T string `json:"t"`
		wire.Program
	}{"program", p.now()})
}

// follow runs what the server lists, each time that changed has a value.
func (h *pluginHost) follow(ctx context.Context, s savedServer, changed <-chan struct{}) {
	for {
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
		for wait := retryFirst; ; wait = min(2*wait, retryMost) {
			err := h.update(ctx, s)
			if err == nil || ctx.Err() != nil {
				break
			}
			log.Printf("could not get the plugins from the server: %v", err)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return
			}
		}
	}
}

// update ends the programs that the server does not list any more, and replaces those with another build.
// The build before goes on until the new one is here.
func (h *pluginHost) update(ctx context.Context, s savedServer) error {
	b, err := fetch(ctx, s, http.MethodGet, "/api/plugin-host/plugins", nil)
	if err != nil {
		return err
	}
	var list struct{ Plugins []wire.Part }
	if err := json.Unmarshal(b, &list); err != nil {
		return err
	}
	h.mu.Lock()
	for id, p := range h.programs {
		if !slices.ContainsFunc(list.Plugins, func(part wire.Part) bool { return part.ID == id }) {
			log.Printf("the plugin %s ends", id)
			p.remove()
			delete(h.programs, id)
		}
	}
	h.mu.Unlock()
	var failed error
	for _, part := range list.Plugins {
		h.mu.Lock()
		p := h.programs[part.ID]
		h.mu.Unlock()
		if p != nil && p.now().Hash == part.Hash {
			continue
		}
		code, err := fetch(ctx, s, http.MethodGet, "/api/plugin-host/plugins/"+url.PathEscape(part.ID)+"/"+url.PathEscape(part.Hash), nil)
		if refusedWith(err) == "no_plugin" {
			continue // it has changed again, which the server tells too
		}
		if err != nil {
			failed = err
			continue
		}
		if p == nil {
			p = h.newProgram(part.ID)
		}
		p.replace(part.Hash, code)
	}
	return failed
}

func (h *pluginHost) newProgram(plugin string) *pluginProgram {
	p := &pluginProgram{
		host: h,
		// Another folder each time, since a removed program can still be ending in the last one.
		dir:    filepath.Join(h.programsDir(), fmt.Sprintf("%s-%d", plugin, time.Now().UnixNano())),
		state:  wire.Program{Plugin: plugin},
		report: h.changed,
	}
	how := launch{command: []string{h.Node}, folder: p.dir}
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, PluginHostToken+"=") {
			how.env = append(how.env, variable)
		}
	}
	p.launch = func() (launch, error) { return how, nil }
	h.mu.Lock()
	defer h.mu.Unlock()
	h.programs[plugin] = p
	return p
}

// changed tells the server of a program's new state, unless the program was removed.
func (h *pluginHost) changed(p *pluginProgram) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.programs[p.state.Plugin] == p {
		h.tell(p)
	}
}

// endAll waits until all programs have ended.
func (h *pluginHost) endAll() {
	h.mu.Lock()
	all := h.programs
	h.programs = map[string]*pluginProgram{}
	h.mu.Unlock()
	for _, p := range all {
		p.remove()
	}
	for _, p := range all {
		<-p.ended
	}
}

// sendLog sends the log of a program that the server has asked for with this ID. It is empty for a plugin that does not run here.
func (h *pluginHost) sendLog(ctx context.Context, s savedServer, id, plugin string) {
	h.mu.Lock()
	p := h.programs[plugin]
	h.mu.Unlock()
	putLog(ctx, s, "/api/plugin-host", id, p)
}

// putLog sends the log that the server has asked for with this ID. It is empty without a program.
func putLog(ctx context.Context, s savedServer, below, id string, p *pluginProgram) {
	text := ""
	if p != nil {
		text = p.log.String()
	}
	putText(ctx, s, below+"/logs/"+url.PathEscape(id), []byte(text))
}

func putText(ctx context.Context, s savedServer, path string, text []byte) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPut, path, "text/plain; charset=utf-8", text)
	if err != nil {
		log.Printf("could not send a log: %v", err)
		return
	}
	res.Body.Close()
}
