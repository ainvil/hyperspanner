package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The server puts a machine to sleep once nothing needs it (server/docs/protocol.md, "Sleep").
// The runner tells it what does.

const (
	needsInterval = time.Second     // between two looks at what needs the machine
	loginInterval = 5 * time.Second // between two looks at the logins
	askLimit      = 5 * time.Second // for the answer of a host or another machine, as the machine is about to sleep
	maxNeeds      = 50              // in a record
	// A record of a client that a host may yet have to read.
	recordLasts = 2 * time.Second
	// How long a runner that has just started tries to hear what became of messages on another machine, which it can wake for that.
	firstContact = 5 * time.Minute
	// wakeTimeout is how long the runner waits for a machine that starts.
	wakeTimeout = 5 * time.Minute
)

// useLasts is how long the person's use of a session counts after the app's last word on it, which comes once a minute.
// It is a variable for the tests, which build the runner with another one.
var useLasts = "90s"

// need is something that needs this machine, so that it does not go to sleep.
type need struct {
	Kind    string `json:"kind"`              // as in the protocol
	Session string `json:"session,omitempty"` // the one that it belongs to
	Text    string `json:"text,omitempty"`
}

// awake is what the runner knows about that beside its other state.
type awake struct {
	// Held for writing while the runner decides whether the machine can go to sleep, so that nothing new begins meanwhile.
	gate   sync.RWMutex
	asleep bool    // the server shuts the machine down now, and nothing new begins
	held   *client // the server's connection while it deletes the machine: nothing new begins for anybody else (deletion.go)

	mu     sync.Mutex           // guards what follows
	doing  map[*need]*client    // the client that asked for it, or nil
	used   map[string]time.Time // when the person used each session last
	record time.Time            // when a client sent a host something last
	typed  time.Time            // when the person typed in a terminal last
	logins int                  // as seen at seenAt, or -1 if nothing says how many there are
	seenAt time.Time
}

var errAsleep = errors.New("this machine goes to sleep now")

// begin notes that the runner works on something, until done is called. It refuses once the machine goes to sleep.
func (r *Runner) begin(n need) (done func(), err error) { return r.beginFor(nil, n) }

// beginFor also begins what the client asks for that holds the machine.
func (r *Runner) beginFor(c *client, n need) (done func(), err error) {
	a := &r.awake
	a.gate.RLock()
	defer a.gate.RUnlock()
	if a.asleep {
		return nil, errAsleep
	}
	if a.held != nil && a.held != c {
		return nil, errDeleting
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.doing == nil {
		a.doing = map[*need]*client{}
	}
	a.doing[&n] = c
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.doing, &n)
	}, nil
}

// passive are the operations that do not keep a machine awake: they change nothing on it, and some last as long as their client.
// For run_start and agent_parts, the host already says that it works, and it starts pi whatever the answer is.
var passive = []string{"run_start", "agent_parts", "list_tools", "hold", "await_message", "list_machines", "get_machine", "list_plugins", "list_projects", "read_project_output", "saved_sessions", "close_saved_sessions", "archived_sessions", "join", "attach", "detach", "attach_terminal", "detach_terminal", "connect_machine"}

// use notes that the person uses a session in an app.
func (r *Runner) use(session string) error {
	if _, ok := r.get(session); !ok {
		return errNoSession
	}
	r.awake.mu.Lock()
	defer r.awake.mu.Unlock()
	if r.awake.used == nil {
		r.awake.used = map[string]time.Time{}
	}
	r.awake.used[session] = time.Now()
	return nil
}

// setAsleep follows the server: it says so as the runner connects, or takes an order back.
func (r *Runner) setAsleep(asleep bool) {
	r.awake.gate.Lock()
	defer r.awake.gate.Unlock()
	r.awake.asleep = asleep
}

