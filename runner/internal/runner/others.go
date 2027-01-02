package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The runner reaches the person's other machines through the server, if the person allows it (server/docs/protocol.md).

// machineTimeout is for a connection to another machine. The server itself gives up after ten seconds, and says why.
const machineTimeout = 15 * time.Second

// named is a machine as the server names it.
type named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// onServer is the runner's place on its server, while the control connection is open.
type onServer struct {
	ctx    context.Context // ends once the runner leaves this server
	server savedServer
}

func (r *Runner) setOnServer(at *onServer) (leave func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onServer = at
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.onServer == at { // else the runner has joined another server
			r.onServer = nil
		}
	}
}

// place returns nil while the runner is not connected to a server.
func (r *Runner) place() *onServer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.onServer
}

var errNotOnServer = errors.New("this machine is not connected to its server")

// unsure is an error after which the other machine may have done what was asked, now or at an earlier try.
type unsure struct{ error }

func (u unsure) Unwrap() error { return u.error }

// kept is a connection to another machine. Its Close also ends the pings.
type kept struct {
	*wire.Conn
	end func()
}

func (k kept) Close() error {
	k.end()
	return nil
}

// onceAwake asks again while the server refuses since a machine is starting. The server says so only if it was asked to wake the machine.
func onceAwake[T any](ctx context.Context, ask func() (T, error)) (answer T, err error) {
	answer, err = ask()
	for end := time.Now().Add(wakeTimeout); refusedWith(err) == "waking" && ctx.Err() == nil && time.Now().Before(end); {
		time.Sleep(time.Second)
		answer, err = ask()
	}
	return answer, err
}

// dialMachine opens a connection to the runner of another machine.
// With `wake`, the server starts the machine if it sleeps, and this waits until it has.
func (r *Runner) dialMachine(id string, wake bool) (io.ReadWriteCloser, error) {
	at := r.place()
	if at == nil {
		return nil, errNotOnServer
	}
	return dialOther(at.ctx, at.server, "/api/runner", id, wake)
}

// dialOther does it with the key of a runner or of a plugin host, whose addresses begin with below. The connection ends with ctx.
func dialOther(ctx context.Context, s savedServer, below, id string, wake bool) (io.ReadWriteCloser, error) {
	path := fmt.Sprintf("%s/machines/%s/connect?wake=%t", below, url.PathEscape(id), wake)
	conn, err := onceAwake(ctx, func() (*wire.Conn, error) { return dial(ctx, machineTimeout, s, path) })
	if err != nil {
		return nil, err
	}
	return kept{conn, keep(ctx, conn)}, nil
}

