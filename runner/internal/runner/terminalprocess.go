package runner

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	ossignal "os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// A terminal process holds one terminal: the person's shell, the last part of its output, and the connections of those
// who show it (docs/protocol.md, "Terminals"). It goes on without the runner, and nothing of its output is on a disk.

const (
	// keptOutput is how much of the end of the output a client gets at first, if there was so much. It can be up to twice as much.
	keptOutput = 256 << 10
	// outputWindow is how much output of a terminal a client can have that it has not acknowledged.
	// The chats on the same connection wait for no more than that of each terminal that the client shows.
	outputWindow = 128 << 10
	outputPiece  = 32 << 10 // in a record
	// A program that prints without an end gets this far in each pause. So neither takes a processor of its own.
	outputBurst = 256 << 10
	outputPause = 10 * time.Millisecond
	// longSequence is more than a control sequence that changes modes has.
	longSequence = 64
	// maxWaitingInput is how much can wait for a program that does not read.
	maxWaitingInput = 1 << 20
	// The clients have this long to read the end of the output.
	lastOutput = time.Second
	// The shell has this long to end after the terminal was closed.
	hangupTimeout = time.Second
)

// terminalFile is what a terminal process writes down about itself, in terminals/<id>.json.
type terminalFile struct {
	ID      string    `json:"id"`
	Folder  string    `json:"folder"`
	Session string    `json:"session,omitempty"` // the one from which the person opened it
	Created time.Time `json:"created"`
	Pid     int       `json:"pid"`
	Shell   int       `json:"shell"` // the shell's pid
	// Started are the processes that were there when the person first pressed Enter.
	// The start files have started them, and zsh makes them look like jobs of the person.
	// Before that, it is missing.
	Started []int `json:"started,omitempty"`
}

func terminalPath(stateDir, id string) string {
	return filepath.Join(stateDir, "terminals", id+".json")
}

func terminalSocket(stateDir, id string) string {
	return filepath.Join(stateDir, "terminals", id+".sock")
}

type terminal struct {
	stateDir string
	pty      *os.File
	input    chan struct{} // there is new input

	mu      sync.Mutex // guards what follows
	changed *sync.Cond
	file    terminalFile
	waiting []byte        // the input that the program has not taken yet
	output  []byte        // the last part of it
	start   int64         // the place of its first byte in the whole output
	modes   terminalModes // those at start
	acked   int64         // up to here, a client has shown the output
	sent    int64         // up to here, a client has shown the output, or one that is still there has got it
	size    terminalSize
	viewers map[*viewer]bool
	ended   bool // no more output comes
}

type terminalSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

func (s terminalSize) window() *pty.Winsize { return &pty.Winsize{Cols: s.Cols, Rows: s.Rows} }

// viewer is a connection of a client that shows the terminal.
type viewer struct {
	conn    net.Conn
	at      int64 // the place in the output of what it gets next, or -1 at first
	unacked int
	size    terminalSize // the one that it knows
	gone    bool
}

// ServeTerminal runs the shell in the current folder until it ends, or until the process gets a SIGTERM.
func ServeTerminal(stateDir, id, session string, cols, rows uint16) error {
	folder, err := os.Getwd()
	if err != nil {
		return err
	}
	stop := make(chan os.Signal, 1)
	ossignal.Notify(stop, syscall.SIGTERM)
	// The runner reads the error output, and can end first. To ignore the signal would have the shell and its programs ignore it too.
	ossignal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	t := &terminal{stateDir: stateDir, input: make(chan struct{}, 1), size: terminalSize{cmp.Or(cols, 80), cmp.Or(rows, 24)}, viewers: map[*viewer]bool{}, modes: terminalModes{}}
	t.changed = sync.NewCond(&t.mu)
	os.Remove(terminalSocket(stateDir, id)) // that of an earlier process, which was killed
	l, err := net.Listen("unix", terminalSocket(stateDir, id))
	if err != nil {
		return err
	}
	defer l.Close()

	shell := exec.Command(endFirst[0], append(slices.Clone(endFirst[1:]), userShell(), "-l")...)
	shell.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	if t.pty, err = pty.StartWithSize(shell, t.size.window()); err != nil {
		return fmt.Errorf("could not start the shell %s: %w", userShell(), err)
	}
	exited := make(chan struct{})
	go func() {
		shell.Wait()
		close(exited)
	}()
	t.file = terminalFile{ID: id, Folder: folder, Session: session, Created: time.Now().UTC(), Pid: os.Getpid(), Shell: shell.Process.Pid}
	if err := t.writeDown(); err != nil { // from now on, the runner knows the terminal
		return err
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go t.serve(conn)
		}
	}()
	go t.passInput()
	read := make(chan struct{})
	go func() {
		t.readOutput()
		close(read)
	}()

	select {
	case <-exited:
		// A program in the background can hold the terminal open.
		select {
		case <-read:
		case <-time.After(10 * outputPause):
		}
		t.end()
		t.awaitViewers()
	case <-stop:
		t.end()
		// What Linux does at the end of a terminal.
		group, front := foreground(t.file.Shell)
		for _, g := range []int{group, front} {
			if g > 0 {
				syscall.Kill(-g, syscall.SIGHUP)
				syscall.Kill(-g, syscall.SIGCONT)
			}
		}
		select {
		case <-exited:
		case <-time.After(hangupTimeout):
		}
	}
	// First the file, so that a client that loses its connection finds the terminal gone.
	err = os.Remove(terminalPath(stateDir, id))
	l.Close() // this deletes the socket
	t.mu.Lock()
	for v := range t.viewers {
		v.conn.Close()
	}
	t.mu.Unlock()
	return endOwnScope(err)
}