// fallAsleep has nothing new begin from now on, unless something needs the machine. It then returns that.
// It has no effect after the end of ctx, with the connection that the order came over: the next one says anew how things stand.
func (r *Runner) fallAsleep(ctx context.Context) []need {
	a := &r.awake
	a.gate.Lock()
	defer a.gate.Unlock()
	needs := r.needs(true)
	a.mu.Lock()
	if time.Since(a.record) < recordLasts {
		needs = append(needs, need{Kind: "operation", Text: "a client's request to a session"})
	}
	a.mu.Unlock()
	// The server wakes the machine by the list, so it must have the last one.
	r.refresh()
	r.mu.Lock()
	if r.version != r.listSent {
		needs = append(needs, need{Kind: "operation", Text: "sending the list of sessions"})
	}
	r.mu.Unlock()
	a.asleep = len(needs) == 0 && ctx.Err() == nil
	return needs
}

// sendNeeds tells the server what needs this machine, now and after each change, until ctx ends.
func (r *Runner) sendNeeds(ctx context.Context, conn *wire.Conn) {
	var last []byte
	for {
		needs := r.needs(false)
		needs = append([]need{}, needs[:min(len(needs), maxNeeds)]...)
		if b, _ := json.Marshal(needs); !bytes.Equal(b, last) {
			if conn.WriteRecord(map[string]any{"t": "needs", "needs": needs}) != nil {
				return // the connection has ended
			}
			last = b
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(needsInterval):
		}
	}
}

// needs returns what needs this machine, in an order that stays the same.
// With `now`, it asks the hosts and the other machines instead of relying on what they have said last.
func (r *Runner) needs(now bool) []need {
	r.mu.Lock()
	var open []string
	for id, s := range r.sessions {
		if !s.archived() {
			open = append(open, id)
		}
	}
	var needs []need
	for id := range r.creating {
		needs = append(needs, need{"operation", id, "create_worktree"})
	}
	r.mu.Unlock()

	hosts := map[string]int{} // the host's pid by session
	var mu sync.Mutex         // guards answers
	var answers []need
	var asking sync.WaitGroup
	for _, id := range open {
		h, running := r.readHost(id)
		if !running {
			continue
		}
		hosts[id] = h.Pid
		if !now || h.Works == nil {
			needs = append(needs, h.needs(id)...)
			continue
		}
		asking.Go(func() {
			found := h.needsNow(id)
			mu.Lock()
			defer mu.Unlock()
			answers = append(answers, found...)
		})
	}
	asking.Wait()
	needs = append(needs, answers...)
	needs = append(needs, r.processes(hosts)...)
	logins := r.logins(now)
	if logins < 0 {
		needs = append(needs, need{Kind: "unknown", Text: "loginctl does not say who is logged in"})
		logins = 0
	}
	needs = append(needs, r.reportsDue(now)...)

	r.projects.mu.Lock()
	if r.projects.due {
		needs = append(needs, setupNeed)
	}
	r.projects.mu.Unlock()

	a := &r.awake
	a.mu.Lock()
	for n := range a.doing {
		if n.Kind == "ssh" { // one connection through the server (ssh.go)
			logins++
			continue
		}
		needs = append(needs, *n)
	}
	if logins > 0 {
		needs = append(needs, need{Kind: "ssh", Text: strconv.Itoa(logins)})
	}
	lasts, err := time.ParseDuration(useLasts)
	if err != nil {
		panic(err) // a wrong build
	}
	for id, at := range a.used {
		if time.Since(at) < lasts {
			needs = append(needs, need{Kind: "use", Session: id})
		} else {
			delete(a.used, id)
		}
	}
	if time.Since(a.typed) < typingLasts {
		needs = append(needs, need{Kind: "terminal"})
	}
	a.mu.Unlock()

	r.updates.mu.Lock()
	if r.updates.running != "" {
		needs = append(needs, need{Kind: "update", Text: r.updates.running})
	}
	r.updates.mu.Unlock()
	slices.SortFunc(needs, func(a, b need) int {
		return strings.Compare(a.Session+"\x00"+a.Kind+"\x00"+a.Text, b.Session+"\x00"+b.Kind+"\x00"+b.Text)
	})
	return slices.Compact(needs)
}

// needs is what the host has written down about itself.
func (h hostFile) needs(id string) (needs []need) {
	if h.Works == nil {
		// Nothing says what it does.
		return []need{{"unknown", id, "its chat host is from before an update: close the session and open it again"}}
	}
	if *h.Works {
		needs = append(needs, need{Kind: "agent", Session: id})
	}
	if h.Subagents > 0 {
		needs = append(needs, need{"subagent", id, strconv.Itoa(h.Subagents)})
	}
	if h.Processes > 0 {
		needs = append(needs, need{"process", id, strconv.Itoa(h.Processes)})
	}
	return needs
}

