package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// changes tells the open control connections that the plugins of their person or machine have changed, or the lists of the person's machines and projects.
// Under sessionsKey(person), it tells them that a list of sessions has changed, and under projectsKey(person), it tells the runners what to set up.
type changes struct {
	mu        sync.Mutex
	followers map[string]map[chan struct{}]struct{} // by the ID of the person or machine, or by sessionsKey or projectsKey
}

// follow returns a channel that has a value after one or more changes, and the function that ends this.
func (c *changes) follow(id string) (changed <-chan struct{}, leave func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.followers == nil {
		c.followers = map[string]map[chan struct{}]struct{}{}
	}
	if c.followers[id] == nil {
		c.followers[id] = map[chan struct{}]struct{}{}
	}
	ch := make(chan struct{}, 1)
	c.followers[id][ch] = struct{}{}
	return ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.followers[id], ch)
		if len(c.followers[id]) == 0 {
			delete(c.followers, id)
		}
	}
}

func (c *changes) tell(ids ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range ids {
		for ch := range c.followers[id] {
			select {
			case ch <- struct{}{}:
			default: // it has yet to take the last change, and then reads this one too
			}
		}
	}
}

// sendLists sends the app the lists of its person's machines, plugins and projects, and the requests of agents, now and after each change, until the link ends.
func (s *server) sendLists(l *link, owner string) {
	first := true
	s.afterChanges(l, owner, func() error {
		ctx, cancel := context.WithTimeout(l.ctx, 5*time.Second)
		defer cancel()
		machines, err := s.store.machines(ctx, owner)
		var plugins []Plugin
		if err == nil {
			plugins, err = s.store.plugins(ctx, owner)
		}
		if err == nil {
			err = s.describePlugins(ctx, owner, plugins)
		}
		var projects []Project
		if err == nil {
			projects, err = s.store.projects(ctx, owner)
		}
		var requests []pluginRequest
		if err == nil {
			requests, err = s.store.requests(ctx, owner)
		}
		var projectRequests []projectRequest
		if err == nil {
			projectRequests, err = s.store.projectRequests(ctx, owner)
		}
		if err != nil {
			if l.ctx.Err() == nil {
				slog.Error("could not read the machines, plugins, projects and requests", "error", err)
			}
			return err
		}
		// Not whether each is connected: nothing tells the changes of that.
		type listed struct {
			namedMachine
			Setup *Setup `json:"setup"`
		}
		named := make([]listed, len(machines))
		for i, m := range machines {
			asks := m.Deletion != nil && m.Deletion.Step == stepAsking
			named[i] = listed{namedMachine{ID: m.ID, Name: m.Name, Asks: asks, ShortName: m.short, Web: s.webFormOf(m)}, m.Setup}
		}
		if err := l.conn.WriteLongRecord(map[string]any{"t": "machines", "machines": named}); err != nil {
			return err
		}
		if err := l.conn.WriteLongRecord(map[string]any{"t": "plugins", "plugins": plugins}); err != nil {
			return err
		}
		if err := l.conn.WriteLongRecord(map[string]any{"t": "projects", "projects": projects}); err != nil {
			return err
		}
		if err := l.conn.WriteLongRecord(map[string]any{"t": "requests", "requests": requests}); err != nil {
			return err
		}
		// On their own, since an app from before them takes each request in the record above for a branch or a folder.
		if err := l.conn.WriteLongRecord(map[string]any{"t": "project_requests", "project_requests": projectRequests}); err != nil {
			return err
		}
		if first {
			first = false
			go s.tellSessions(l, owner) // not earlier, so that the app knows the machines
		}
		return nil
	})
}

// namedMachine is a machine in the record `machines`.
type namedMachine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Asks: the deletion waits for the person's answer.
	Asks bool `json:"asks,omitempty"`
	// ShortName is the machine's name in web addresses, and for SSH. Only the apps get it.
	ShortName string `json:"shortName,omitempty"`
	// Web is the form of the machine's web addresses, as webFormOf returns it.
	Web string `json:"web,omitempty"`
}

