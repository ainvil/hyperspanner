package runner

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The pauses before a report that pi did not take goes out again.
// Pi can refuse every message, such as after its sign-in has expired, and the chat shows each refusal.
const (
	minReportPause = time.Second
	maxReportPause = 5 * time.Minute
)

// keepRemoved is how long the runner knows the messages of a removed session.
// Whoever waits for one asks every watchInterval.
const keepRemoved = time.Minute

// outbox is what the runner keeps about the messages that one session sent to others (reports.json).
// It lasts until the session has a report about each.
type outbox struct {
	Waits []wait `json:"waits"`
	// The report that is on its way. It is written down first, so that a repeat after the runner's end has the same ID.
	Sending *report `json:"sending,omitempty"`
}

// wait is a message that the session waits for.
type wait struct {
	Session   string `json:"session"` // the one that got the message
	Message   string `json:"message"`
	Questions int    `json:"questions"` // how many questions of its run the session knows
	// The sender itself has stopped the run or closed the session, so it needs no report that its message has ended by that.
	Stopped bool `json:"stopped,omitempty"`
	// What became of the message, if its session was removed.
	Removed *removedMessage `json:"removed,omitempty"`
}

type removedMessage struct {
	Title    string `json:"title"`
	Archived bool   `json:"archived,omitempty"` // the session was not removed, but archived
	message
}

// report is a message of the runner to a session.
type report struct {
	ID      string `json:"id"`
	From    string `json:"from"`    // a name for pi and the person
	Session string `json:"session"` // the one that it is about, or the first of several
	Text    string `json:"text"`
	About   []news `json:"about"`
}

// news is what a report says about one message.
type news struct {
	Session   string `json:"session"`
	Message   string `json:"message"`
	Questions int    `json:"questions"` // the session knows this many, once it has the report
	Ended     bool   `json:"ended"`
}

func (r *Runner) reportsPath() string {
	return filepath.Join(r.StateDir, "reports.json")
}

// loadReports goes on with the reports that the last runner left.
func (r *Runner) loadReports() {
	b, err := os.ReadFile(r.reportsPath())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(b, &r.outboxes)
	}
	if err != nil {
		log.Printf("could not read the messages that sessions wait for, so they get no reports: %v", err)
		r.outboxes = map[string]*outbox{}
		if err := os.Rename(r.reportsPath(), r.reportsPath()+".broken"); err != nil {
			log.Printf("could not keep the file: %v", err)
		}
	}
	r.reporting.Lock()
	defer r.reporting.Unlock()
	for from, o := range r.outboxes {
		go r.sendReports(from, o)
	}
}

