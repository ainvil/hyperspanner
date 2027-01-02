package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// What the program of a part and the rest of the plugin say to each other, which passes through here.
// The records are those of program/records.ts, and server/docs/protocol.md says what the server gets.

const (
	// maxUpdate is for the value of an update, which has to fit into a record of the control connection.
	maxUpdate = 16 << 10
	// updatePause is the mean time between two updates of a program, after the first ones of updateBurst.
	updatePause = 10 * time.Millisecond
	updateBurst = time.Second
	// maxSlow is how many calls to machine parts and requests about sessions of a program can wait for their answers. One more fails.
	maxSlow = 100
	// waitingEvents is how many events can wait for a program that does not read.
	waitingEvents = 1000
)

// eventsMissed tells a program to look for itself at how things are.
var eventsMissed = json.RawMessage(`{"type":"events_missed"}`)

// programRecord is a line of a program.
type programRecord struct {
	T, ID, Error, Op, Key string
	Value                 json.RawMessage
}

// toProgram is a record for a program, without the value or the arguments.
type toProgram struct {
	T        string `json:"t"`
	ID       string `json:"id"`
	Function string `json:"function,omitempty"`
	Error    string `json:"error,omitempty"`
	// By is the agent that calls a tool. Without it, the call is one of another part of the plugin.
	By *wire.Caller `json:"by,omitempty"`
}

// programRun is one run of a program.
type programRun struct {
	plugin string
	host   programHost
	ctx    context.Context // ends with the run
	out    chan []byte     // what write sends
	events chan []byte     // the same for events, for which nobody waits
	missed atomic.Bool     // events were dropped, and the program does not know yet
	asking sync.Mutex      // held while the server does what the program has asked for
	// slow has a value for each call to a machine part and each request about sessions, which can take minutes, and does not hold up the rest.
	slow  chan struct{}
	paced time.Time // up to when the updates so far have used their time

	mu      sync.Mutex
	waiting map[string]chan programRecord // for the answers to calls, by their IDs
}

func newProgramRun(ctx context.Context, h programHost, plugin string) *programRun {
	return &programRun{plugin: plugin, host: h, ctx: ctx, out: make(chan []byte), events: make(chan []byte, waitingEvents), slow: make(chan struct{}, maxSlow), waiting: map[string]chan programRecord{}}
}

// write sends the records to the program until its run ends.
// If the program hangs, this waits for it, and so do the answers to what it has asked for. A call gives up after a minute.
func (r *programRun) write(to *os.File) {
	for {
		var line []byte
		select {
		case line = <-r.out:
		case line = <-r.events:
			if len(r.events) == 0 && r.missed.Swap(false) { // after all that came before those
				line = append(line, eventLine(eventsMissed)...)
			}
		case <-r.ctx.Done():
			return
		}
		if _, err := to.Write(line); err != nil {
			return
		}
	}
}

// event passes an event on. It waits for nothing: a program that does not read misses events, and hears of that once it reads again.
func (r *programRun) event(event json.RawMessage) {
	select {
	case r.events <- eventLine(event):
	default:
		r.missed.Store(true)
	}
}

func eventLine(event json.RawMessage) []byte {
	line, err := lineWith(map[string]string{"t": "event"}, "event", event)
	if err != nil {
		panic(err) // a text is always JSON
	}
	return line
}

func lineWith(record any, field string, value json.RawMessage) ([]byte, error) {
	line, err := wire.JSONWith(record, field, value)
	return append(bytes.ReplaceAll(line, []byte("\n"), []byte(" ")), '\n'), err // one in JSON is only between its parts
}

// send has write send a record with this field, unless ctx or the run ends before.
func (r *programRun) send(ctx context.Context, record toProgram, field string, value json.RawMessage) {
	line, err := lineWith(record, field, value)
	if err != nil {
		log.Printf("could not write a record for the plugin %s: %v", r.plugin, err)
		return
	}
	select {
	case r.out <- line:
	case <-ctx.Done():
	case <-r.ctx.Done():
	}
}