// needsNow asks the host itself. It answers after the requests that it has got before.
func (h hostFile) needsNow(id string) []need {
	answers := make(chan []need, 1)
	go func() {
		b, err := askHost(h, map[string]any{"op": "needs"}, nil)
		var now hostFile
		if err == nil {
			err = json.Unmarshal(b, &now)
		}
		if err != nil {
			answers <- []need{{"unknown", id, "its chat host does not say what it does"}}
			return
		}
		answers <- now.needs(id)
	}()
	select {
	case needs := <-answers:
		return needs
	case <-time.After(askLimit):
		return []need{{"unknown", id, "its chat host does not answer"}}
	}
}

// process is one that runs in the scope of a session, or of a session's script.
type process struct {
	pid, parent int
	name        string
}

// processes returns the scripts that run, and the processes that a session has left running in the background.
// Such a process has lost its parent, as one that was started with nohup or & has once its shell has ended.
// The host's own children are pi, and the servers and tools that pi runs itself.
// It also returns the commands that run in terminals.
func (r *Runner) processes(hosts map[string]int) (needs []need) {
	for id, all := range r.scopes() {
		if strings.HasSuffix(id, partSuffix) {
			continue // it needs the machine only during a call (machineparts.go)
		}
		if strings.HasSuffix(id, sshScope("")) {
			continue // the connection needs the machine, and what it has left running does not (ssh.go)
		}
		if id == projectsScope {
			needs = append(needs, setupNeed)
			continue
		}
		if terminal, ok := strings.CutSuffix(id, terminalScope("")); ok {
			if t, running := r.readTerminal(terminal); running {
				if command := t.command(all); command != "" {
					needs = append(needs, need{Kind: "terminal", Session: t.Session, Text: command})
				}
			}
			continue
		}
		session, isScript := strings.CutSuffix(id, scriptScope(""))
		if !isScript {
			session, isScript = strings.CutSuffix(id, startScope(""))
		}
		if isScript {
			needs = append(needs, need{Kind: "script", Session: session})
			continue
		}
		for _, p := range all {
			inside := slices.ContainsFunc(all, func(other process) bool { return other.pid == p.parent })
			if p.pid != hosts[id] && !inside {
				needs = append(needs, need{"process", id, p.name})
			}
		}
	}
	return needs
}

// scopes returns the processes in each scope of this runner, by the session's ID, its scriptScope or its startScope, the partScope of a plugin, the terminalScope of a terminal, the sshScope of an sshd, or by projectsScope.
func (r *Runner) scopes() map[string][]process {
	found := map[string][]process{}
	before, after, _ := strings.Cut(r.scope("\x00"), "\x00")
	entries, err := os.ReadDir("/proc")
	if err != nil {
		log.Printf("could not list the processes: %v", err)
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		cgroup, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cgroup"))
		if err != nil {
			continue // it has ended
		}
		for line := range strings.Lines(string(cgroup)) {
			id, ok := strings.CutPrefix(filepath.Base(strings.TrimSpace(line)), before)
			if !ok {
				continue
			}
			if id, ok = strings.CutSuffix(id, after); !ok {
				continue
			}
			if p, ok := readProcess(pid); ok {
				found[id] = append(found[id], p)
			}
			break
		}
	}
	return found
}

// readProcess returns false for a process that has ended.
func readProcess(pid int) (p process, ok bool) {
	name, rest := processStat(pid)
	if len(rest) < 2 || rest[0] == "Z" || rest[0] == "X" {
		return p, false
	}
	parent, err := strconv.Atoi(rest[1])
	return process{pid, parent, name}, err == nil
}

// processStat returns the name of a process, and what follows it in /proc/<pid>/stat.
func processStat(pid int) (name string, rest []string) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	// The name is in brackets, and can have some itself.
	start, end := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
	if err != nil || start < 0 || end < start {
		return "", nil
	}
	return strings.ToValidUTF8(string(b[start+1:end]), "?"), strings.Fields(string(b[end+1:]))
}

