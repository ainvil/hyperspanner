package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// The plugin host runs the server parts of all plugins of one person, in a container of its own (runner/internal/runner/pluginhost.go).
// It has a key, which opens only the addresses below /api/plugin-host. The server parts can read that key.

// pluginHost is the plugin host of a person.
type pluginHost struct{ owner string }

// key is that of its connections in conns, and of the changes to what it runs.
func (h pluginHost) key() string { return "plugin host of " + h.owner }

// ServerPart is how the server part of a plugin is.
type ServerPart struct {
	State string `json:"state"` // one of these, or of wire.Program
	Error string `json:"error"` // why its program has failed, or empty
}

const (
	partAsks         = "asks"          // it waits for the person's yes, also for the other kinds of parts
	partNoHost       = "no_host"       // no plugin host has ever joined
	partNotConnected = "not_connected" // the plugin host is away
)

// partAllowed is for a machine part or a part for the agent: each machine can run it, and the server does not know whether one does.
const partAllowed = "allowed"

// partKind is a part of a plugin that runs outside of the apps. It begins the names of its columns.
type partKind string

const (
	ofServer  partKind = "server"  // it runs in the plugin host
	ofMachine partKind = "machine" // it runs on the machines
	ofAgent   partKind = "agent"   // pi loads it in each session (agentparts.go)
)

// describePlugins fills in what the database does not know.
func (s *server) describePlugins(ctx context.Context, owner string, plugins []Plugin) error {
	host := s.hosts.get(owner)
	away := partNotConnected
	if host == nil {
		joined, err := s.store.hasPluginHost(ctx, owner)
		if err != nil {
			return err
		}
		if !joined {
			away = partNoHost
		}
	}
	for i := range plugins {
		p := &plugins[i]
		switch {
		case p.serverHash == nil:
		case !p.serverYes:
			p.Server = &ServerPart{State: partAsks}
		case host == nil:
			p.Server = &ServerPart{State: away}
		default:
			p.Server = &ServerPart{State: wire.ProgramStarts}
			if said, ok := host.programs.Load(p.ID); ok && said.(wire.Program).Hash == *p.serverHash {
				p.Server = &ServerPart{said.(wire.Program).State, said.(wire.Program).Error}
			}
		}
	}
	return nil
}

func (s *server) authorizePluginHost(r *http.Request) (pluginHost, error) {
	key := secretOf(r)
	if key == "" {
		return pluginHost{}, refusedNoKey
	}
	ctx, cancel := checking(r)
	defer cancel()
	return s.store.usePluginHostKey(ctx, key, s.Allowed)
}

// joinPluginHost exchanges a token for a key. The plugin host before it loses its connection.
func (s *server) joinPluginHost(w http.ResponseWriter, r *http.Request) {
	var q struct{ Token string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil || q.Token == "" {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	key := newSecret()
	h, err := s.store.takePluginHostToken(ctx, q.Token, key, s.Allowed)
	if err != nil {
		fail(w, err)
		return
	}
	s.conns.end(h.key(), closeReplaced)
	s.changes.tell(h.owner)
	slog.Info("plugin host joined", "person", h.owner)
	answer(w, http.StatusOK, map[string]any{"key": key})
}

// pluginHostControl is the control connection of a plugin host.
func (s *server) pluginHostControl(w http.ResponseWriter, r *http.Request, h pluginHost) {
	l, err := s.newLink(h.key(), func() error { _, err := s.authorizePluginHost(r); return err })
	if err != nil {
		fail(w, err)
		return
	}
	defer l.close()
	c := &runnerLink{link: l, ready: make(chan struct{})}
	if err := s.hosts.claim(h.owner, c); err != nil {
		fail(w, err)
		return
	}
	defer s.changes.tell(h.owner)
	defer s.hosts.leave(h.owner, c)
	if err := l.accept(w, r); err != nil {
		slog.Warn("no WebSocket", "pluginHost", h.owner, "error", err)
		return
	}
	var hello struct{ T, Version string }
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	if err := l.conn.ReadRecord(ctx, &hello); err != nil || hello.T != "hello" {
		l.end(websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "the first record has to be the hello"})
		return
	}
	if err := l.conn.WriteRecord(s.welcome()); err != nil {
		l.end(err)
		return
	}
	s.updates.follow(l, h.key())
	close(c.ready)
	slog.Info("plugin host connected", "person", h.owner, "version", hello.Version)
	s.changes.tell(h.owner)
	// The list itself can be longer than a record.
	go s.afterChanges(l, h.key(), func() error { return l.conn.WriteRecord(map[string]any{"t": "plugins"}) })
	for {
		var q struct {
			T string
			wire.Program
			Value json.RawMessage
		}
		if err := l.conn.ReadRecord(context.Background(), &q); err != nil {
			l.end(err)
			break
		}
		switch q.T {
		case "program":
			c.programs.Store(q.Plugin, q.Program)
			s.changes.tell(h.owner)
		case "update":
			s.updates.send(h.owner, q.Plugin, "", q.Value)
		}
	}
	slog.Info("plugin host lost", "person", h.owner, "why", context.Cause(l.ctx))
}

// serverParts lists what the plugin host has to run.
func (s *server) serverParts(w http.ResponseWriter, r *http.Request, h pluginHost) {
	list, err := s.store.parts(r.Context(), h.owner, ofServer)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"plugins": list})
}