// reachMachine does the same for the runner's own requests.
func (r *Runner) reachMachine(id string, wake bool) (*toolConn, error) {
	conn, err := r.dialMachine(id, wake)
	if err != nil {
		return nil, err
	}
	c := newToolConn(conn)
	if err := c.greet(); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

// listMachines returns what the server says about the person's machines, or an empty object if the runner has not joined one.
func (r *Runner) listMachines() (json.RawMessage, error) {
	if _, err := os.Stat(r.serverPath()); errors.Is(err, os.ErrNotExist) {
		return json.RawMessage("{}"), nil
	}
	at := r.place()
	if at == nil {
		return nil, errNotOnServer
	}
	ctx, cancel := context.WithTimeout(at.ctx, dialTimeout)
	defer cancel()
	res, err := ask(ctx, at.server, http.MethodGet, "/api/runner/machines", "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, wire.ReadRefusal(res)
	}
	var list json.RawMessage
	err = json.NewDecoder(res.Body).Decode(&list)
	return list, err
}

// passOn makes the client's connection one to another machine: after the answer, all that either side sends goes to the other.
// It returns false if that did not work, and the client then goes on here.
func (c *client) passOn(q request, in io.Reader) bool {
	other, err := c.r.dialMachine(q.Machine, true)
	if err != nil {
		c.answer(q, nil, err)
		return false
	}
	defer other.Close()
	c.answer(q, struct{}{}, nil)
	c.writing.Lock()
	c.passes = true // nothing of this runner comes between the other one's records
	c.writing.Unlock()
	go func() {
		io.Copy(c.conn, other)
		c.conn.Close()
	}()
	io.Copy(other, in)
	return true
}

// sendToMachine gives a session on another machine the message of one here, and has the sender get reports about it.
// The wait for them is here, and the other runner only says what becomes of the message.
func (r *Runner) sendToMachine(q request) (any, error) {
	by, err := r.caller(q.By)
	if err != nil {
		return nil, err
	}
	if q.Message == "" {
		return nil, errNoMessageID
	}
	// A machine that goes to sleep ends its connections. The next one wakes it, and the same ID makes a repeat safe.
	for try := 1; ; try++ {
		data, err := r.sendOnce(by, q)
		if !errors.Is(err, errLost) || try == sendTries {
			return data, err
		}
	}
}

// sendTries is how often sendToMachine sends a message whose connection ends.
const sendTries = 3

func (r *Runner) sendOnce(by string, q request) (any, error) {
	c, err := r.reachMachine(q.Machine, true)
	if err != nil {
		return nil, unsure{err}
	}
	defer c.close()
	w := wait{Machine: q.Machine, Session: q.Session, Message: q.Message}
	if q.Report == nil || *q.Report {
		a, err := c.became(w)
		if err != nil {
			return nil, lostIsUnsure(err)
		}
		if !a.Known { // else a repeat: its wait is there, or the sender has had its last report
			if err := r.keepWait(by, w); err != nil {
				return nil, fmt.Errorf(unwrittenWait, err)
			}
			defer r.messageLanded(by, w)
		}
	}
	data, err := c.ask(map[string]any{
		"op": "send_message", "session": q.Session, "by": ref{Session: by}, "from": r.title(by),
		"message": q.Message, "text": q.Text, "mode": q.Mode, "report": false,
	})
	if _, refused := errors.AsType[refusal](err); refused {
		r.forgetWait(by, w)
	}
	return data, lostIsUnsure(err)
}

// endOnMachine stops a run, or closes or archives a session, on another machine, for a session here.
// It returns the other runner's answer.
func (r *Runner) endOnMachine(q request) (data json.RawMessage, err error) {
	c, err := r.reachMachine(q.Machine, true)
	if err != nil {
		return nil, err
	}
	defer c.close()
	became := func(w wait) (message, error) {
		a, err := c.became(w)
		return a.message(), err
	}
	err = r.stoppedBy(q.By, q.Machine, q.Session, became, func() error {
		data, err = c.ask(map[string]any{"op": q.Op, "session": q.Session, "by": ref{Session: q.By.Session}})
		return err
	})
	return data, lostIsUnsure(err)
}

func lostIsUnsure(err error) error {
	if errors.Is(err, errLost) {
		return unsure{err}
	}
	return err
}

// outcome is the answer to await_message.
type outcome struct {
	Questions []string `json:"questions"` // without those that the request says were seen
	End       *string  `json:"end"`
	Session   string   `json:"session"` // stateOpen, stateClosed or stateRemoved
	Title     string   `json:"title"`   // the session's
	Known     bool     `json:"known"`   // the session's host has got the message
}

func (o outcome) message() message {
	m := message{Questions: o.Questions, known: o.Known}
	if o.End != nil {
		m.End = *o.End
	}
	return m
}

// became asks what has become of a message so far.
func (c *toolConn) became(w wait) (o outcome, err error) {
	b, err := c.ask(map[string]any{"op": "await_message", "session": w.Session, "message": w.Message, "now": true})
	if err == nil {
		err = json.Unmarshal(b, &o)
	}
	return o, err
}

// What a report says about the session of a message, if the runner cannot learn any more about it.
const (
	stateNotAllowed = "not allowed"
	stateNoMachine  = "no machine"
	endUnknown      = "unknown" // the end of such a message, and of one whose session was removed too long ago
)

// hear keeps a connection to another machine and asks there about the messages that sessions here wait for, until there are none.
// After the connection has ended, it asks again on a new one. What it has heard is in reports.json.
func (r *Runner) hear(machine string) {
	pause := retryFirst
	for ; r.keepsHearing(machine); time.Sleep(pause) {
		if r.place() == nil {
			pause = retryFirst // stayConnected tries
			continue
		}
		r.reporting.Lock()
		since, first := r.unheard[machine]
		r.reporting.Unlock()
		// It can have gone to sleep while this machine slept, and then only it knows what became of the messages.
		c, err := r.reachMachine(machine, first && time.Since(since) < firstContact)
		if err == nil {
			r.reached(machine)
			pause = retryFirst
			r.listen(c, machine)
			c.close()
			continue
		}
		switch refusedWith(err) {
		case "no_permission":
			r.cannotHear(machine, stateNotAllowed)
		case "no_machine":
			r.cannotHear(machine, stateNoMachine)
		default:
			pause = min(2*pause, retryMost)
		}
	}
}

// reached notes that this runner has heard from a machine.
func (r *Runner) reached(machine string) {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	delete(r.unheard, machine)
}

// listen asks over one connection, until it ends or there is nothing more to ask.
func (r *Runner) listen(c *toolConn, machine string) {
	answers, done := make(chan toolRecord), make(chan struct{})
	defer close(done)
	go func() {
		defer close(answers)
		for {
			a, err := c.next("", "res")
			if err != nil {
				return
			}
			select {
			case answers <- a:
			case <-done:
				return
			}
		}
	}()
	asked := map[string]wait{} // by the request's ID
	isAsked := func(w wait) bool {
		for _, a := range asked {
			if a.isFor(w) {
				return true
			}
		}
		return false
	}
	for {
		waits := r.waitsFor(machine)
		if len(waits) == 0 {
			return
		}
		for _, w := range waits {
			if w.flights > 0 || isAsked(w) {
				continue
			}
			id, err := c.sendRequest("", map[string]any{"op": "await_message", "session": w.Session, "message": w.Message, "questions": w.heardQuestions()})
			if err != nil {
				return
			}
			asked[id] = w
		}
		select {
		case a, ok := <-answers:
			if !ok {
				return
			}
			w := asked[a.Rec.ID]
			delete(asked, a.Rec.ID)
			var o outcome
			if err := json.Unmarshal(a.Rec.Data, &o); !a.Rec.OK || err != nil {
				log.Printf("another machine could not say what became of a message: %s %v", a.Rec.Error, err)
				time.Sleep(watchInterval)
				continue
			}
			r.heard(w, o)
		case <-time.After(watchInterval): // there may be new messages
		}
	}
}

// heard writes down what another machine has answered.
func (r *Runner) heard(w wait, o outcome) {
	m := o.message()
	if m.End == "" && o.Session == stateRemoved {
		m.End = endUnknown
	}
	r.changeWaits(func(other *wait) bool {
		if !other.isFor(w) || other.flights > 0 { // a repeat of the message may change the answer
			return false
		}
		m := m
		if other.Heard != nil {
			m.Questions = append(append([]string{}, other.Heard.Questions...), m.Questions...)
		}
		other.Heard = &heard{toldMessage{o.Title, m}, o.Session}
		return true
	})
}

// cannotHear ends the waits for the messages on a machine that this one cannot reach any more.
func (r *Runner) cannotHear(machine, why string) {
	r.reached(machine)
	r.changeWaits(func(w *wait) bool {
		if w.Machine != machine || w.ended() || w.flights > 0 {
			return false
		}
		h := heard{State: why}
		if w.Heard != nil {
			h.toldMessage = w.Heard.toldMessage
		}
		h.End = endUnknown
		w.Heard = &h
		return true
	})
}

// changeWaits writes the waits down if change says for one that it has changed it.
func (r *Runner) changeWaits(change func(*wait) bool) {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	changed := false
	for _, o := range r.outboxes {
		for i := range o.Waits {
			changed = change(&o.Waits[i]) || changed
		}
	}
	if changed {
		r.saveOrLog()
	}
}

// startHearing needs the lock `reporting`.
func (r *Runner) startHearing(machine string) {
	if !r.hearing[machine] {
		r.hearing[machine] = true
		go r.hear(machine)
	}
}

// keepsHearing says whether hear has to go on. If not, it gives the machine up, and the next message starts hear again.
func (r *Runner) keepsHearing(machine string) bool {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	if len(r.openWaits(machine)) > 0 {
		return true
	}
	delete(r.hearing, machine)
	return false
}

func (r *Runner) waitsFor(machine string) []wait {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	return r.openWaits(machine)
}

// openWaits returns the waits for messages on a machine whose end is not known. It needs the lock `reporting`.
func (r *Runner) openWaits(machine string) (open []wait) {
	for _, o := range r.outboxes {
		for _, w := range o.Waits {
			if w.Machine == machine && !w.ended() {
				open = append(open, w)
			}
		}
	}
	return open
}

// messageLanded ends the time in which the sender itself hears what becomes of its message.
func (r *Runner) messageLanded(by string, w wait) {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	if at := r.findWait(by, w); at != nil {
		at.flights--
	}
}