// take does what a record of the program says. The program's next record waits for it, so nothing piles up here.
func (r *programRun) take(record programRecord) {
	switch record.T {
	case "answer":
		r.mu.Lock()
		defer r.mu.Unlock()
		if answer, ok := r.waiting[record.ID]; ok {
			delete(r.waiting, record.ID)
			answer <- record
		}
	case "update":
		r.update(record.Value)
	case "ask":
		done := r.asking.Unlock
		if record.Op == "machine_call" || isAboutSessions(record.Op) {
			select {
			case r.slow <- struct{}{}:
			default:
				go r.send(r.ctx, toProgram{T: "answer", ID: record.ID, Error: fmt.Sprintf("%d calls to machines and requests about sessions still wait for their answers.", maxSlow)}, "value", nil)
				return
			}
			done = func() { <-r.slow }
		} else {
			r.asking.Lock()
		}
		go func() {
			answer := toProgram{T: "answer", ID: record.ID}
			value, err := r.host.ask(r.ctx, r.plugin, record)
			done() // before the program has read the answer, for which it may have to get rid of its next record
			if err != nil {
				answer.Error = err.Error()
			}
			r.send(r.ctx, answer, "value", value)
		}()
	}
}

// update passes on an update. A program that sends too many waits, and holds up no other one.
func (r *programRun) update(value json.RawMessage) {
	if len(value) == 0 || len(value) > maxUpdate {
		return // not from the module hyperspanner/program
	}
	now := time.Now()
	if early := now.Add(-updateBurst); r.paced.Before(early) {
		r.paced = early
	}
	r.paced = r.paced.Add(updatePause)
	if wait := r.paced.Sub(now); wait > 0 {
		select {
		case <-time.After(wait):
		case <-r.ctx.Done():
			return
		}
	}
	r.host.sendUpdate(r.plugin, value)
}

// call calls a function of the program, whose answer has a Value or an Error. It returns nil if ctx has ended before.
func (r *programRun) call(ctx context.Context, id string, q wire.Call) *programRecord {
	answer := make(chan programRecord, 1)
	r.mu.Lock()
	r.waiting[id] = answer
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.waiting, id)
	}()
	r.send(ctx, toProgram{T: "call", ID: id, Function: q.Function, By: q.By}, "args", q.Args)
	select {
	case a := <-answer:
		return &a
	case <-r.ctx.Done():
		return &programRecord{Error: "This part of the plugin has ended before it answered."}
	case <-ctx.Done():
		return nil
	}
}

func (h *pluginHost) sendUpdate(plugin string, value json.RawMessage) {
	h.mu.Lock()
	conn := h.conn
	h.mu.Unlock()
	if conn == nil {
		return
	}
	// As long as this waits for the server, the program waits too.
	if b, err := wire.JSONWith(map[string]string{"t": "update", "plugin": plugin}, "value", value); err == nil {
		conn.WriteLongJSON(b)
	}
}

// call has the program of a server part answer a call.
func (h *pluginHost) call(ctx context.Context, s savedServer, id, plugin string) {
	answerCall(ctx, s, "/api/plugin-host", id, plugin, func(ctx context.Context, q wire.Call) *programRecord {
		h.mu.Lock()
		p := h.programs[plugin]
		h.mu.Unlock()
		if p != nil {
			if run, _ := p.running(); run != nil {
				return run.call(ctx, id, q)
			}
		}
		return &programRecord{Error: "The server part does not run."}
	})
}