func (s *server) serverCode(w http.ResponseWriter, r *http.Request, h pluginHost) {
	code, err := s.store.partCode(r.Context(), h.owner, ofServer, r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		fail(w, err)
		return
	}
	answerCode(w, code)
}

func answerCode(w http.ResponseWriter, code []byte) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(code)))
	w.Write(code)
}

// allowPart takes the person's yes to one part of a plugin.
func (s *server) allowPart(kind partKind) func(http.ResponseWriter, *http.Request, App) {
	return func(w http.ResponseWriter, r *http.Request, app App) { s.allowPartOf(w, r, app, kind) }
}

func (s *server) allowPartOf(w http.ResponseWriter, r *http.Request, app App, kind partKind) {
	// The link that the person was asked about. Without one, they were asked about the build of an old mod.
	var q place
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	if err := s.store.allowPart(ctx, app.owner, id, kind, q); err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner, pluginHost{app.owner}.key())
	slog.Info("part of a plugin allowed", "part", kind, "plugin", id, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}

// pluginLog has the plugin host send the log of a plugin's program, which the server does not keep.
func (s *server) pluginLog(w http.ResponseWriter, r *http.Request, app App) {
	c := s.hosts.get(app.owner)
	if c == nil {
		fail(w, refusedNoPluginHost)
		return
	}
	c.sendLog(w, r, refusedNoPluginHost, refusedHostSilent)
}

// sendLog answers with the log that the plugin host or runner sends. The refusals are for one that is away or does not answer.
func (c *runnerLink) sendLog(w http.ResponseWriter, r *http.Request, away, silent error) {
	sent, err := c.askLog(r.Context(), map[string]any{"t": "log", "plugin": r.PathValue("id")}, away, silent)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"log": sent.text})
}

// sentLog is the end of a program's output. The step is that of the script that has printed it, if it is one of a project or of personal/.
type sentLog struct{ step, text string }

// askLog sends the record, and waits for the log that it asks for.
func (c *runnerLink) askLog(ctx context.Context, record map[string]any, away, silent error) (log sentLog, err error) {
	id, sent := newSecret(), make(chan sentLog, 1)
	c.asked.Store(id, sent)
	defer c.asked.Delete(id)
	record["id"] = id
	if err := c.conn.WriteRecord(record); err != nil {
		return log, away
	}
	select {
	case log = <-sent:
		return log, nil
	case <-time.After(answerTimeout):
		return log, silent
	case <-c.ctx.Done():
		return log, away
	case <-ctx.Done(): // nobody is there to read it
		return log, silent
	}
}

func (s *server) takeLog(w http.ResponseWriter, r *http.Request, h pluginHost) {
	s.hosts.get(h.owner).takeLog(w, r)
}

