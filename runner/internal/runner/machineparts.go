package runner

import (
	"context"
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

// The machine parts of the person's plugins run here, each in a Node process of its own, as server/docs/protocol.md says.
// A process starts with the first call, and ends some time after the last one. If it has failed, the next call starts another one.

// These are variables for the tests, which build the runner with others.
var (
	// partMemory is how much a machine part can use, with the programs that it starts.
	partMemory = "512M"
	// partIdle is how long a machine part goes on without a call.
	partIdle = "10m"
)

// machineParts has the programs of the machine parts that were called, by the IDs of their plugins.
type machineParts struct {
	r        *Runner
	mu       sync.Mutex // guards what follows
	programs map[string]*machinePart
	changed  chan struct{} // is closed after a change of any state
	conn     *wire.Conn    // to the server, or nil
}

type machinePart struct {
	*pluginProgram
	// Held while the program is started, or ended from outside. The next are guarded by it.
	starting sync.Mutex
	calls    int       // that run
	last     time.Time // when the last one ended
	gone     bool      // the plugin has no machine part any more
}

func newMachineParts(r *Runner) *machineParts {
	return &machineParts{r: r, programs: map[string]*machinePart{}, changed: make(chan struct{})}
}

// partSuffix is for the scope of a machine part. No ID of a session has a dot.
const partSuffix = ".plugin"

// partScope stands for the session's ID in the name of that scope.
func partScope(plugin string) string { return plugin + partSuffix }

func (m *machineParts) programsDir() string { return filepath.Join(m.r.StateDir, "programs") }

// clear ends and removes what a runner before this one has left. It does not touch what the parts keep for themselves.
func (m *machineParts) clear() error {
	return errors.Join(m.r.stopScope("*"+partSuffix), os.RemoveAll(m.programsDir()))
}

// reach takes the connection over which the updates go to the server, until the caller calls done.
func (m *machineParts) reach(conn *wire.Conn) (done func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conn = conn
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.conn == conn { // and not that of a server that the machine has joined since
			m.conn = nil
		}
	}
}

// get returns nil for a plugin whose machine part nobody has called yet.
func (m *machineParts) get(plugin string) *machinePart {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.programs[plugin]
}

// part also makes one.
func (m *machineParts) part(plugin string) *machinePart {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.programs[plugin]; p != nil {
		return p
	}
	ended := make(chan struct{})
	close(ended)
	p := &machinePart{pluginProgram: &pluginProgram{
		host:    m,
		dir:     filepath.Join(m.programsDir(), plugin),
		launch:  func() (launch, error) { return m.launch(plugin) },
		limited: true,
		left: func() {
			if err := m.r.stopScope(partScope(plugin)); err != nil {
				log.Print(err)
			}
		},
		once:   true,
		report: func(*pluginProgram) { m.tell() },
		end:    func() {},
		ended:  ended,
		state:  wire.Program{Plugin: plugin},
	}}
	m.programs[plugin] = p
	return p
}

func (m *machineParts) tell() {
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *machineParts) nextChange() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changed
}

// launch has the program run in the slice of the sessions, as a program that ends before pi and the chat hosts do.
func (m *machineParts) launch(plugin string) (how launch, err error) {
	if how.env, err = loginEnv(); err != nil {
		return how, err
	}
	how.folder = filepath.Join(m.r.StateDir, "plugins", plugin)
	if err := os.MkdirAll(how.folder, 0o700); err != nil {
		return how, err
	}
	// If a program that the part has started uses too much, Linux can end that one alone, and the part hears of it.
	scope := m.r.runInScope(m.r.scope(partScope(plugin)), theOthersGoOn, "MemoryMax="+partMemory, "MemorySwapMax=0")
	how.command = slices.Concat(scope, endFirst, []string{m.r.Node})
	return how, nil
}

// answer answers a call that the server has told of. The hash names the build that has to answer.
func (m *machineParts) answer(ctx context.Context, s savedServer, id, plugin, hash string) {
	answerCall(ctx, s, "/api/runner", id, plugin, func(ctx context.Context, q wire.Call) *programRecord {
		done, err := m.r.begin(need{Kind: "plugin", Text: plugin})
		if err != nil {
			return &programRecord{Error: err.Error()}
		}
		defer done()
		for ctx.Err() == nil {
			if p := m.part(plugin); p.begin() {
				defer m.end(p)
				run, err := m.running(ctx, s, p, hash)
				if err != nil {
					return &programRecord{Error: err.Error()}
				}
				return run.call(ctx, id, q)
			}
		}
		return nil
	})
}

// begin keeps the program from ending as one that nobody calls. It returns false if the plugin has lost its machine part.
func (p *machinePart) begin() bool {
	p.starting.Lock()
	defer p.starting.Unlock()
	if p.gone {
		return false
	}
	p.calls++
	return true
}

func (m *machineParts) end(p *machinePart) {
	idle, err := time.ParseDuration(partIdle)
	if err != nil {
		panic(err) // a wrong build
	}
	p.starting.Lock()
	defer p.starting.Unlock()
	p.calls--
	p.last = time.Now()
	time.AfterFunc(idle, func() {
		p.starting.Lock()
		defer p.starting.Unlock()
		state := p.now() // one that starts can hang there
		if p.calls == 0 && time.Since(p.last) >= idle && (state.State == wire.ProgramRuns || state.State == wire.ProgramStarts) {
			log.Printf("the plugin %s ends, since nobody calls it", state.Plugin)
			p.stop()
		}
	})
}

// stop waits until the program has ended. The caller holds p.starting.
func (p *machinePart) stop() {
	p.pluginProgram.end()
	<-p.ended
	p.set("", "", "")
}