// saveReports needs the lock `reporting`.
func (r *Runner) saveReports() error {
	b, err := json.MarshalIndent(r.outboxes, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(r.reportsPath(), append(b, '\n'))
}

// saveOrLog is for a change that is safe to lose: the next runner finds out the same again.
// It needs the lock `reporting`.
func (r *Runner) saveOrLog() {
	if err := r.saveReports(); err != nil {
		log.Printf("could not write down the reports: %v", err)
	}
}

// sendMessage gives a session the message of another one, and has the sender get reports about it.
// The sender can repeat it with the same message ID, and the other session gets it once.
func (r *Runner) sendMessage(q request) (any, error) {
	by, err := r.caller(q.By)
	if err != nil {
		return nil, err
	}
	if q.Message == "" {
		return nil, errors.New("send_message needs an ID for the message")
	}
	from := r.title(by)
	// The host got the message, and its answer is lost. The sender's report says what became of it.
	unknown := map[string]any{"disposition": "unknown"}
	for ; ; time.Sleep(watchInterval) {
		h, err := r.hostFor(q.Session)
		if err != nil {
			if m, _, e := r.whatBecame(q.Session, q.Message); e == nil && m.known {
				return unknown, nil // a repeat
			}
			r.forgetWait(by, q.Session, q.Message)
			return nil, err
		}
		if h.RunsWithoutPerson == nil {
			return nil, errors.New("the chat host of this session is too old for messages of other sessions. Close the session and open it again")
		}
		var unwritten error
		data, err := askHost(h, map[string]any{
			"op": "send", "text": q.Text, "mode": q.Mode, "message": q.Message,
			"from": from, "fromSession": ref{Session: by},
		}, func() error {
			if q.Report != nil && !*q.Report {
				return nil
			}
			unwritten = r.addWait(by, q.Session, q.Message)
			return unwritten
		})
		if unwritten != nil {
			return nil, fmt.Errorf("could not write down that the sender waits for the message, so it did not go out: %w", unwritten)
		}
		if err == nil {
			return data, nil
		}
		if _, refused := errors.AsType[refusal](err); refused {
			r.forgetWait(by, q.Session, q.Message)
			return nil, err
		}
		if m, _, err := r.whatBecame(q.Session, q.Message); err == nil && m.known {
			return unknown, nil
		}
		// The host did not get it, or has yet to read it. The same ID makes a repeat safe.
	}
}

// stopRun stops the run of a session for another one.
func (r *Runner) stopRun(id string, by *ref) error {
	h, err := r.hostFor(id)
	if err != nil {
		return err
	}
	return r.stoppedBy(by, id, func() error {
		_, err := askHost(h, map[string]any{"op": "abort"}, nil)
		return err
	})
}

// hostFor returns the host of a session that should have one.
func (r *Runner) hostFor(id string) (hostFile, error) {
	s, ok := r.get(id)
	if !ok {
		return hostFile{}, errNoSession
	}
	if !s.Open {
		return hostFile{}, errClosed
	}
	h, running := r.readHost(id)
	if !running {
		return hostFile{}, errNoHost
	}
	return h, nil
}

// caller returns the ID of the session that asks for something.
func (r *Runner) caller(by *ref) (string, error) {
	if by == nil || by.Session == "" {
		return "", errors.New("this operation needs `by`, the session that asks for it")
	}
	if by.Machine != "" {
		return "", errors.New("the session that asks for this has to be on this machine")
	}
	if _, ok := r.get(by.Session); !ok {
		return "", errors.New("the session that asks for this is not in the list")
	}
	return by.Session, nil
}

// title names a session in a report.
func (r *Runner) title(id string) string {
	if h, _ := r.readHost(id); h.Title != nil && *h.Title != "" {
		return *h.Title
	}
	return id
}

// addWait writes down that a session waits for a message, before the message goes out.
func (r *Runner) addWait(by, session, id string) error {
	m, _, err := r.whatBecame(session, id)
	if err != nil {
		return err
	}
	if m.known {
		return nil // a repeat: its wait is there, or the sender has had its last report
	}
	r.reporting.Lock()
	defer r.reporting.Unlock()
	o := r.outboxes[by]
	started := o == nil
	if started {
		o = &outbox{}
		r.outboxes[by] = o
	} else if slices.ContainsFunc(o.Waits, isFor(session, id)) {
		return nil
	}
	o.Waits = append(o.Waits, wait{Session: session, Message: id})
	if err := r.saveReports(); err != nil {
		o.Waits = slices.DeleteFunc(o.Waits, isFor(session, id))
		if started {
			delete(r.outboxes, by)
		}
		return err
	}
	if started {
		go r.sendReports(by, o)
	}
	return nil
}

// forgetWait is for a message that did not go out, as its sender hears at once.
func (r *Runner) forgetWait(by, session, id string) {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	o := r.outboxes[by]
	if o == nil {
		return
	}
	// One with Removed is for a message that did go out, before its session was removed.
	if i := slices.IndexFunc(o.Waits, isFor(session, id)); i >= 0 && o.Waits[i].Removed == nil {
		o.Waits = slices.Delete(o.Waits, i, i+1)
		r.saveOrLog()
	}
}

func isFor(session, id string) func(wait) bool {
	return func(w wait) bool { return w.Session == session && w.Message == id }
}

// stoppedBy runs stop, which ends the run of a session or the session itself.
// If another session asks for it, that one gets no report on those of its messages that end by it.
func (r *Runner) stoppedBy(by *ref, id string, stop func() error) error {
	from, err := r.caller(by)
	if err != nil {
		return err
	}
	r.reporting.Lock()
	var waits []wait
	if o := r.outboxes[from]; o != nil {
		waits = slices.Clone(o.Waits)
	}
	r.reporting.Unlock()
	var open []string
	for _, w := range waits {
		if w.Session != id || w.Stopped {
			continue
		}
		m, _, err := r.whatBecame(id, w.Message)
		if err != nil {
			return err
		}
		if m.End == "" {
			open = append(open, w.Message)
		}
	}
	mark := func(stopped bool) error {
		r.reporting.Lock()
		defer r.reporting.Unlock()
		o := r.outboxes[from]
		if o == nil || len(open) == 0 {
			return nil
		}
		for i, w := range o.Waits {
			if w.Session == id && slices.Contains(open, w.Message) {
				o.Waits[i].Stopped = stopped
			}
		}
		return r.saveReports()
	}
	// Before the stop: a runner that ends in the middle must not report it.
	if err := mark(true); err != nil {
		return errors.Join(err, mark(false))
	}
	if err := stop(); err != nil {
		return errors.Join(err, mark(false))
	}
	return nil
}

// keepForReports keeps what became of a session's messages, before its files are deleted or archived.
// Its host has ended.
func (r *Runner) keepForReports(id string, archived bool) error {
	messages, err := r.readMessages(id)
	if err != nil {
		return err
	}
	h, _ := r.readHost(id)
	ended := map[string]message{}
	for message, m := range messages {
		if m.End == "" && m.taken && len(h.Questions) > 0 {
			m.End = "stopped" // it waited for an answer that will not come
		}
		ended[message] = m.finish()
	}
	title := r.title(id)
	r.reporting.Lock()
	defer r.reporting.Unlock()
	changed := false
	for _, o := range r.outboxes {
		for i, w := range o.Waits {
			if m, ok := ended[w.Message]; ok && w.Session == id && w.Removed == nil {
				o.Waits[i].Removed = &removedMessage{title, archived, m}
				changed = true
			}
		}
	}
	if changed {
		if err := r.saveReports(); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.removed[id] = ended
	r.mu.Unlock()
	time.AfterFunc(keepRemoved, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.removed, id)
	})
	return nil
}

