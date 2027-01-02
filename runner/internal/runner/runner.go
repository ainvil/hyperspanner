// Package runner keeps the list of sessions, starts and stops their chat hosts, and passes records
// between the hosts and the apps.
package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// watchInterval is how often the runner reads the hosts' files while an app or the server is connected.
// That also finds a host that crashed, which writes nothing.
const watchInterval = 500 * time.Millisecond

// maxStartedSessions is how many sessions that other sessions started can be open at once. Each plugin can have as many.
const maxStartedSessions = 8

type Config struct {
	StateDir string
	Node     string // runs HostMain
	HostMain string // host/src/main.ts
	Pi       string
	Version  string
	// Releases is ~/.local/share/hyperspanner if this runner is installed there, and otherwise empty.
	// Only an installed runner updates itself.
	Releases string
}

// session is what the runner keeps about a session, in sessions/<id>.json.
// The host's own file has the rest.
type session struct {
	ID        string    `json:"id"`
	Folder    string    `json:"folder"`
	Open      bool      `json:"open"`
	Created   time.Time `json:"created"`
	File      string    `json:"file,omitempty"`      // the agent's file, if the session began as a saved one
	StartedBy *ref      `json:"startedBy,omitempty"` // the session or the plugin that started it, or nil if the person did

	Dir       string            `json:"dir,omitempty"`       // holds the worktrees and what their setup makes, or empty before the first one
	Worktrees []worktree        `json:"worktrees,omitempty"` // oldest first
	Variables map[string]string `json:"variables,omitempty"` // what the script setup has set for the session's commands
	GuardOff  bool              `json:"guardOff,omitempty"`  // the session's agent may edit files in a main checkout

	Archive *archive `json:"archive,omitempty"` // nil unless the session is archived, or one of archiving and restoring has begun and not ended
}

// entry is a session as the apps see it.
type entry struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	// Project is the name of the folder in ~/projects that Folder is or lies in, or empty. The server knows whether that is a project.
	Project string  `json:"project,omitempty"`
	Open    bool    `json:"open"`
	Running bool    `json:"running"`
	Title   *string `json:"title"`
	Phase   *string `json:"phase"`
	File    *string `json:"file"`
	Asks    bool    `json:"asks"`
	// Created orders the sessions of several machines.
	Created   time.Time `json:"created"`
	StartedBy *ref      `json:"startedBy"`
	// Guard says whether the host keeps the agent from editing files in a main checkout.
	Guard bool `json:"guard"`
	// Worktrees are those that are there, oldest first.
	Worktrees []listedWorktree `json:"worktrees"`
	// WaitsFor are the sessions on other machines from which it expects reports.
	// Reports counts what its messages have led to so far that a report says: questions, and ends of runs.
	// With both, the server finds the machines to wake after a change.
	WaitsFor []ref `json:"waitsFor,omitempty"`
	Reports  int   `json:"reports,omitempty"`
	// Runs is for the events that plugins hear of (server/internal/server/events.go). It is nil with an older host.
	Runs *runCounts `json:"runs,omitempty"`
}

type Runner struct {
	Config

	scriptTimeout time.Duration // ends a script of the person's, except for start
	startTimeout  time.Duration // ends the script start, for which pi waits
	oomPolicy     bool          // systemd knows OOMPolicy for a scope

	locks sync.Map // a *sync.Mutex per session ID: one operation at a time
	repos sync.Map // a chan struct{} per main checkout: one session at a time changes the repo

	changing sync.Mutex // held while a session's file is read and written again

	starting sync.Mutex // held while the sessions that others started are counted and one is added

	messages sync.Map // a messagesFile per session ID

	reporting sync.Mutex           // guards outboxes and what is in them
	outboxes  map[string]*outbox   // by the session that gets the reports
	hearing   map[string]bool      // the machines for which hear runs
	unheard   map[string]time.Time // since when this runner tries to reach those that an earlier one waited for

	joining sync.Mutex // guards leave
	leave   func()     // ends the connections to the server, or nil if there is none

	parts    *machineParts
	acts     pluginActs
	updates  updates
	awake    awake
	projects projects

	refreshing sync.Mutex // held while a list is made, so that an older one never replaces a newer one

	mu       sync.Mutex // guards what follows
	sessions map[string]session
	leaving  map[string]string            // stateClosed or stateRemoved, for each session that is being closed or removed
	removed  map[string]removedSession    // the sessions that were removed a moment ago
	creating map[string]*worktreeCreation // the create_worktree that runs, for each session with one
	clients  map[*client]bool
	entries  []entry   // the list of sessions
	archived []session // those that were archived when refresh took entries, so that the server finds each session in one of both
	list     []byte    // the record `sessions` with it
	version  int       // counts the changes of list, and each archived session that was deleted
	listSent int       // the version that the server has

	terminalList    []byte // the record `terminals`
	terminalVersion int    // counts its changes

	server   serverState
	onServer *onServer // nil while there is no connection to the server
}

