package runner

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// A pluginProgram runs the build of one part of a plugin in a Node process of its own, as program/run.ts says.

const (
	// programMemory is how much a program can use, with those in its process group.
	programMemory = 256 << 20
	memoryEvery   = 250 * time.Millisecond
	// After a program has ended, it waits from programPause up to programPauseMost before it starts again, twice as long each time.
	// The pauses begin anew after a run of steadyAfter.
	programPause     = time.Second
	programPauseMost = 5 * time.Minute
	steadyAfter      = time.Minute
	// programEnds is how long a program has to end by itself when it is replaced or removed.
	programEnds = 5 * time.Second
	// maxLine is for a record of a program. A longer line goes to its log.
	maxLine = 64 << 10
)

// These files lie beside the build, which finds the module hyperspanner/program through the package.json.
var (
	//go:embed program/run.ts
	runFile []byte
	//go:embed program/host.ts
	channelFile []byte
	//go:embed program/program.ts
	moduleFile []byte
	//go:embed program/package.json
	packageFile []byte
)

type pluginProgram struct {
	node   string
	dir    string               // its own, and its working directory
	env    []string             // of the process
	report func(*pluginProgram) // is called after each change of state
	// identity gets a token for the program from the server.
	identity func(ctx context.Context, audience string) (string, error)
	log      logTail         // of all its builds
	end      func()          // ends the build that runs
	ended    <-chan struct{} // closed once that one has ended
	mu       sync.Mutex      // for the next
	state    wire.Program    // its Plugin never changes
}

func (p *pluginProgram) now() wire.Program {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *pluginProgram) set(hash, state, problem string) {
	p.mu.Lock()
	p.state.Hash, p.state.State, p.state.Error = hash, state, problem
	p.mu.Unlock()
	p.report(p)
}

// replace runs this build once the one before has ended. It does not wait for that.
func (p *pluginProgram) replace(hash string, code []byte) {
	before := p.ended
	if before != nil {
		p.end()
	}
	ctx, end := context.WithCancel(context.Background())
	ended := make(chan struct{})
	p.end, p.ended = end, ended
	p.set(hash, wire.ProgramStarts, "")
	go func() {
		defer close(ended)
		if before != nil {
			<-before
		}
		p.keepRunning(ctx, hash, code)
	}()
}

// remove also deletes the program's folder.
func (p *pluginProgram) remove() {
	p.end()
	go func() {
		<-p.ended
		if err := os.RemoveAll(p.dir); err != nil {
			log.Printf("could not delete the folder of a plugin: %v", err)
		}
	}()
}

// keepRunning runs the build until ctx ends, and starts it again each time it has ended.
func (p *pluginProgram) keepRunning(ctx context.Context, hash string, code []byte) {
	for pause := programPause; ; {
		if ctx.Err() != nil {
			return
		}
		p.set(hash, wire.ProgramStarts, "")
		began := time.Now()
		problem := p.run(ctx, hash, code)
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) >= steadyAfter {
			pause = programPause
		}
		fmt.Fprintf(&p.log, "\n%s: %s\nIt starts again in %v.\n\n", time.Now().UTC().Format(time.DateTime), problem, pause)
		log.Printf("the plugin %s has failed, and starts again in %v", p.state.Plugin, pause)
		p.set(hash, wire.ProgramFailed, problem)
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return
		}
		pause = min(2*pause, programPauseMost)
	}
}

// run runs the build once, and returns why it has ended.
func (p *pluginProgram) run(ctx context.Context, hash string, code []byte) (problem string) {
	if err := p.lay(code); err != nil {
		return err.Error()
	}
	cmd := exec.Command(p.node, "run.ts")
	input, err := cmd.StdinPipe() // ends with the plugin host
	if err != nil {
		return err.Error()
	}
	defer input.Close()
	out := &records{log: &p.log, take: func(r programRecord) {
		switch r.T {
		case "running":
			log.Printf("the plugin %s runs", p.state.Plugin)
			p.set(hash, wire.ProgramRuns, "")
		case "error":
			problem = r.Error
		case "identity":
			go func() {
				answer := programAnswer{ID: r.ID}
				token, err := p.identity(ctx, r.Audience)
				if answer.Value = token; err != nil {
					answer.Error = err.Error()
				}
				if b, err := json.Marshal(answer); err == nil {
					input.Write(append(b, '\n')) // fails only if the program has ended
				}
			}()
		}
	}}
	cmd.Dir, cmd.Env = p.dir, p.env
	cmd.Stdout, cmd.Stderr = out, &p.log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so that what the program starts ends with it, unless that leaves the group
	cmd.WaitDelay = time.Second                           // for those that keep its output open
	if err := cmd.Start(); err != nil {
		return err.Error()
	}
	group := cmd.Process.Pid
	// If the container runs out of memory, Linux then ends a program and not the plugin host.
	os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", group), []byte("1000"), 0)

	ended, watched := make(chan struct{}), make(chan bool)
	go func() { watched <- watchProgram(ctx, group, ended) }()
	err = cmd.Wait()
	close(ended)
	tooLarge := <-watched
	endGroup(group)
	switch {
	case tooLarge:
		return fmt.Sprintf("It used more than %d MiB of memory, so the plugin host has ended it.", programMemory>>20)
	case problem != "":
		return shortened(problem, wire.MaxProgramError)
	case err != nil && !errors.Is(err, exec.ErrWaitDelay):
		return "It has ended: " + err.Error()
	}
	return "It has ended by itself."
}