// takeLog takes the log that askLog has asked for with this ID. The connection can have ended, and is then nil.
func (c *runnerLink) takeLog(w http.ResponseWriter, r *http.Request) {
	text, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wire.MaxLogBytes))
	if err != nil {
		fail(w, refusedRequest)
		return
	}
	if c != nil {
		if sent, ok := c.asked.LoadAndDelete(r.PathValue("id")); ok {
			sent.(chan sentLog) <- sentLog{r.URL.Query().Get("step"), strings.ToValidUTF8(string(text), "")}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	fail(w, refusedNoCall)
}

// pluginHostStanding says in a few words how the person's plugin host is.
func (s *server) pluginHostStanding(ctx context.Context, owner string) (string, error) {
	if s.hosts.get(owner) != nil {
		return "Connected", nil
	}
	joined, err := s.store.hasPluginHost(ctx, owner)
	if joined {
		return "Not connected", err
	}
	return "None has joined yet", err
}

func (s *server) pluginHostPage(w http.ResponseWriter, r *http.Request, app App) {
	standing, err := s.pluginHostStanding(r.Context(), app.owner)
	if err != nil {
		showRefusal(w, err, "/")
		return
	}
	page := struct{ Standing, Identity string }{Standing: standing}
	if s.Identity != nil {
		page.Identity = pluginHost{app.owner}.identity()
	}
	show(w, http.StatusOK, "Plugin host", "/", "plugin-host", page)
}

// pluginHostTokenOnPage shows a new token the only time that anybody sees it.
func (s *server) pluginHostTokenOnPage(w http.ResponseWriter, r *http.Request, app App) {
	token := newSecret()
	if err := s.store.renewPluginHostToken(r.Context(), app.owner, token); err != nil {
		showRefusal(w, err, "/plugin-host")
		return
	}
	slog.Info("plugin host gets a new token", "person", app.owner, "by", app.ID)
	show(w, http.StatusOK, "Token for the plugin host", "/plugin-host", "plugin-host-token", token)
}

// What the database has of plugin hosts and server parts.

func (s *store) renewPluginHostToken(ctx context.Context, owner, token string) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO plugin_hosts (owner, token_hash, token_expires) VALUES ($1, $2, now() + interval '1 hour')
		ON CONFLICT (owner) DO UPDATE SET token_hash = excluded.token_hash, token_expires = excluded.token_expires`, owner, hash(token))
	return err
}

// takePluginHostToken uses up the token, and replaces the key of the person's plugin host.
func (s *store) takePluginHostToken(ctx context.Context, token, key string, allowed []string) (h pluginHost, err error) {
	err = s.db.QueryRow(ctx, `
		UPDATE plugin_hosts SET key_hash = $2, token_hash = NULL, token_expires = NULL FROM people
		WHERE token_hash = $1 AND token_expires > now() AND people.id = owner AND issuer = $3 AND sub = ANY($4)
		RETURNING owner`, hash(token), hash(key), s.issuer, allowed).Scan(&h.owner)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedHostToken
	}
	return h, err
}

func (s *store) usePluginHostKey(ctx context.Context, key string, allowed []string) (h pluginHost, err error) {
	var isAllowed bool
	err = s.db.QueryRow(ctx, `
		SELECT owner, issuer = $2 AND sub = ANY($3) FROM plugin_hosts JOIN people ON people.id = owner WHERE key_hash = $1`,
		hash(key), s.issuer, allowed).Scan(&h.owner, &isAllowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return pluginHost{}, refusedUnknownHostKey
	}
	if err == nil && !isAllowed {
		return pluginHost{}, refusedPerson
	}
	return h, err
}

// hasPluginHost says whether one has joined.
func (s *store) hasPluginHost(ctx context.Context, owner string) (joined bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM plugin_hosts WHERE owner = $1 AND key_hash IS NOT NULL)`, owner).Scan(&joined)
	return joined, err
}

// of puts the kind into the names of the columns in a query, in place of each "part_".
func (kind partKind) of(sql string) string { return strings.ReplaceAll(sql, "part_", string(kind)+"_") }

// parts are those of a kind that can run, each after the person's yes.
func (s *store) parts(ctx context.Context, owner string, kind partKind) ([]wire.Part, error) {
	rows, _ := s.db.Query(ctx, kind.of(`
		SELECT id, part_hash FROM `+runningPlugins+` WHERE part_hash IS NOT NULL AND part_yes ORDER BY created, id`), owner)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[wire.Part])
}

func (s *store) partCode(ctx context.Context, owner string, kind partKind, id, hash string) (code []byte, err error) {
	err = s.db.QueryRow(ctx, kind.of(`
		SELECT part_code FROM `+runningPlugins+` WHERE id = $2 AND part_hash = $3 AND part_yes`), owner, id, hash).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoPlugin
	}
	return code, err
}

// allowPart keeps the person's yes, if the plugin still has the link that they were told, or none if at is empty.
func (s *store) allowPart(ctx context.Context, owner, id string, kind partKind, at place) error {
	sql, args := `
		UPDATE linked_folders SET part_yes = 'link'
		WHERE owner = $1 AND plugin = $2 AND machine::text = $3 AND folder = $4 AND part_hash IS NOT NULL RETURNING plugin`, []any{owner, id, at.Machine, at.Folder}
	if at == (place{}) {
		sql, args = `
			UPDATE plugins SET part_yes = 'build'
			WHERE owner = $1 AND id = $2 AND part_hash IS NOT NULL AND NOT EXISTS (SELECT FROM linked_folders WHERE owner = $1 AND plugin = $2)
			RETURNING id`, []any{owner, id}
	}
	if _, err := s.ofPlugin(ctx, kind.of(sql), args...); err != refusedNoPlugin {
		return err
	}
	if err := s.hasPlugin(ctx, owner, id); err != nil {
		return err
	}
	return refusedOtherPart
}

// pluginHostMachines lists the person's machines for the server parts of plugins.
func (s *server) pluginHostMachines(w http.ResponseWriter, r *http.Request, h pluginHost) {
	list, err := s.otherMachines(r.Context(), h.owner)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"machines": list})
}

// connectPluginHost joins the plugin host to the runner of one of the person's machines, for a server part.
// The runner lets it do only what a plugin may do with sessions.
func (s *server) connectPluginHost(w http.ResponseWriter, r *http.Request, h pluginHost) {
	m, err := s.store.machine(r.Context(), h.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	check := func() error { _, err := s.authorizePluginHost(r); return err }
	s.connect(w, r, asker{key: h.key(), check: check, record: map[string]any{"plugins": true}, needs: knowsPlugins}, m)
}