func socketPath(stateDir string) string {
	return filepath.Join(stateDir, "sockets", "runner.sock")
}

// Serve runs the runner of a state folder.
// It returns only if it fails.
func Serve(c Config) error {
	r := &Runner{Config: c, scriptTimeout: 10 * time.Minute, startTimeout: time.Minute, sessions: map[string]session{}, creating: map[string]*worktreeCreation{}, leaving: map[string]string{}, removed: map[string]removedSession{}, outboxes: map[string]*outbox{}, hearing: map[string]bool{}, unheard: map[string]time.Time{}, clients: map[*client]bool{}}
	r.projects.changed = make(chan struct{}, 1)
	sockets := filepath.Dir(socketPath(c.StateDir))
	if err := os.MkdirAll(sockets, 0o700); err != nil {
		return err
	}
	// Whoever can connect can run commands as this user.
	if err := os.Chmod(sockets, 0o700); err != nil {
		return err
	}

	lock, err := os.OpenFile(filepath.Join(c.StateDir, "runner.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another runner uses %s: %w", c.StateDir, err)
	}
	if err := r.load(); err != nil {
		return err
	}
	if err := r.limitMemory(); err != nil { // before the first script or host starts
		log.Printf("does not limit the memory of the sessions: %v", err)
	}
	r.parts = newMachineParts(r)
	if err := r.parts.clear(); err != nil {
		log.Printf("could not remove what the last runner has left of the plugins: %v", err)
	}
	r.finishArchives()
	r.loadReports()
	r.refresh()

	// The last runner's socket.
	// With the lock, no running one can own it.
	if err := os.Remove(socketPath(c.StateDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", socketPath(c.StateDir))
	if err != nil {
		return err
	}
	defer l.Close()
	log.Printf("listening on %s", l.Addr())
	if err := r.reachSaved(); err != nil {
		log.Printf("does not connect to the server: %v", err) // the Unix socket still works, also for a new join
	}
	go r.watch()
	go r.startHostsOfQueues()
	go r.keepSetUp()
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go r.serveClient(conn, origin{local: true})
	}
}

func (r *Runner) sessionPath(id string) string {
	return filepath.Join(r.StateDir, "sessions", id+".json")
}

func (r *Runner) load() error {
	paths, err := filepath.Glob(filepath.Join(r.StateDir, "sessions", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		var s session
		b, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(b, &s)
		}
		if err == nil && r.sessionPath(s.ID) != path {
			err = errors.New("it names another session")
		}
		if err != nil {
			log.Printf("skipped %s: %v", path, err)
			continue
		}
		r.sessions[s.ID] = s
	}
	return nil
}

// projectFolders returns the full path of ~/projects, and the one without symbolic links if that is another one: pi saves the latter for a session.
func projectFolders() []string {
	dir, err := projectsDir()
	if err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		return []string{dir, real}
	}
	return []string{dir}
}

// projectOf returns the name of the folder in one of the parents that the folder is or lies in, or an empty text.
func projectOf(folder string, parents []string) string {
	for _, parent := range parents {
		if below, ok := strings.CutPrefix(folder, parent+"/"); ok {
			name, _, _ := strings.Cut(below, "/")
			return name
		}
	}
	return ""
}

// watch looks for changes while an app or the server is connected.
func (r *Runner) watch() {
	for range time.Tick(watchInterval) {
		r.mu.Lock()
		watched := len(r.clients) > 0 || r.onServer != nil
		r.mu.Unlock()
		if watched {
			r.refresh()
		}
	}
}