// tellPlugins has the runner read the list of its plugins, at the same times.
// The list itself can be longer than the records that a runner takes.
func (s *server) tellPlugins(l *link, machine string) {
	s.afterChanges(l, machine, func() error {
		return l.conn.WriteRecord(map[string]any{"t": "plugins"})
	})
}

func (s *server) afterChanges(l *link, id string, tell func() error) {
	changed, leave := s.changes.follow(id)
	defer leave()
	for {
		if err := tell(); err != nil {
			l.end(err) // the other end connects again, and then gets the list
			return
		}
		select {
		case <-changed:
		case <-l.ctx.Done():
			return
		}
	}
}

// runnerPlugins lists the plugins whose folders are linked on the machine.
func (s *server) runnerPlugins(w http.ResponseWriter, r *http.Request, m Machine) {
	list, err := s.store.linkedPlugins(r.Context(), m.ID)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"plugins": list})
}

// place is a folder on a machine, as an app names it.
type place struct{ Machine, Folder string }

// readPlace has the machine's runner look for the folder, and returns its full path.
func (s *server) readPlace(w http.ResponseWriter, r *http.Request, app App) (Machine, string, error) {
	var q place
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&q); err != nil {
		return Machine{}, "", refusedRequest
	}
	if !wire.ValidFolder(q.Folder) {
		return Machine{}, "", refusedFolder
	}
	m, err := s.store.machine(r.Context(), app.owner, q.Machine)
	if err != nil {
		return Machine{}, "", err
	}
	c := s.runners.get(m.ID)
	if c == nil {
		return Machine{}, "", s.notConnected(m)
	}
	folder, err := c.findFolder(r.Context(), q.Folder)
	return m, folder, err
}

// found is a runner's answer about a folder.
type found struct{ Folder, Error string }

// findFolder asks the runner for the full path of a folder.
func (c *runnerLink) findFolder(ctx context.Context, folder string) (string, error) {
	id, answer := newSecret(), make(chan found, 1)
	c.asked.Store(id, answer)
	defer c.asked.Delete(id)
	if err := c.conn.WriteRecord(map[string]any{"t": "folder", "id": id, "folder": folder}); err != nil {
		return "", refusedNotConnected
	}
	select {
	case f := <-answer:
		if f.Error != "" {
			return "", &refusal{http.StatusBadRequest, refusedFolder.Code, f.Error}
		}
		if !wire.ValidFolder(f.Folder) {
			return "", refusedFolder
		}
		return f.Folder, nil
	case <-time.After(answerTimeout):
		return "", refusedNoAnswer
	case <-c.ctx.Done():
		return "", refusedNotConnected
	case <-ctx.Done():
		return "", refusedRequest // nobody is there to read it
	}
}

// linkPlugin links a folder to the plugin that has the folder's name.
func (s *server) linkPlugin(w http.ResponseWriter, r *http.Request, app App) {
	m, folder, err := s.readPlace(w, r, app)
	if err != nil {
		fail(w, err)
		return
	}
	id := path.Base(folder)
	if !wire.ValidRepoFolder(id) {
		fail(w, refusedPluginID)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	if err := s.store.linkPlugin(ctx, app.owner, id, m.ID, folder); err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner, m.ID)
	slog.Info("plugin linked", "plugin", id, "machine", m.ID, "folder", folder, "by", app.ID)
	s.answerPlugin(ctx, w, app.owner, id)
}

// movePlugin links an installed plugin to a folder with any name. What runs stays until that folder has a build.
func (s *server) movePlugin(w http.ResponseWriter, r *http.Request, app App) {
	m, folder, err := s.readPlace(w, r, app)
	if err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	before, err := s.store.movePlugin(ctx, app.owner, id, m.ID, folder)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner, before, m.ID)
	slog.Info("plugin moved", "plugin", id, "machine", m.ID, "folder", folder, "by", app.ID)
	s.answerPlugin(ctx, w, app.owner, id)
}

