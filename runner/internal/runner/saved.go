package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
)

// sessionsProcess is a running `sessions` process of the chat host, which lists and searches the
// agent's saved sessions (host/docs/protocol.md, "The command sessions").
// A client has one while its person has the list open, since the process keeps what it read.
type sessionsProcess struct {
	cmd     *exec.Cmd
	stopped atomic.Bool
	ended   chan struct{} // closed once the process has ended and err is set
	err     error

	mu      sync.Mutex // guards what follows
	in      io.Writer
	nextID  int
	waiting map[int]chan savedAnswer
}

type savedAnswer struct {
	ID    int             `json:"id"`
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"` // passes unread
	Error string          `json:"error"`
}

func (r *Runner) startSessionsProcess() (*sessionsProcess, error) {
	env, err := loginEnv()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(r.Node, r.HostMain, "sessions")
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = io.MultiWriter(&stderr, os.Stderr)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &sessionsProcess{cmd: cmd, ended: make(chan struct{}), in: in, waiting: map[int]chan savedAnswer{}}
	go func() {
		lines := bufio.NewReader(out)
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				break
			}
			var a savedAnswer
			if json.Unmarshal(line, &a) != nil {
				continue
			}
			s.mu.Lock()
			if ch := s.waiting[a.ID]; ch != nil {
				ch <- a
				delete(s.waiting, a.ID)
			}
			s.mu.Unlock()
		}
		if err := cmd.Wait(); !s.stopped.Load() {
			log.Printf("the process that lists the saved sessions ended by itself: %v", err)
		}
		s.err = errors.New("the program that lists the saved sessions has ended")
		if stderr.Len() > 0 {
			s.err = fmt.Errorf("%w: %s", s.err, tail(stderr.Bytes()))
		}
		close(s.ended)
	}()
	return s, nil
}

func (s *sessionsProcess) stop() {
	s.stopped.Store(true)
	s.cmd.Process.Kill()
	<-s.ended
}

// send asks for the saved sessions that a search finds, and returns where the answer comes.
func (s *sessionsProcess) send(query string, refresh bool) <-chan savedAnswer {
	ch := make(chan savedAnswer, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	s.waiting[s.nextID] = ch
	line, _ := json.Marshal(map[string]any{"id": s.nextID, "query": query, "refresh": refresh})
	s.in.Write(append(line, '\n')) // an error means that the process has ended
	return ch
}

// savedSessions answers with the saved sessions that a search finds.
func (c *client) savedSessions(q request) (json.RawMessage, error) {
	s, answer, err := c.sendSearch(q)
	if err != nil {
		return nil, err
	}
	select {
	case a := <-answer:
		if !a.OK {
			return nil, errors.New(a.Error)
		}
		return a.Data, nil
	case <-s.ended:
		return nil, s.err
	}
}

// sendSearch sends the searches in the order in which they came, since the process drops a search
// once it gets another one.
func (c *client) sendSearch(q request) (*sessionsProcess, <-chan savedAnswer, error) {
	<-q.turn.before
	defer close(q.turn.done)
	if c.saved != nil {
		select {
		case <-c.saved.ended: // it crashed
			c.saved = nil
		default:
		}
	}
	if c.saved == nil {
		s, err := c.r.startSessionsProcess()
		if err != nil {
			return nil, nil, err
		}
		c.saved = s
	}
	return c.saved, c.saved.send(q.Query, q.Refresh), nil
}

func (c *client) closeSaved() {
	if c.saved != nil {
		c.saved.stop()
		c.saved = nil
	}
}