// refresh makes the lists of sessions and terminals anew, and tells every client if one changed.
func (r *Runner) refresh() {
	r.refreshing.Lock()
	defer r.refreshing.Unlock()
	r.mu.Lock()
	sessions, archived := make([]session, 0, len(r.sessions)), []session{}
	for _, s := range r.sessions {
		if s.archived() {
			archived = append(archived, s)
		} else {
			sessions = append(sessions, s)
		}
	}
	r.mu.Unlock()
	slices.SortFunc(sessions, func(a, b session) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	entries := make([]entry, len(sessions))
	projects := projectFolders()
	for i, s := range sessions {
		h, running := r.readHost(s.ID)
		entries[i] = entry{ID: s.ID, Folder: s.Folder, Project: projectOf(s.Folder, projects), Open: s.Open, Running: running, Title: h.Title, File: h.SessionFile, Created: s.Created, StartedBy: s.StartedBy, Guard: !s.GuardOff, Worktrees: s.listedWorktrees()}
		if h.SessionFile == nil && s.File != "" {
			entries[i].File = &s.File
		}
		if running {
			entries[i].Phase = h.Phase
			entries[i].Asks = h.Asks
		} else {
			entries[i].Asks = len(h.Questions) > 0
		}
		if s.Open {
			entries[i].WaitsFor = r.waitsOf(s.ID)
		}
		entries[i].Reports = r.countReports(s.ID, running, len(h.Questions) > 0, s.Open)
		entries[i].Runs = r.countRuns(s.ID, h, running)
	}
	list := record(map[string]any{"t": "sessions", "sessions": entries})
	terminals := r.listTerminals()

	r.mu.Lock()
	defer r.mu.Unlock()
	r.archived = archived
	newSessions, newTerminals := string(list) != string(r.list), string(terminals) != string(r.terminalList)
	if !newSessions && !newTerminals {
		return
	}
	if newSessions {
		r.entries, r.list = entries, list
		r.version++
	}
	if newTerminals {
		r.terminalList = terminals
		r.terminalVersion++
	}
	for c := range r.clients {
		select {
		case c.changed <- struct{}{}:
		default: // it has yet to take the last change, and then sends this one too
		}
	}
}

func (r *Runner) get(id string) (session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	return s, ok
}

func (r *Runner) put(s session) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(r.sessionPath(s.ID), append(b, '\n')); err != nil {
		return err
	}
	r.mu.Lock()
	r.sessions[s.ID] = s
	r.mu.Unlock()
	r.refresh()
	return nil
}

// change changes what the runner keeps about a session.
// The function must replace a list or a map, and not change it: others can read the old one.
func (r *Runner) change(id string, f func(*session)) error {
	r.changing.Lock()
	defer r.changing.Unlock()
	s, ok := r.get(id)
	if !ok {
		return errNoSession
	}
	f(&s)
	return r.put(s)
}

// forget deletes all that the state folder has of a session whose host has ended.
// The sessions that wait for its messages still get their reports.
// The runner's own file goes last: until then, a remove can be repeated.
func (r *Runner) forget(id string) error {
	s, _ := r.get(id)
	if !s.archived() { // archiving has done it
		if err := r.keepForReports(id, false); err != nil {
			return err
		}
	}
	if err := r.removeSessionFiles(id); err != nil {
		return err
	}
	r.messages.Delete(id)
	if err := os.Remove(r.sessionPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sessions, id)
	if s.archived() {
		r.version++ // the server's list has the archived sessions too, and refresh does not look at them
	}
	return nil
}

// lock lets one operation at a time work on a session.
func (r *Runner) lock(id string) (unlock func()) {
	m, _ := r.locks.LoadOrStore(id, &sync.Mutex{})
	m.(*sync.Mutex).Lock()
	return m.(*sync.Mutex).Unlock
}

// An ID is part of file names, of the scope's name and of a socket's path, which has little room.
var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// start makes a session and starts its host.
// If file is not empty, the session goes on in that file of the agent's.
// The app sends it again if it got no answer.
// A repeat makes no second session, and leaves a closed one closed.
// It starts the host of an open one if none runs, since the first start may have been cut off by
// the runner's end.
// If by is not nil, another session or a plugin starts it, and the runner refuses more than maxStartedSessions.
func (r *Runner) start(id, folder, file string, by *ref) error {
	if by != nil && by.Session == "" && by.Plugin == "" {
		return errors.New("`by` has to name the session or the plugin that starts this one")
	}
	folder, err := absFolder(folder)
	if err != nil {
		return err
	}
	defer r.lock(id)()
	if s, ok := r.get(id); ok {
		if s.Folder != folder {
			return fmt.Errorf("this session is in another folder, %s", s.Folder)
		}
		if !s.Open {
			return nil
		}
		return r.ensureHost(s)
	}
	if err := checkFolder(folder); err != nil {
		return err
	}
	if file != "" {
		if _, err := os.Stat(file); err != nil {
			return fmt.Errorf("could not read the saved session: %w", err)
		}
	}
	if _, err := os.Stat(r.hostFilePath(id)); err == nil {
		return errors.New("the new session has the ID of a chat that the runner did not start")
	}
	s := session{ID: id, Folder: folder, Open: true, Created: time.Now().UTC(), File: file, StartedBy: by}
	if err := r.add(s); err != nil {
		return err
	}
	if err := r.startHost(s); err != nil {
		return errors.Join(err, r.forget(id))
	}
	return nil
}