// answerCall fetches the call that the server has told of, has a program answer it, and sends the answer.
// If call returns nil, there is none, since ctx has ended.
func answerCall(ctx context.Context, s savedServer, below, id, plugin string, call func(context.Context, wire.Call) *programRecord) {
	ctx, cancel := context.WithTimeout(ctx, wire.CallTimeout)
	defer cancel()
	path := below + "/calls/" + url.PathEscape(id)
	b, err := fetch(ctx, s, http.MethodGet, path, nil)
	var q wire.Call
	if err == nil {
		err = json.Unmarshal(b, &q)
	}
	answer := &programRecord{Error: "This part of the plugin could not get the call from the server."}
	if err != nil {
		log.Printf("could not get a call for the plugin %s: %v", plugin, err)
	} else {
		answer = call(ctx, q)
	}
	if answer == nil {
		return // the server has given up too
	}
	said := map[string]string{}
	if answer.Error != "" {
		said["error"] = answer.Error
	}
	if b, err = wire.JSONWith(said, "value", answer.Value); err == nil {
		_, err = fetch(ctx, s, http.MethodPut, path, b)
	}
	if err != nil && ctx.Err() == nil && refusedWith(err) != "no_call" { // whoever has called can have gone away
		log.Printf("could not send the answer of the plugin %s: %v", plugin, err)
	}
}

func (h *pluginHost) ask(ctx context.Context, plugin string, q programRecord) (json.RawMessage, error) {
	if isAboutSessions(q.Op) {
		return sessionsFrom{server: h.server, below: "/api/plugin-host"}.ask(ctx, plugin, q)
	}
	store := "/api/plugin-host/plugins/" + url.PathEscape(plugin) + "/store"
	value := store + "/value?key=" + url.QueryEscape(q.Key)
	var b []byte
	var err error
	switch q.Op {
	case "store_get":
		b, err = fetch(ctx, h.server, http.MethodGet, value, nil)
	case "store_set":
		_, err = fetch(ctx, h.server, http.MethodPut, value, q.Value)
	case "store_delete":
		_, err = fetch(ctx, h.server, http.MethodDelete, value, nil)
	case "store_keys":
		b, err = fetch(ctx, h.server, http.MethodGet, store, nil)
	case "identity":
		token, err := askIdentity(ctx, h.server, "/api/plugin-host/identity", q.Key)
		if err != nil {
			return nil, err
		}
		return json.Marshal(token)
	case "machine_call":
		return h.callMachine(ctx, plugin, q.Value)
	default:
		err = fmt.Errorf("the plugin host does not know %q", q.Op)
	}
	if err != nil || b == nil {
		return nil, err
	}
	var answer struct{ Value json.RawMessage }
	if json.Unmarshal(b, &answer) != nil {
		return nil, errors.New("the server's answer is damaged")
	}
	return answer.Value, nil
}

// callMachine calls the machine part of the plugin. With wake, it waits for a machine that has to start first.
func (h *pluginHost) callMachine(ctx context.Context, plugin string, value json.RawMessage) (json.RawMessage, error) {
	var q struct {
		Machine string
		Wake    bool
		wire.Call
	}
	if err := json.Unmarshal(value, &q); err != nil {
		return nil, fmt.Errorf("the call is damaged: %w", err)
	}
	body, err := wire.JSONWith(map[string]string{"function": q.Function}, "args", q.Args)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/plugin-host/plugins/%s/machines/%s/call?wake=%t", url.PathEscape(plugin), url.PathEscape(q.Machine), q.Wake)
	b, err := onceAwake(ctx, func() ([]byte, error) {
		return fetchWithin(ctx, wire.CallTimeout+10*time.Second, h.server, http.MethodPost, path, body)
	})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Value json.RawMessage
		Error string
	}
	if err := json.Unmarshal(b, &answer); err != nil {
		return nil, errors.New("the server's answer is damaged")
	}
	if answer.Error != "" {
		return nil, errors.New(answer.Error)
	}
	return answer.Value, nil
}

// fetch returns the body of the answer, which is nil if the server has nothing to say.
func fetch(ctx context.Context, s savedServer, method, path string, body []byte) ([]byte, error) {
	return fetchWithin(ctx, 30*time.Second, s, method, path, body)
}

func fetchWithin(ctx context.Context, limit time.Duration, s savedServer, method, path string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	kind := ""
	if body != nil {
		kind = "application/json"
	}
	res, err := ask(ctx, s, method, path, kind, body)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		return io.ReadAll(res.Body)
	}
	return nil, wire.ReadRefusal(res)
}

// records takes what a program writes apart into its lines. What is not a record goes to the log.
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