// sendReports gives a session its reports, one at a time, until it waits for no more messages.
// Everything that a step has to know is in reports.json and the hosts' files, so the next runner goes on at any point.
func (r *Runner) sendReports(from string, o *outbox) {
	var pause time.Duration
	var notBefore time.Time
	backOff := func() {
		pause = min(max(2*pause, minReportPause), maxReportPause)
		notBefore = time.Now().Add(pause)
	}
	refusedAt := 0 // how many runs without the person there were when the host refused a report
	for ; ; time.Sleep(watchInterval) {
		if r.endReports(from, o) {
			return
		}
		h, running := r.readHost(from)
		sending := r.sending(o)
		if sending != nil {
			m, _, err := r.whatBecame(from, sending.ID)
			switch {
			case err != nil:
				log.Printf("could not read what became of a report: %v", err)
				continue
			case m.taken || m.End == "done": // an extension of pi's can also take it, without a run
				r.reported(o, true)
				pause = 0
				continue
			case m.End != "":
				r.reported(o, false)
				backOff()
				continue
			case m.known:
				continue // it waits for pi's next step
			case !running:
				r.reported(o, false) // a later report says it together with what is new by then
				continue
			}
		}
		if !running || h.RunsWithoutPerson == nil || h.Phase != nil && *h.Phase == "conflict" {
			continue
		}
		// The host takes reports again at once after the person has written. If it refused for another reason, only time helps.
		if written := *h.RunsWithoutPerson < refusedAt; time.Now().Before(notBefore) && !written {
			continue
		}
		refusedAt = 0
		if sending == nil {
			if sending = r.nextReport(o); sending == nil {
				continue
			}
		}
		_, err := askHost(h, map[string]any{
			"op": "send", "text": sending.Text, "mode": "auto", "message": sending.ID,
			"from": sending.From, "fromSession": ref{Session: sending.Session},
		}, nil)
		if why, refused := errors.AsType[refusal](err); refused {
			if m, _, err := r.whatBecame(from, sending.ID); err == nil && !m.known {
				log.Printf("a report to %q has to wait: %v", from, why)
				refusedAt = *h.RunsWithoutPerson
				r.reported(o, false)
				backOff()
			}
		}
		// The host's file says the rest, also after an error.
	}
}

// endReports says whether a session has no more reports to get, and then forgets its outbox.
func (r *Runner) endReports(from string, o *outbox) bool {
	_, listed := r.get(from)
	r.reporting.Lock()
	defer r.reporting.Unlock()
	if listed && (len(o.Waits) > 0 || o.Sending != nil) {
		return false
	}
	delete(r.outboxes, from)
	r.saveOrLog()
	return true
}