// add puts a new session on the list, unless another session or a plugin starts it and too many of those are open.
func (r *Runner) add(s session) error {
	if s.StartedBy != nil {
		r.starting.Lock()
		defer r.starting.Unlock()
		open := 0
		r.mu.Lock()
		for _, other := range r.sessions {
			if other.Open && other.StartedBy != nil && other.StartedBy.Plugin == s.StartedBy.Plugin {
				open++
			}
		}
		r.mu.Unlock()
		if open >= maxStartedSessions && s.StartedBy.Plugin != "" {
			return fmt.Errorf("%d sessions that this plugin started are open on this machine, which is the limit. Archive one of them first", open)
		}
		if open >= maxStartedSessions {
			return fmt.Errorf("%d sessions that other sessions started are open on this machine, which is the limit. Close one of them first", open)
		}
	}
	return r.put(s)
}

// open starts the host of a session.
// If archiving the session was cut off, or a worktree could not be restored, it first brings back those that are missing.
func (r *Runner) open(id string) (warnings []string, err error) {
	defer r.lock(id)()
	s, ok := r.get(id)
	if !ok {
		return nil, errNoSession
	}
	if s.archived() {
		return nil, errArchived
	}
	if s.Archive != nil && !s.Open { // an open session can have a create_worktree that runs
		if warnings, err = r.bringBackWorktrees(id); err != nil {
			return nil, err
		}
	}
	wasOpen := s.Open
	if err := r.change(id, func(s *session) { s.Open = true }); err != nil {
		return nil, err
	}
	if err := r.ensureHost(s); err != nil {
		return nil, errors.Join(err, r.change(id, func(s *session) { s.Open = wasOpen }))
	}
	return warnings, nil
}

// setGuard turns the guard of the main checkouts on or off for a session.
// Its host reads that in the session's file (host/extension/hyperspanner-worktrees.ts).
func (r *Runner) setGuard(id string, on *bool) error {
	if on == nil {
		return errors.New("set_guard needs `on`, which is true or false")
	}
	defer r.lock(id)()
	return r.change(id, func(s *session) { s.GuardOff = !*on })
}

func (r *Runner) ensureHost(s session) error {
	if _, running := r.readHost(s.ID); running {
		return nil
	}
	return r.startHost(s)
}

func (r *Runner) close(id string) error {
	defer r.lock(id)()
	if _, ok := r.get(id); !ok {
		return errNoSession
	}
	defer r.markLeaving(id, stateClosed)()
	if err := r.stopHost(id); err != nil {
		return err
	}
	if err := r.stopWorktreeCreation(id); err != nil {
		return err
	}
	return r.change(id, func(s *session) { s.Open = false })
}

// remove takes the session off the list.
// Pi's own session file stays, and so do the session's worktrees, which can hold work.
// An archived session's files can be the only ones, so the request has to name the time at which it was archived.
func (r *Runner) remove(id string, archived *time.Time) error {
	defer r.lock(id)()
	s, ok := r.get(id)
	if !ok {
		return nil // a repeat
	}
	switch {
	case s.archived() && archived == nil:
		return errArchived
	case archived != nil && !s.archived():
		return errors.New("this session is not archived any more") // such as after another app has restored it
	case archived != nil && !s.Archive.Time.Equal(*archived):
		return errors.New("this session was restored and archived again, and can have gone on in between")
	}
	defer r.markLeaving(id, stateRemoved)()
	if err := r.stopHost(id); err != nil {
		return err
	}
	if err := r.stopWorktreeCreation(id); err != nil {
		return err
	}
	if s.archived() {
		if err := errors.Join(r.finishArchive(id), r.removeRestored(s)); err != nil {
			return err
		}
	}
	return r.forget(id)
}

// markLeaving notes that a session is being closed or removed.
// Its host ends the run first, and a report on that already has to say why.
func (r *Runner) markLeaving(id, state string) (done func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leaving[id] = state
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.leaving, id)
	}
}

var (
	errBadID     = errors.New("a session's ID has 1 to 40 letters, digits, - and _")
	errNoSession = errors.New("this session is not in the list")
	errClosed    = errors.New("this session is closed")
	errNoHost    = errors.New("the chat host of this session does not run")
	errArchived  = errors.New("this session is archived: restore it first")

	errOnlyPerson = errors.New("only the person can say that work may be lost")
)

// absFolder resolves the folder that a person typed.
func absFolder(folder string) (string, error) {
	if folder == "~" || strings.HasPrefix(folder, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		folder = home + folder[1:]
	}
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("the folder %q is not a full path: it has to start with / or ~/", folder)
	}
	return filepath.Clean(folder), nil
}

// writeFile replaces a file in one step, so that it is never half written.
func writeFile(path string, b []byte) error { return writeFrom(path, bytes.NewReader(b)) }

// writeFrom does the same with what it reads.
func writeFrom(path string, from io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails once the file has its name
	_, err = io.Copy(f, from)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