// lay puts the build into the program's folder, without what the last run has left there.
func (p *pluginProgram) lay(code []byte) error {
	if err := os.RemoveAll(p.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	for name, text := range map[string][]byte{"plugin.mjs": code, "run.ts": runFile, "host.ts": channelFile, "program.ts": moduleFile, "package.json": packageFile} {
		if err := os.WriteFile(filepath.Join(p.dir, name), text, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// watchProgram ends the programs of the group if they use too much memory, which it returns, or once ctx ends.
func watchProgram(ctx context.Context, group int, ended <-chan struct{}) (tooLarge bool) {
	tick := time.NewTicker(memoryEvery)
	defer tick.Stop()
	over, last := ctx.Done(), (<-chan time.Time)(nil)
	for {
		select {
		case <-ended:
			return tooLarge
		case <-over:
			over, last = nil, time.After(programEnds)
			syscall.Kill(-group, syscall.SIGTERM)
		case <-last:
			syscall.Kill(-group, syscall.SIGKILL)
		case <-tick.C:
			if !tooLarge && groupMemory(group) > programMemory {
				tooLarge = true
				syscall.Kill(-group, syscall.SIGKILL)
			}
		}
	}
}

// groupMemory returns how many bytes the programs of a process group have in memory.
func groupMemory(group int) (bytes int) {
	stats, _ := fs.Glob(os.DirFS("/proc"), "[0-9]*/stat")
	for _, stat := range stats {
		b, err := os.ReadFile("/proc/" + stat)
		if err != nil {
			continue // it has ended
		}
		// The name of the program stands in brackets, and can have any character.
		fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
		const pgrp, rss = 2, 21 // from the third field on, which proc_pid_stat(5) counts from 1
		if len(fields) <= rss || fields[pgrp] != strconv.Itoa(group) {
			continue
		}
		pages, _ := strconv.Atoi(fields[rss])
		bytes += pages * os.Getpagesize()
	}
	return bytes
}

// endGroup ends what a program has left running.
// In a container, the plugin host is the first process, which then has to take note of their ends.
func endGroup(group int) {
	syscall.Kill(-group, syscall.SIGKILL)
	for range 50 {
		pid, err := syscall.Wait4(-group, nil, syscall.WNOHANG, nil)
		if err != nil {
			return // none of them is left, or another process is their parent now
		}
		if pid == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// programRecord is a line of program/run.ts.
type programRecord struct {
	T, Error string
	ID       int    // of a request
	Audience string // for identity
}

// programAnswer goes back to the program.
type programAnswer struct {
	ID    int    `json:"id"`
	Value string `json:"value,omitempty"`
	Error string `json:"error,omitempty"`
}

// records takes the output of a program apart into its records. All else goes to the log, such as the output of another program that it has started.
type records struct {
	log  *logTail
	take func(programRecord)
	line []byte
}

func (r *records) Write(p []byte) (int, error) {
	r.line = append(r.line, p...)
	for {
		end := bytes.IndexByte(r.line, '\n')
		if end < 0 {
			break
		}
		var record programRecord
		if json.Unmarshal(r.line[:end], &record) == nil && record.T != "" {
			r.take(record)
		} else {
			r.log.Write(r.line[:end+1])
		}
		r.line = r.line[end+1:]
	}
	if len(r.line) > maxLine {
		r.log.Write(r.line)
		r.line = nil
	}
	return len(p), nil
}

// logTail is the end of a log, of at most wire.MaxLogBytes.
type logTail struct {
	mu sync.Mutex
	b  []byte
}

func (l *logTail) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, p...)
	if len(l.b) > 2*wire.MaxLogBytes { // not at each write
		l.b = bytes.Clone(l.b[len(l.b)-wire.MaxLogBytes:])
	}
	return len(p), nil
}

func (l *logTail) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cut := len(l.b) - wire.MaxLogBytes; cut > 0 {
		_, whole, _ := bytes.Cut(l.b[cut:], []byte("\n")) // without the rest of a line
		return strings.ToValidUTF8(string(whole), "")
	}
	return strings.ToValidUTF8(string(l.b), "")
}

func shortened(text string, most int) string {
	return strings.ToValidUTF8(text[:min(len(text), most)], "")
}
