package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The calls from the apps to the server parts of plugins, the updates from these to the apps, and the store.
// The calls to machine parts go the same way (machineparts.go).
// What comes with the key of a plugin host can come from any server part, also in the name of another one.

const (
	// callRoom is for the rest of a call or an answer, beside a value of wire.MaxCallBytes.
	callRoom = 64 << 10
	// maxOpenCalls is how many calls of one plugin can wait for their answers, in case it hangs.
	maxOpenCalls = 100
	// waitingUpdates is how many updates can wait for an app that reads slowly. Each program can send a hundred at once.
	waitingUpdates = 1000
)

// partCall is a call that waits for its answer.
type partCall struct {
	plugin string
	body   []byte // a wire.Call as JSON
	answer chan []byte
}

// partCalls has the calls that wait for a plugin host or a runner, by their IDs.
type partCalls struct {
	mu   sync.Mutex
	open map[string]*partCall
}

func (c *partCalls) add(id string, call *partCall) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	same := 0
	for _, other := range c.open {
		if other.plugin == call.plugin {
			same++
		}
	}
	if same >= maxOpenCalls {
		return refusedTooManyCalls
	}
	if c.open == nil {
		c.open = map[string]*partCall{}
	}
	c.open[id] = call
	return nil
}

func (c *partCalls) get(id string) *partCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open[id]
}

// take returns the call, or nil if nobody waits for it any more.
func (c *partCalls) take(id string) *partCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	call := c.open[id]
	delete(c.open, id)
	return call
}

// callServerPart has the server part of a plugin answer a call of the app. The answer has a value, or the error of the function.
func (s *server) callServerPart(w http.ResponseWriter, r *http.Request, app App) {
	answerCall(w, r, readCall, func(ctx context.Context, body []byte) ([]byte, error) {
		return s.callPart(ctx, app.owner, r.PathValue("id"), body)
	})
}

// answerCall reads a call, and answers with what it returns within wire.CallTimeout.
func answerCall(w http.ResponseWriter, r *http.Request, read func(http.ResponseWriter, *http.Request) ([]byte, error), call func(ctx context.Context, body []byte) ([]byte, error)) {
	// Otherwise the server's limit for reading would end the request while the function runs.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * wire.CallTimeout)); err != nil {
		fail(w, err)
		return
	}
	body, err := read(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), wire.CallTimeout)
	defer cancel()
	answered, err := call(ctx, body)
	if ctx.Err() != nil {
		err = refusedCallTime
	}
	if err != nil {
		fail(w, err)
		return
	}
	answerJSON(w, answered)
}

// readCall refuses a call in the name of an agent, which only callTool makes.
func readCall(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := readCallBody(w, r)
	if err != nil {
		return nil, err
	}
	var q wire.Call
	if json.Unmarshal(body, &q) != nil || q.By != nil || q.Function == "" || len(q.Args) == 0 || q.Args[0] != '[' {
		return nil, refusedRequest
	}
	if len(q.Args) > wire.MaxCallBytes {
		return nil, refusedTooLong
	}
	return body, nil
}

func readCallBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wire.MaxCallBytes+callRoom))
	var tooLong *http.MaxBytesError
	if errors.As(err, &tooLong) {
		return nil, refusedTooLong
	}
	if err != nil {
		return nil, refusedRequest
	}
	return body, nil
}

func (s *server) callPart(ctx context.Context, owner, plugin string, body []byte) ([]byte, error) {
	host, err := s.runningPart(ctx, owner, plugin)
	if err != nil {
		return nil, err
	}
	return host.callProgram(ctx, plugin, "", body, refusedNoPluginHost)
}