// endOwnScope ends what the shell has left behind, and this process.
func endOwnScope(err error) error {
	scope, readErr := ownCgroup()
	if readErr != nil || !strings.HasSuffix(scope, terminalScope("")+".scope") {
		return err // nothing of it is the terminal's
	}
	// Systemd does it, since this process ends too.
	out, stopErr := exec.Command("systemctl", "--user", "stop", "--no-block", filepath.Base(scope)).CombinedOutput()
	if stopErr != nil {
		return fmt.Errorf("could not end the rest of the terminal: %w: %s", stopErr, tail(out))
	}
	return err
}

// ownCgroup returns the path of this process's cgroup below /sys/fs/cgroup.
func ownCgroup() (string, error) {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(b)) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return path, nil
		}
	}
	return "", errors.New("this process is in no cgroup of version 2")
}

// writeDown writes the file. The caller holds the lock, or is still alone.
func (t *terminal) writeDown() error {
	b, err := json.Marshal(t.file)
	if err != nil {
		return err
	}
	return writeFile(terminalPath(t.stateDir, t.file.ID), append(b, '\n'))
}

// readOutput keeps the last part of the output, until the shell and all its programs have closed the terminal.
// It never waits for a client.
func (t *terminal) readOutput() {
	b := make([]byte, outputPiece)
	began, got := time.Now(), 0
	for {
		n, err := t.pty.Read(b)
		if n > 0 {
			t.mu.Lock()
			t.keep(b[:n])
			t.changed.Broadcast()
			t.mu.Unlock()
		}
		if err != nil {
			return
		}
		got += n
		if passed := time.Since(began); passed >= outputPause {
			began, got = time.Now(), 0
		} else if got >= outputBurst {
			time.Sleep(outputPause - passed)
			began, got = time.Now(), 0
		}
	}
}

// keep adds to the output, and drops what is too old. The caller holds the lock.
func (t *terminal) keep(b []byte) {
	t.output = append(t.output, b...)
	if len(t.output) <= 2*keptOutput {
		return
	}
	cut := len(t.output) - keptOutput
	// Before a control sequence or the end of a line if there is one near, since a client would show the rest of a sequence as text.
	if i := bytes.IndexAny(t.output[cut-longSequence:cut+4096], "\x1b\n"); i >= 0 {
		cut += i - longSequence
	}
	t.modes.follow(t.output[:cut])
	t.start += int64(cut)
	t.output = append(t.output[:0], t.output[cut:]...)
}

// terminalModes are the modes that programs have turned on or off, such as the second screen of an editor, the mouse or
// a hidden cursor. A client that gets only the last part of the output needs them first.
type terminalModes map[int]bool

// A change of modes, or a reset of the whole terminal. The numbers in use have up to four digits.
var modeChange = regexp.MustCompile(`\x1b(?:\[\?([0-9]{1,4}(?:;[0-9]{1,4})*)([hl])|c)`)

func (m terminalModes) follow(output []byte) {
	for _, change := range modeChange.FindAllSubmatch(output, -1) {
		if change[1] == nil {
			clear(m)
			continue
		}
		for number := range strings.SplitSeq(string(change[1]), ";") {
			n, _ := strconv.Atoi(number)
			m[n] = change[2][0] == 'h'
		}
	}
}

// sequences sets the modes in a terminal that has just been reset.
func (m terminalModes) sequences() (b []byte) {
	for _, n := range slices.Sorted(maps.Keys(m)) {
		set := 'l'
		if m[n] {
			set = 'h'
		}
		b = fmt.Appendf(b, "\x1b[?%d%c", n, set)
	}
	return b
}

func (t *terminal) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = true
	t.changed.Broadcast()
}

// awaitViewers gives the clients the time to read the end of the output.
func (t *terminal) awaitViewers() {
	for end := time.Now().Add(lastOutput); time.Now().Before(end); time.Sleep(outputPause) {
		t.mu.Lock()
		waits := false
		for v := range t.viewers {
			waits = waits || !v.gone
		}
		t.mu.Unlock()
		if !waits {
			return
		}
	}
}

