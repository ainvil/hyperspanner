package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The agents on a machine can manage the person's machines too, if the person lets that machine reach the others (docs/protocol.md, "Requests of agents").
// An agent can only ask for a machine to be deleted.

// Agent is the one that asks for something, by its session.
type Agent struct {
	Machine     string `json:"machine"`
	MachineName string `json:"machineName"` // these two are as they were when it asked
	Session     string `json:"session"`
	Title       string `json:"title"`
}

// inLog leaves out the title, which is the person's text.
func (a *Agent) inLog() string { return "session " + a.Session + " on " + a.Machine }

// agentsRequest is the body of each request of an agent that changes something.
type agentsRequest struct {
	By askedBy
	// These are for creating a machine. Attempt is the same in a repeat of the request.
	Attempt, Name string
	Size          Size
}

// askedBy is the session that asks, as its machine's runner names it.
type askedBy struct{ Session, Title string }

// on returns the agent with a title that an app can show.
func (a askedBy) on(m Machine) *Agent {
	title := []rune(clean(a.Title))
	if len(title) > maxTitle {
		title = append(title[:maxTitle], '…')
	}
	return &Agent{m.ID, m.Name, a.Session, string(title)}
}

var validSession = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`) // as the runner has it

// maxTitle is how much of a session's title the person sees beside a request, in characters.
const maxTitle = 100

func readAgent(w http.ResponseWriter, r *http.Request, m Machine) (q agentsRequest, by *Agent, err error) {
	if !m.ReachesOthers {
		return q, nil, refusedNoPermission
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&q) != nil || !validSession.MatchString(q.By.Session) {
		return q, nil, refusedRequest
	}
	return q, q.By.on(m), nil
}

// answerAgent also says whether the person has said no to the last request to delete the machine.
func answerAgent(w http.ResponseWriter, m Machine, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machine": m, "kept": m.kept})
}

func (s *server) machineForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	if !from.ReachesOthers {
		fail(w, refusedNoPermission)
		return
	}
	m, err := s.store.machine(r.Context(), from.owner, r.PathValue("id"))
	s.describe(&m)
	answerAgent(w, m, err)
}

func (s *server) createForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	q, by, err := readAgent(w, r, from)
	if err == nil && (q.Attempt == "" || len(q.Attempt) > 100) {
		err = refusedRequest
	}
	var m Machine
	if err == nil {
		m, err = s.createMachine(r.Context(), from.owner, by.inLog(), from.ID+" "+q.Attempt, q.Name, q.Size)
	}
	answerAgent(w, m, err)
}

func (s *server) startForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	_, by, err := readAgent(w, r, from)
	var m Machine
	if err == nil {
		m, err = s.order(r.Context(), from.owner, by.inLog(), r.PathValue("id"), stateRunning)
	}
	answerAgent(w, m, err)
}

// stopForAgent stops only a machine that nothing needs, as the server itself does.
func (s *server) stopForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	_, by, err := readAgent(w, r, from)
	var m Machine
	if err == nil {
		m, err = s.store.machine(r.Context(), from.owner, r.PathValue("id"))
	}
	if err == nil && !s.backend.has(m) {
		err = refusedNoBackend
	}
	if err == nil {
		m, err = s.backend.stopUnneeded(r.Context(), from.owner, m.ID)
	}
	if err == nil {
		s.describe(&m)
		slog.Info("machine is stopped, since nothing needs it", "machine", m.ID, "name", m.Name, "by", by.inLog())
	}
	answerAgent(w, m, err)
}

func (s *server) deletionForAgent(w http.ResponseWriter, r *http.Request, from Machine) {
	_, by, err := readAgent(w, r, from)
	var m Machine
	if err == nil {
		m, err = s.askForDeletion(r.Context(), from.owner, r.PathValue("id"), by)
	}
	answerAgent(w, m, err)
}

var errAsked = errors.New("the machine has a deletion already")

// askForDeletion has the person asked whether to delete a machine, once the server knows what would be lost.
// If the machine has a deletion already, nothing changes.
func (s *server) askForDeletion(ctx context.Context, owner, id string, by *Agent) (Machine, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	m, err := s.store.machine(ctx, owner, id)
	switch {
	case err != nil:
		return m, err
	case m.Backend == nil:
		return m, refusedNoBackend
	case m.is(stateGone):
		return m, refusedGone
	case m.Deletion != nil:
		s.describe(&m)
		return m, nil
	case !s.backend.has(m):
		m, err = s.forgetMachine(ctx, m, "", by)
	default:
		m, err = s.backend.wakeWith(m.ID, func() (Machine, error) {
			now, err := s.store.machine(ctx, owner, m.ID)
			if err != nil {
				return now, err
			}
			if now.Deletion != nil {
				return now, errAsked
			}
			d := Deletion{ID: newSecret(), Step: stepChecking, By: by}
			if now.is(stateCreating, stateJoining) { // it has never joined, so nothing is on it
				d.Step, d.Loss = stepAsking, unchecked("")
			}
			return s.store.startDeletion(ctx, now, d)
		})
		if err == nil {
			s.backend.keepDeleting(m.ID)
		}
	}
	if errors.Is(err, errAsked) {
		s.describe(&m)
		return m, nil
	}
	if err != nil {
		return m, err
	}
	s.changes.tell(m.owner)
	s.describe(&m)
	slog.Info("an agent asks for a machine to be deleted", "machine", m.ID, "name", m.Name, "step", m.Deletion.Step, "by", by.inLog())
	return m, nil
}

// maxNeedsText is less than what a runner reads of a refusal.
const maxNeedsText = 500

// refusedNeeded names what needs a machine, for an agent.
func refusedNeeded(needs []need) error {
	var names []string
	size := 0
	for i, n := range needs {
		name := n.words()
		if n.Kind == "use" {
			name = "The person uses a session in an app"
		} else if n.Kind == "web" {
			name = "The person uses a page at the web address " + n.Text
		}
		if n.Session != "" {
			name += " in session " + n.Session
		}
		if size += len(name); size > maxNeedsText && i > 0 {
			names = append(names, fmt.Sprintf("and %d more", len(needs)-i))
			break
		}
		if text := []rune(name); len(text) > maxNeedsText/2 {
			name = string(text[:maxNeedsText/2]) + "…"
		}
		names = append(names, name)
	}
	return &refusal{http.StatusConflict, "needed", "Something needs this machine, so it keeps running: " + strings.Join(names, "; ") + "."}
}