// running returns the run of this build, and starts one if there is none.
func (m *machineParts) running(ctx context.Context, s savedServer, p *machinePart, hash string) (*programRun, error) {
	for waited := false; ; {
		changed := m.nextChange()
		run, state := p.running()
		switch {
		case state.Hash == hash && state.State == wire.ProgramStarts:
			waited = true
		case state.Hash == hash && state.State == wire.ProgramRuns:
			if run != nil {
				return run, nil
			} // else it is ending
		case state.Hash == hash && state.State == wire.ProgramFailed && waited:
			return nil, errors.New("This part of the plugin could not start: " + state.Error)
		default:
			if err := m.start(ctx, s, p, state, hash); err != nil {
				return nil, err
			}
			waited = true
			continue
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// start has this build replace the one before, unless the state has changed since the caller has looked.
func (m *machineParts) start(ctx context.Context, s savedServer, p *machinePart, seen wire.Program, hash string) error {
	p.starting.Lock()
	defer p.starting.Unlock()
	if p.gone {
		return errors.New("The plugin has no machine part any more.")
	}
	if p.now() != seen {
		return nil
	}
	code, err := fetch(ctx, s, http.MethodGet, "/api/runner/parts/"+url.PathEscape(p.state.Plugin)+"/"+url.PathEscape(hash), nil)
	if refusedWith(err) == "no_plugin" {
		return errors.New("The plugin has just changed. Call it again.")
	}
	if err != nil {
		return fmt.Errorf("The machine could not get this part of the plugin: %w", err)
	}
	p.replace(hash, code)
	return nil
}

// follow ends the programs that the server does not list any more, each time that changed has a value, until ctx ends.
func (m *machineParts) follow(ctx context.Context, s savedServer, changed <-chan struct{}) {
	for {
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
		m.mu.Lock()
		all := make([]*machinePart, 0, len(m.programs))
		for _, p := range m.programs {
			all = append(all, p)
		}
		m.mu.Unlock()
		var checks sync.WaitGroup
		for _, p := range all {
			checks.Go(func() {
				for wait := retryFirst; ; wait = min(2*wait, retryMost) {
					err := m.check(ctx, s, p)
					if err == nil || ctx.Err() != nil {
						return
					}
					log.Printf("could not get the plugins from the server: %v", err)
					select {
					case <-time.After(wait):
					case <-ctx.Done():
						return
					}
				}
			})
		}
		checks.Wait()
	}
}

func listParts(ctx context.Context, s savedServer, path string) ([]wire.Part, error) {
	b, err := fetch(ctx, s, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var list struct{ Parts []wire.Part }
	err = json.Unmarshal(b, &list)
	return list.Parts, err
}

// check ends the program if the server has another build or none.
// It asks the server while no call can start a build, which could otherwise be newer than the answer.
func (m *machineParts) check(ctx context.Context, s savedServer, p *machinePart) error {
	p.starting.Lock()
	defer p.starting.Unlock()
	parts, err := listParts(ctx, s, "/api/runner/parts")
	if err != nil {
		return err
	}
	state := p.now()
	at := slices.IndexFunc(parts, func(part wire.Part) bool { return part.ID == state.Plugin })
	switch {
	case at < 0:
		m.remove(p)
	case state.Hash != "" && state.Hash != parts[at].Hash:
		p.stop()
	}
	return nil
}

// remove also deletes the build, and not what the part keeps for itself. The caller holds p.starting.
func (m *machineParts) remove(p *machinePart) {
	p.stop()
	if p.gone {
		return
	}
	p.gone = true
	if err := os.RemoveAll(p.dir); err != nil {
		log.Printf("could not delete the folder of a plugin: %v", err)
	}
	m.mu.Lock()
	delete(m.programs, p.state.Plugin)
	m.mu.Unlock()
}

// endAll is for a machine that the server does not know any more.
func (m *machineParts) endAll() {
	m.mu.Lock()
	all := m.programs
	m.programs = map[string]*machinePart{}
	m.mu.Unlock()
	for _, p := range all {
		p.starting.Lock()
		m.remove(p)
		p.starting.Unlock()
	}
}

// sendLog sends the log that the server has asked for with this ID. It is empty if nobody has called the part since the runner's start.
func (m *machineParts) sendLog(ctx context.Context, s savedServer, id, plugin string) {
	var program *pluginProgram
	if p := m.get(plugin); p != nil {
		program = p.pluginProgram
	}
	putLog(ctx, s, "/api/runner", id, program)
}

func (m *machineParts) sendUpdate(plugin string, value json.RawMessage) {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil {
		return
	}
	if b, err := wire.JSONWith(map[string]string{"t": "plugin_update", "plugin": plugin}, "value", value); err == nil {
		conn.WriteLongJSON(b)
	}
}

func (m *machineParts) ask(ctx context.Context, plugin string, q programRecord) (json.RawMessage, error) {
	if q.Op == "identity" {
		token, err := Identity(m.r.StateDir, q.Key)
		if err != nil {
			return nil, err
		}
		return json.Marshal(token)
	}
	if isAboutSessions(q.Op) {
		at := m.r.place()
		if at == nil {
			return nil, errNotOnServer
		}
		m.r.mu.Lock()
		self := m.r.server.Machine
		m.r.mu.Unlock()
		return sessionsFrom{server: at.server, below: "/api/runner", self: self, runner: m.r}.ask(ctx, plugin, q)
	}
	if strings.HasPrefix(q.Op, "store_") {
		return nil, errors.New("Only the server part of a plugin has a store. A machine part has its working directory.")
	}
	if q.Op == "machine_call" {
		return nil, errors.New("Only the app part and the server part of a plugin can call a machine part.")
	}
	return nil, fmt.Errorf("the runner does not know %q", q.Op)
}