// callProgram has the plugin host or runner call a program of this plugin. A runner also gets the hash of the build that has to answer.
// The refusal is for one that goes away.
func (c *runnerLink) callProgram(ctx context.Context, plugin, hash string, body []byte, away error) ([]byte, error) {
	id, call := newSecret(), &partCall{plugin, body, make(chan []byte, 1)}
	if err := c.called.add(id, call); err != nil {
		return nil, err
	}
	defer c.called.take(id)
	record := map[string]any{"t": "call", "id": id, "plugin": plugin}
	if hash != "" {
		record["hash"] = hash
	}
	// The other end fetches the call, which can be longer than a record.
	if err := c.conn.WriteRecord(record); err != nil {
		return nil, away
	}
	select {
	case answer := <-call.answer:
		return answer, nil
	case <-c.ctx.Done():
		return nil, away
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// runningPart returns the plugin host once it runs the plugin's current server part.
// Apps load a new app part at the same time, which would otherwise call the server part from before.
func (s *server) runningPart(ctx context.Context, owner, plugin string) (*runnerLink, error) {
	changed, leave := s.changes.follow(owner)
	defer leave()
	for {
		hash, err := runningHash(ctx, s.store.db, owner, plugin, ofServer)
		if err != nil {
			return nil, err
		}
		host := s.hosts.get(owner)
		if host == nil {
			return nil, refusedNoPluginHost
		}
		if said, ok := host.programs.Load(plugin); ok && said.(wire.Program).Hash == hash {
			switch said.(wire.Program).State {
			case wire.ProgramRuns:
				return host, nil
			case wire.ProgramFailed:
				return nil, refusedPartFailed
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *server) giveCall(w http.ResponseWriter, r *http.Request, h pluginHost) {
	s.hosts.get(h.owner).giveCall(w, r)
}

// giveCall gives the plugin host or runner the call that it was told of. Its connection can have ended, and is then nil.
func (c *runnerLink) giveCall(w http.ResponseWriter, r *http.Request) {
	if c != nil {
		if call := c.called.get(r.PathValue("id")); call != nil {
			answerJSON(w, call.body)
			return
		}
	}
	fail(w, refusedNoCall)
}

func (s *server) takeAnswer(w http.ResponseWriter, r *http.Request, h pluginHost) {
	s.hosts.get(h.owner).takeAnswer(w, r)
}

// takeAnswer takes the answer to such a call.
func (c *runnerLink) takeAnswer(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wire.MaxCallBytes+callRoom))
	var q struct {
		Value json.RawMessage
		Error string
	}
	if err != nil || json.Unmarshal(body, &q) != nil {
		fail(w, refusedRequest)
		return
	}
	if len(q.Value) > wire.MaxCallBytes { // not from the module hyperspanner/program
		body = []byte(`{"error":"The answer has more than 1 MiB."}`)
	}
	if c != nil {
		if call := c.called.take(r.PathValue("id")); call != nil {
			call.answer <- body
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	fail(w, refusedNoCall)
}

// answerJSON answers with JSON as it is.
func answerJSON(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

// updates has what each app has yet to get, by the open control connections of each person's apps.
// Under the key of a plugin host, it has the same for that one.
type updates struct {
	mu   sync.Mutex
	apps map[string]map[*link]chan []byte
}

var errSlowApp = errors.New("the app or the plugin host does not read its updates")

// follow sends the app each update of its person's plugins, until the link ends.
func (u *updates) follow(l *link, owner string) {
	next := make(chan []byte, waitingUpdates)
	u.mu.Lock()
	if u.apps == nil {
		u.apps = map[string]map[*link]chan []byte{}
	}
	if u.apps[owner] == nil {
		u.apps[owner] = map[*link]chan []byte{}
	}
	u.apps[owner][l] = next
	u.mu.Unlock()
	go func() {
		defer func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			delete(u.apps[owner], l)
			if len(u.apps[owner]) == 0 {
				delete(u.apps, owner)
			}
		}()
		for {
			select {
			case update := <-next:
				if err := l.conn.WriteLongJSON(update); err != nil {
					l.end(err)
					return
				}
			case <-l.ctx.Done():
				return
			}
		}
	}()
}

// send and queue do not wait for an app. One that is too slow loses its connection, so that it knows that it has missed something.
// The machine is the one whose machine part has sent the update, or empty for the server part.
func (u *updates) send(owner, plugin, machine string, value json.RawMessage) {
	record := map[string]string{"t": "plugin_update", "plugin": plugin}
	if machine != "" {
		record["machine"] = machine
	}
	update, err := wire.JSONWith(record, "value", value)
	if err != nil {
		return // a text is always JSON
	}
	u.queue(owner, update)
}

// queue is for a record that is encoded already.
func (u *updates) queue(owner string, update []byte) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for l, next := range u.apps[owner] {
		select {
		case next <- update:
		default:
			l.end(errSlowApp)
		}
	}
}

// storedKeys lists the keys in the store of a plugin.
func (s *server) storedKeys(w http.ResponseWriter, r *http.Request, h pluginHost) {
	keys, err := s.store.storedKeys(r.Context(), h.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"value": keys})
}

// storedValue answers without a value if the store does not have the key.
func (s *server) storedValue(w http.ResponseWriter, r *http.Request, h pluginHost) {
	value, err := s.store.storedValue(r.Context(), h.owner, r.PathValue("id"), r.URL.Query().Get("key"))
	if err != nil {
		fail(w, err)
		return
	}
	b, err := wire.JSONWith(struct{}{}, "value", value)
	if err != nil {
		fail(w, err)
		return
	}
	answerJSON(w, b)
}

func (s *server) setStored(w http.ResponseWriter, r *http.Request, h pluginHost) {
	key := r.URL.Query().Get("key")
	value, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wire.MaxCallBytes))
	var tooLong *http.MaxBytesError
	if errors.As(err, &tooLong) {
		fail(w, refusedStoreFull)
		return
	}
	if err != nil || !json.Valid(value) || !utf8.Valid(value) || key == "" || len(key) > 1000 || !utf8.ValidString(key) || strings.Contains(key, "\x00") {
		fail(w, refusedRequest)
		return
	}
	answerDone(w, s.store.setStored(r.Context(), h.owner, r.PathValue("id"), key, string(value)))
}

func (s *server) deleteStored(w http.ResponseWriter, r *http.Request, h pluginHost) {
	answerDone(w, s.store.deleteStored(r.Context(), h.owner, r.PathValue("id"), r.URL.Query().Get("key")))
}

// What the database has of this.

// runningHash returns the hash of the part that the plugin host or the runners have to run.
func runningHash(ctx context.Context, db querier, owner, plugin string, kind partKind) (string, error) {
	var hash *string
	err := db.QueryRow(ctx, kind.of(`
		SELECT CASE WHEN part_yes THEN part_hash END FROM `+runningPlugins+` WHERE id = $2`), owner, plugin).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", refusedNoPlugin
	}
	if err != nil {
		return "", err
	}
	if hash == nil && kind == ofMachine {
		return "", refusedNoMachinePart
	}
	if hash == nil {
		return "", refusedNoServerPart
	}
	return *hash, nil
}