// serve talks to a client until its connection ends. The client reads and writes at its own pace, and no other one waits for it.
func (t *terminal) serve(conn net.Conn) {
	v := &viewer{conn: conn, at: -1}
	t.mu.Lock()
	t.viewers[v] = true
	t.mu.Unlock()
	go t.show(v)
	in := bufio.NewReader(conn)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			break
		}
		var q struct {
			T     string
			Text  string
			Bytes int
			terminalSize
		}
		if json.Unmarshal(line, &q) != nil {
			continue
		}
		switch q.T {
		case "input":
			t.enter(q.Text)
		case "size":
			t.resize(q.terminalSize)
		case "ack":
			t.mu.Lock()
			t.ack(v, q.Bytes)
			t.mu.Unlock()
		}
	}
	conn.Close()
	t.mu.Lock()
	t.leave(v)
	t.mu.Unlock()
}

func (t *terminal) ack(v *viewer, bytes int) {
	v.unacked = max(0, v.unacked-max(0, bytes))
	t.acked = max(t.acked, v.at-int64(v.unacked))
	t.changed.Broadcast()
}

// leave ends the output for a client. What it got but did not show can hold questions that nobody has answered.
func (t *terminal) leave(v *viewer) {
	v.gone = true
	delete(t.viewers, v)
	t.sent = t.acked
	for other := range t.viewers {
		t.sent = max(t.sent, other.at)
	}
	t.changed.Broadcast()
}

// show sends a client the output from the last part on.
// One that has fallen so far behind that its next piece is gone starts anew with the last part.
func (t *terminal) show(v *viewer) {
	defer func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		v.gone = true
	}()
	for {
		rec := t.next(v)
		if rec == nil {
			return
		}
		b, err := json.Marshal(rec)
		if err != nil {
			panic(err) // the records have nothing that JSON lacks
		}
		if _, err := v.conn.Write(append(b, '\n')); err != nil {
			return
		}
	}
}

type outputRecord struct {
	T     string `json:"t"`
	Reset bool   `json:"reset,omitempty"`
	Seen  bool   `json:"seen,omitempty"` // see terminal.sent
	Data  []byte `json:"data"`           // in Base64
}

// next waits for the next record for a client. It returns nil after the last one.
func (t *terminal) next(v *viewer) any {
	t.mu.Lock()
	defer t.mu.Unlock()
	for {
		room := outputWindow - v.unacked
		switch {
		case v.gone:
			return nil
		case v.size != t.size:
			v.size = t.size
			return struct {
				T string `json:"t"`
				terminalSize
			}{"size", t.size}
		case room > 0 && v.at < t.start:
			v.at = t.start
			piece, seen := t.take(v, room)
			rec := outputRecord{"output", true, seen, append([]byte{}, t.modes.sequences()...)} // never null
			rec.Data = append(rec.Data, piece...)
			v.unacked += len(rec.Data)
			return rec
		case room > 0 && v.at < t.start+int64(len(t.output)):
			piece, seen := t.take(v, room)
			rec := outputRecord{"output", false, seen, slices.Clone(piece)}
			v.unacked += len(rec.Data)
			return rec
		case t.ended:
			if v.at == t.start+int64(len(t.output)) {
				return nil
			}
		}
		t.changed.Wait()
	}
}

// take returns the next piece for a client, and whether it was sent before. A piece never holds both kinds of output.
func (t *terminal) take(v *viewer, room int) (piece []byte, seen bool) {
	rest := t.output[v.at-t.start:]
	if v.at < t.sent {
		seen, rest = true, rest[:t.sent-v.at]
	}
	piece = rest[:min(len(rest), room, outputPiece)]
	v.at += int64(len(piece))
	t.sent = max(t.sent, v.at)
	return piece, seen
}

func (t *terminal) resize(size terminalSize) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if size.Cols == 0 || size.Rows == 0 || size == t.size || t.ended {
		return
	}
	if pty.Setsize(t.pty, size.window()) == nil {
		t.size = size
		t.changed.Broadcast()
	}
}

// enter takes what the person types.
func (t *terminal) enter(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.file.Started == nil && strings.ContainsAny(text, "\r\n") {
		t.file.Started = t.startedProcesses()
		if err := t.writeDown(); err != nil {
			t.file.Started = nil // the next Enter tries it again
		}
	}
	if len(t.waiting)+len(text) > maxWaitingInput {
		return
	}
	t.waiting = append(t.waiting, text...)
	signal(t.input)
}

// startedProcesses returns all that run in this terminal.
func (t *terminal) startedProcesses() []int {
	pids := []int{t.file.Pid, t.file.Shell}
	cgroup, err := ownCgroup()
	if err != nil {
		return pids
	}
	b, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cgroup, "cgroup.procs"))
	if err != nil {
		return pids
	}
	for field := range strings.FieldsSeq(string(b)) {
		if pid, err := strconv.Atoi(field); err == nil && !slices.Contains(pids, pid) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// passInput writes the input to the terminal, which waits while the program does not read.
func (t *terminal) passInput() {
	for range t.input {
		t.mu.Lock()
		b := t.waiting
		t.waiting = nil
		t.mu.Unlock()
		if _, err := t.pty.Write(b); err != nil {
			return
		}
	}
}