func (r *Runner) sending(o *outbox) *report {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	return o.Sending
}

// reported notes that pi has taken the report that was on its way, or that it will not.
func (r *Runner) reported(o *outbox, taken bool) {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	if taken {
		for _, n := range o.Sending.About {
			i := slices.IndexFunc(o.Waits, isFor(n.Session, n.Message))
			if i < 0 {
				continue
			}
			if n.Ended {
				o.Waits = slices.Delete(o.Waits, i, i+1)
			} else {
				o.Waits[i].Questions = n.Questions
			}
		}
	}
	o.Sending = nil
	r.saveOrLog()
}

// nextReport puts all that is new for the session into one report, and writes it down.
// It returns nil if nothing is new.
func (r *Runner) nextReport(o *outbox) *report {
	r.reporting.Lock()
	waits := slices.Clone(o.Waits)
	r.reporting.Unlock()
	rep := &report{ID: "report-" + rand.Text()}
	var lines []string
	titles := map[string]string{} // by session
	var unneeded []wait
	for _, w := range waits {
		var m message
		var state string
		if w.Removed != nil {
			m, state = w.Removed.message, stateRemoved
			if w.Removed.Archived {
				state = stateArchived
			}
		} else {
			var err error
			if m, state, err = r.whatBecame(w.Session, w.Message); err != nil {
				log.Printf("could not read what became of a message: %v", err)
				continue
			}
			if !m.known && (m.End != "" || state == stateRemoved) { // it never went out, and its sender heard that, or ended before it could
				unneeded = append(unneeded, w)
				continue
			}
		}
		if w.Stopped && m.End != "" && m.End != "done" {
			unneeded = append(unneeded, w)
			continue
		}
		if m.End == "" && len(m.Questions) <= w.Questions {
			continue
		}
		title := r.title(w.Session)
		if w.Removed != nil {
			title = w.Removed.Title
		}
		titles[w.Session] = title
		lines = append(lines, describe(fmt.Sprintf("the session %q (%s)", title, w.Session), w, m, state)...)
		rep.About = append(rep.About, news{w.Session, w.Message, len(m.Questions), m.End != ""})
	}

	r.reporting.Lock()
	defer r.reporting.Unlock()
	if len(unneeded) > 0 {
		o.Waits = slices.DeleteFunc(o.Waits, func(w wait) bool {
			return slices.ContainsFunc(unneeded, func(u wait) bool { return isFor(u.Session, u.Message)(w) })
		})
		r.saveOrLog()
	}
	if len(rep.About) == 0 {
		return nil
	}
	rep.Session = rep.About[0].Session
	rep.From = titles[rep.Session]
	if n := len(titles); n > 1 {
		rep.From = fmt.Sprintf("%d sessions", n) // the app knows such a report by this (User.tsx)
	}
	rep.Text = lines[0]
	if len(lines) > 1 {
		rep.Text = "- " + strings.Join(lines, "\n- ")
	}
	o.Sending = rep
	if err := r.saveReports(); err != nil {
		log.Printf("could not write down a report: %v", err)
		o.Sending = nil // it would get another ID after the runner's end, and arrive twice
		return nil
	}
	return rep
}

// describe says what is new about a message, one sentence or two for each question and for its end.
func describe(session string, w wait, m message, state string) (lines []string) {
	for _, question := range m.Questions[min(w.Questions, len(m.Questions)):] {
		lines = append(lines, fmt.Sprintf("In the run with your message %s, %s has asked the person, who alone can answer: %s", w.Message, session, question))
	}
	if m.End == "" {
		return lines
	}
	end := map[string]string{
		"done":    "The run with your message %s in %s has finished.",
		"failed":  "The run with your message %s in %s has failed.",
		"stopped": "The run with your message %s in %s was stopped.",
		"lost":    "Your message %s did not reach the agent in %s.",
	}[m.End]
	if end == "" {
		end = "The run with your message %s in %s has ended."
	}
	line := fmt.Sprintf(end, w.Message, session)
	switch state {
	case stateClosed:
		line += " The session is closed."
	case stateRemoved:
		line += " The session was removed."
	case stateArchived:
		line += " The session was archived."
	}
	return append(lines, line)
}