func (s *store) storedKeys(ctx context.Context, owner, plugin string) ([]string, error) {
	if _, err := runningHash(ctx, s.db, owner, plugin, ofServer); err != nil {
		return nil, err
	}
	rows, _ := s.db.Query(ctx, `SELECT key FROM plugin_store WHERE owner = $1 AND plugin = $2 ORDER BY key COLLATE "C"`, owner, plugin)
	return pgx.AppendRows([]string{}, rows, pgx.RowTo[string])
}

// storedValue returns nil if the store does not have the key.
func (s *store) storedValue(ctx context.Context, owner, plugin, key string) (value []byte, err error) {
	if _, err := runningHash(ctx, s.db, owner, plugin, ofServer); err != nil {
		return nil, err
	}
	err = s.db.QueryRow(ctx, `SELECT value FROM plugin_store WHERE owner = $1 AND plugin = $2 AND key = $3`, owner, plugin, key).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return value, err
}

func (s *store) setStored(ctx context.Context, owner, plugin, key, value string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Two values at the same time could otherwise both fit, and be too long together. The end of a plugin waits for this too (schema/16.sql).
		if _, err := tx.Exec(ctx, `SELECT FROM people WHERE id = $1 FOR NO KEY UPDATE`, owner); err != nil {
			return err
		}
		if _, err := runningHash(ctx, tx, owner, plugin, ofServer); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO plugin_store (owner, plugin, key, value) VALUES ($1, $2, $3, $4)
			ON CONFLICT (owner, plugin, key) DO UPDATE SET value = excluded.value`, owner, plugin, key, value); err != nil {
			return err
		}
		var size int
		if err := tx.QueryRow(ctx, `
			SELECT sum(octet_length(key) + octet_length(value)) FROM plugin_store WHERE owner = $1 AND plugin = $2`, owner, plugin).Scan(&size); err != nil {
			return err
		}
		if size > wire.MaxCallBytes {
			return refusedStoreFull
		}
		return nil
	})
}

func (s *store) deleteStored(ctx context.Context, owner, plugin, key string) error {
	if _, err := runningHash(ctx, s.db, owner, plugin, ofServer); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM plugin_store WHERE owner = $1 AND plugin = $2 AND key = $3`, owner, plugin, key)
	return err
}