func (s *server) answerPlugin(ctx context.Context, w http.ResponseWriter, owner, id string) {
	plugins, err := s.store.plugins(ctx, owner)
	at := slices.IndexFunc(plugins, func(p Plugin) bool { return p.ID == id })
	if err == nil && at < 0 {
		err = refusedNoPlugin // removed just now
	}
	if err == nil {
		err = s.describePlugins(ctx, owner, plugins[at:at+1])
	}
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"plugin": plugins[at]})
}

// unlinkPlugin ends the link. The plugin goes on with the build that stays, and stops if there is none.
func (s *server) unlinkPlugin(w http.ResponseWriter, r *http.Request, app App) {
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	machine, err := s.store.unlinkPlugin(ctx, app.owner, id)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(app.owner, machine, pluginHost{app.owner}.key())
	slog.Info("plugin unlinked", "plugin", id, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}

// changing is the time for a change that goes on if the caller goes away, so that the apps and runners hear of it.
func changing(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
}

// pluginCode gives out the last build, if it is still the one with this hash.
func (s *server) pluginCode(w http.ResponseWriter, r *http.Request, app App) {
	code, err := s.store.pluginCode(r.Context(), app.owner, r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		fail(w, err)
		return
	}
	answerCode(w, code)
}

// saveSource takes the source of a plugin from the runner of the machine on which its folder is linked, and builds it.
func (s *server) saveSource(w http.ResponseWriter, r *http.Request, m Machine) {
	// The server has a shorter limit for other requests.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(wire.UploadTimeout)); err != nil {
		fail(w, err)
		return
	}
	archive, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bundle.MaxBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		err = refusedRequest
	}
	if err != nil {
		fail(w, err)
		return
	}
	source, err := bundle.Read(archive)
	if err != nil {
		fail(w, refusedSource(err))
		return
	}
	built, err := source.Build()
	if err = refusedBuild(err); err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	owner, err := s.store.saveBuild(ctx, m.ID, id, r.URL.Query().Get("folder"), source, built)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(owner, m.ID, pluginHost{owner}.key())
	slog.Info("plugin built", "plugin", id, "machine", m.ID, "hash", built.Hash, "bytes", len(built.App), "serverHash", built.ServerHash, "serverBytes", len(built.Server),
		"machineHash", built.MachineHash, "machineBytes", len(built.Machine),
		"agentHash", built.AgentHash, "agentBytes", len(built.Agent))
	w.WriteHeader(http.StatusNoContent)
}

// refusedBuild returns a refusal for a source that cannot be built, and any other error as it is.
func refusedBuild(err error) error {
	var bad *bundle.SourceError
	if errors.As(err, &bad) {
		return refusedSource(bad)
	}
	return err
}

func refusedSource(err error) error {
	return &refusal{http.StatusBadRequest, wire.BadSource, wire.ErrorText(err)}
}

// saveError takes the reason for which the files as they are now give no new version. The last build stays.
func (s *server) saveError(w http.ResponseWriter, r *http.Request, m Machine) {
	var q struct{ Folder, Name, Error string }
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&q)
	if err != nil || q.Error == "" || len(q.Error) > wire.MaxErrorBytes || strings.Contains(q.Error, "\x00") || q.Name != "" && !wire.ValidName(q.Name) {
		fail(w, refusedRequest)
		return
	}
	ctx, cancel := changing(r)
	defer cancel()
	id := r.PathValue("id")
	owner, err := s.store.saveError(ctx, m.ID, id, q.Folder, q.Name, q.Error)
	if err != nil {
		fail(w, err)
		return
	}
	s.changes.tell(owner, m.ID)
	slog.Info("plugin not built", "plugin", id, "machine", m.ID)
	w.WriteHeader(http.StatusNoContent)
}