// logins returns how many people are logged in through the machine's own sshd, or -1 if nothing says so.
func (r *Runner) logins(now bool) int {
	a := &r.awake
	a.mu.Lock()
	defer a.mu.Unlock()
	if now || time.Since(a.seenAt) >= loginInterval {
		remote, err := remoteLogins()
		a.logins, a.seenAt = remote, time.Now()
		if err != nil {
			a.logins = -1
		}
	}
	return a.logins
}

func remoteLogins() (remote int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), askLimit)
	defer cancel()
	out, err := exec.CommandContext(ctx, "loginctl", "list-sessions", "--no-legend", "--no-pager").Output()
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// A session that has just ended makes this fail.
		about, err := exec.CommandContext(ctx, "loginctl", "show-session", fields[0], "--property=Remote", "--property=State").Output()
		if err != nil && ctx.Err() != nil {
			return 0, ctx.Err()
		}
		// The person has left one that is closing, which only has programs that still run.
		if text := string(about); strings.Contains(text, "Remote=yes") && !strings.Contains(text, "State=closing") {
			remote++
		}
	}
	return remote, nil
}

// reportsDue returns the open sessions that are about to get a report.
func (r *Runner) reportsDue(now bool) (needs []need) {
	type waiting struct {
		from    string
		o       *outbox
		waits   []wait
		sending *report
		refused string
	}
	var all []waiting
	machines := map[string][]wait{}
	r.reporting.Lock()
	for from, o := range r.outboxes {
		if s, ok := r.get(from); !ok || !s.Open {
			continue // it gets its reports once it is open
		}
		all = append(all, waiting{from, o, slices.Clone(o.Waits), o.Sending, o.refused})
		for _, w := range o.Waits {
			if w.Machine == "" || w.ended() {
				continue
			}
			machines[w.Machine] = append(machines[w.Machine], w)
			if since, ok := r.unheard[w.Machine]; ok && time.Since(since) < firstContact {
				needs = append(needs, need{"report", from, w.Machine})
			}
		}
	}
	r.reporting.Unlock()
	for _, x := range all {
		if h, running := r.readHost(x.from); running && !h.takesReports() {
			continue
		}
		if x.sending != nil {
			// Once the host has it, the host says whether it still has work with it.
			if m, _, err := r.whatBecame(x.from, x.sending.ID); err != nil || !m.known || m.End != "" {
				needs = append(needs, need{Kind: "report", Session: x.from})
			}
			continue
		}
		if rep, _ := r.news(x.waits); len(rep.About) > 0 && rep.key() != x.refused {
			needs = append(needs, need{Kind: "report", Session: x.from})
		}
	}
	if now {
		var mu sync.Mutex
		var asking sync.WaitGroup
		for machine, waits := range machines {
			asking.Go(func() {
				if r.hasNews(machine, waits) {
					mu.Lock()
					defer mu.Unlock()
					needs = append(needs, need{Kind: "report", Text: machine})
				}
			})
		}
		asking.Wait()
	}
	return needs
}

// hasNews says whether another machine knows something about these messages that this one has not heard yet.
// It does not wake that machine: what is new there reaches the server with its list, and the server then wakes this one.
func (r *Runner) hasNews(machine string, waits []wait) bool {
	answers := make(chan bool, 1)
	go func() {
		c, err := r.reachMachine(machine, false)
		if err != nil {
			answers <- refusedWith(err) == "" // without a clear answer, this machine stays awake and asks again
			return
		}
		defer c.close()
		for _, w := range waits {
			a, err := c.became(w)
			if err != nil || a.End != nil || a.Session == stateRemoved || len(a.Questions) > w.heardQuestions() {
				answers <- true
				return
			}
		}
		answers <- false
	}()
	select {
	case news := <-answers:
		return news
	case <-time.After(askLimit):
		return true
	}
}

// startMissingHost starts the host of an open session that has none, as after the machine slept, for a message or a report.
func (r *Runner) startMissingHost(id string) error {
	done, err := r.begin(need{"operation", id, "starting its chat host"})
	if err != nil {
		return err
	}
	defer done()
	defer r.lock(id)()
	s, ok := r.get(id)
	if !ok {
		return errNoSession
	}
	if !s.Open {
		return errClosed
	}
	return r.ensureHost(s)
}
