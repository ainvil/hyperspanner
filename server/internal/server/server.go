// Package server signs in people and their apps, and joins the apps to the runners of their machines.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ainvil/hyperspanner/server/internal/repo"
)

type server struct {
	Config
	ownPages http.CrossOriginProtection // refuses a change that a page of another site asks for
	store    *store
	provider atomic.Pointer[provider] // nil until the first sign-in has reached the login provider
	conns    conns
	runners  runners
	hosts    runners // the plugin hosts
	calls    calls
	changes  changes
	updates  updates
	started  time.Time
	noting   sync.Mutex // held while the server writes down whether a machine is connected
	repos    repoLocks
	remotes  ownerLocks      // one look at a time at each remote, beside the work on its repo
	backend  *backend        // nil if the server has none
	ports    *http.Transport // to the web servers on machines
	// runnerSHA256 is that of the archive with the runner, or empty if there is no release.
	runnerSHA256 string
}

// Serve runs the server until ctx ends.
func Serve(ctx context.Context, c Config) error {
	store, err := openStore(ctx, c.DatabaseURL, c.Issuer)
	if err != nil {
		return err
	}
	defer store.db.Close()
	s := &server{Config: c, store: store, started: time.Now()}
	s.ports = s.newPortTransport()
	if err := s.ownPages.AddTrustedOrigin(c.Public.String()); err != nil {
		return err
	}
	s.runnerSHA256, err = sha256Of(filepath.Join(c.Release, linuxArchive))
	if errors.Is(err, fs.ErrNotExist) {
		slog.Warn("there is no release, so runners do not update themselves", "folder", c.Release)
	} else if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	if c.Backend != "" {
		if s.backend, err = newBackend(c, s); err != nil {
			return err
		}
		defer s.backend.stop()
		if err := s.backend.start(ctx); err != nil {
			return err
		}
	}
	if err := s.readFolders(ctx); err != nil {
		return err
	}
	go s.watchLeaving(ctx)
	h := &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	unit, err := time.ParseDuration(minute)
	if err != nil {
		return err
	}
	// The last server can have stopped in the middle of the work on a remote.
	if _, err := s.store.db.Exec(ctx, `UPDATE remotes SET due = now()`); err != nil {
		return err
	}
	following, stop := context.WithCancel(ctx)
	var followed sync.WaitGroup
	followed.Go(func() { s.followRemotes(following, unit) })
	defer func() { stop(); followed.Wait() }()
	served := make(chan error, 1)
	go func() { served <- h.Serve(listener) }()
	slog.Info("listening", "address", listener.Addr(), "version", c.Version)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	slog.Info("stopping")
	if s.backend != nil {
		// Before the runners are gone: what follows from their absence now must not count.
		s.backend.cancel()
	}
	s.conns.shut()
	ending, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if h.Shutdown(ending) != nil {
		h.Close() // some requests took too long
	}
	return nil
}

// route is one address of the server.
// It has only one of the five handlers.
type route struct {
	pattern string
	open    http.HandlerFunc                                     // anybody can call it
	page    func(http.ResponseWriter, *http.Request, App)        // needs the cookie of a browser
	app     func(http.ResponseWriter, *http.Request, App)        // needs the token of an app
	runner  func(http.ResponseWriter, *http.Request, Machine)    // needs the key of a runner
	git     func(http.ResponseWriter, *http.Request, Machine)    // needs that key as git sends it
	host    func(http.ResponseWriter, *http.Request, pluginHost) // needs the key of a plugin host
}

// A test calls each of these without a token, each page without a cookie, and each page that takes a change from another site.
func (s *server) routes() []route {
	return []route{
		{pattern: "GET /health", open: s.health},
		{pattern: "GET /install.sh", open: s.installer("install.sh")},
		{pattern: "GET /install-runner.sh", open: s.installer("install-runner.sh")},
		{pattern: "GET /release/" + linuxArchive, open: s.archive(linuxArchive)},
		{pattern: "GET /release/" + macArchive, open: s.archive(macArchive)},
		{pattern: "GET /.well-known/openid-configuration", open: s.identityDiscovery},
		{pattern: "GET " + keysPath, open: s.identityKeys},
		{pattern: "GET /login", open: s.login},
		{pattern: "GET /login/browser", open: s.loginBrowser},
		{pattern: "GET /login/web", open: s.loginWeb},
		{pattern: "GET /login/callback", open: s.callback},
		{pattern: "POST /login/confirm", open: s.confirm},
		{pattern: "POST /login/token", open: s.exchange},
		{pattern: "GET /{$}", page: s.homePage},
		{pattern: "GET /settings", page: s.settingsPage},
		{pattern: "POST /settings", page: s.changeSettingsOnPage},
		{pattern: "GET /apps/{id}/remove", page: s.appRemovalPage},
		{pattern: "POST /apps/{id}/remove", page: s.removeAppOnPage},
		{pattern: "GET /machines/new", page: s.newMachinePage},
		{pattern: "POST /machines/create", page: s.createMachineOnPage},
		{pattern: "POST /machines/join", page: s.addMachineOnPage},
		{pattern: "GET /machines/{id}", page: s.machinePage},
		{pattern: "POST /machines/{id}/start", page: s.wantOnPage(stateRunning)},
		{pattern: "POST /machines/{id}/stop", page: s.wantOnPage(stateStopped)},
		{pattern: "POST /machines/{id}/update", page: s.updateMachineOnPage},
		{pattern: "GET /machines/{id}/settings", page: s.machineSettingsPage},
		{pattern: "POST /machines/{id}/settings", page: s.changeMachineOnPage},
		{pattern: "GET /machines/{id}/command", page: s.commandPage},
		{pattern: "POST /machines/{id}/command", page: s.renewTokenOnPage},
		{pattern: "GET /machines/{id}/remove", page: s.removalPage},
		{pattern: "POST /machines/{id}/remove", page: s.removeMachineOnPage},
		{pattern: "GET /machines/{id}/deletion", page: s.deletionPage},
		{pattern: "POST /machines/{id}/deletion", page: s.deleteMachineOnPage},
		{pattern: "POST /machines/{id}/deletion/cancel", page: s.cancelDeletionOnPage},
		{pattern: "GET /plugins", page: s.pluginsPage},
		{pattern: "POST /plugins/{id}/off", page: s.turnPluginOffOnPage},
		{pattern: "GET /plugin-host", page: s.pluginHostPage},
		{pattern: "POST /plugin-host", page: s.pluginHostTokenOnPage},
		{pattern: "GET /api/apps", app: s.listApps},
		{pattern: "DELETE /api/apps/{id}", app: s.removeApp},
		{pattern: "GET /api/app/control", app: s.appControl},
		{pattern: "GET /api/settings", app: s.settings},
		{pattern: "PATCH /api/settings", app: s.changeSettings},
		{pattern: "GET /api/machines", app: s.listMachines},
		{pattern: "POST /api/machines", app: s.addMachine},
		{pattern: "PATCH /api/machines/{id}", app: s.changeMachine},
		{pattern: "DELETE /api/machines/{id}", app: s.removeMachine},
		{pattern: "POST /api/machines/{id}/deletion", app: s.deleteMachine},
		{pattern: "DELETE /api/machines/{id}/deletion", app: s.cancelDeletion},
		{pattern: "POST /api/machines/{id}/token", app: s.renewToken},
		{pattern: "POST /api/machines/{id}/start", app: s.want(stateRunning)},
		{pattern: "POST /api/machines/{id}/stop", app: s.want(stateStopped)},
		{pattern: "GET /api/machines/{id}/connect", app: s.connectMachine},
		{pattern: "GET /api/machines/{id}/ssh", app: s.connectSSH},
		{pattern: "GET /api/machines/{id}/sessions", app: s.machineSessions},
		{pattern: "GET /api/archived", app: s.archivedSessions},
		{pattern: "POST /api/plugins", app: s.linkPlugin},
		{pattern: "PATCH /api/plugins/{id}", app: s.movePlugin},
		{pattern: "DELETE /api/plugins/{id}", app: s.removePlugin},
		{pattern: "DELETE /api/plugins/{id}/link", app: s.unlinkPlugin},
		{pattern: "GET /api/plugins/{id}/{hash}", app: s.pluginCode},
		{pattern: "GET /api/plugins/{id}/history", app: s.history},
		{pattern: "GET /api/plugins/{id}/changes", app: s.showChanges},
		{pattern: "POST /api/plugins/{id}/publish", app: s.publishPlugin},
		{pattern: "POST /api/plugins/{id}/back", app: s.goBack},
		{pattern: "POST /api/plugins/{id}/off", app: s.turnPlugin(true)},
		{pattern: "POST /api/plugins/{id}/on", app: s.turnPlugin(false)},
		{pattern: "POST /api/repo/main", app: s.moveMain},
		{pattern: "GET /api/repo/changes", app: s.showBranch},
		{pattern: "POST /api/repo/refuse", app: s.refuseBranch},
		{pattern: "GET /api/repo/remote", app: s.showRemote},
		{pattern: "PUT /api/repo/remote", app: s.setRemote},
		{pattern: "DELETE /api/repo/remote", app: s.removeRemote},
		{pattern: "POST /api/repo/remote/sync", app: s.syncRemoteNow},
		{pattern: "POST /api/link-requests/answer", app: s.answerLink},
		{pattern: "POST /api/projects", app: s.addProject},
		{pattern: "PUT /api/projects/{name}/machine", app: s.placeProject},
		{pattern: "PATCH /api/projects/{name}", app: s.changeProject},
		{pattern: "POST /api/projects/{name}/update", app: s.updateProject},
		{pattern: "GET /api/projects/{name}/output", app: s.projectOutput},
		{pattern: "POST /api/projects/{name}/leaving", app: s.takeProjectOff},
		{pattern: "DELETE /api/projects/{name}/leaving", app: s.keepProject},
		{pattern: "POST /api/project-requests/answer", app: s.answerPlace},
		{pattern: "POST /api/machines/{id}/personal/update", app: s.updatePersonal},
		{pattern: "GET /api/machines/{id}/personal/output", app: s.personalOutput},
		{pattern: "POST /api/plugins/{id}/server", app: s.allowPart(ofServer)},
		{pattern: "GET /api/plugins/{id}/server/log", app: s.pluginLog},
		{pattern: "POST /api/plugins/{id}/server/call", app: s.callServerPart},
		{pattern: "POST /api/plugins/{id}/machine", app: s.allowPart(ofMachine)},
		{pattern: "POST /api/plugins/{id}/agent", app: s.allowPart(ofAgent)},
		{pattern: "GET /api/plugins/{id}/machines/{machine}/log", app: s.machinePartLog},
		{pattern: "POST /api/plugins/{id}/machines/{machine}/call", app: s.callMachinePart},
		{pattern: "POST /api/machines/{id}/update", app: s.updateMachine},
		{pattern: "POST /api/runner/join", open: s.joinRunner},
		{pattern: "GET /api/runner/control", runner: s.runnerControl},
		{pattern: "GET /api/runner/connect/{id}", runner: s.connectRunner},
		{pattern: "GET /api/runner/machines", runner: s.runnerMachines},
		{pattern: "GET /api/runner/machines/{id}/connect", runner: s.connectOther},
		{pattern: "POST /api/runner/machines", runner: s.createForAgent},
		{pattern: "GET /api/runner/machines/{id}", runner: s.machineForAgent},
		{pattern: "POST /api/runner/machines/{id}/start", runner: s.startForAgent},
		{pattern: "POST /api/runner/machines/{id}/stop", runner: s.stopForAgent},
		{pattern: "POST /api/runner/machines/{id}/deletion", runner: s.deletionForAgent},
		{pattern: "PUT /api/runner/sessions", runner: s.saveSessions},
		{pattern: "GET /api/runner/sessions", runner: s.runnerSessions},
		{pattern: "GET /api/runner/plugins", runner: s.runnerPlugins},
		{pattern: "GET /api/runner/all-plugins", runner: s.pluginsForAgents},
		{pattern: "POST /api/runner/link-requests", runner: s.askForLink},
		{pattern: "GET /api/runner/projects", runner: s.runnerProjects},
		{pattern: "GET /api/runner/all-projects", runner: s.projectsForAgents},
		{pattern: "POST /api/runner/project-requests", runner: s.askForPlace},
		{pattern: "POST /api/runner/projects/{name}/update", runner: s.updateForAgent},
		{pattern: "GET /api/runner/projects/{name}/output", runner: s.outputForAgent},
		{pattern: "POST /api/runner/machines/{id}/personal/update", runner: s.updateForAgent},
		{pattern: "GET /api/runner/machines/{id}/personal/output", runner: s.outputForAgent},
		{pattern: "PUT /api/runner/setups", runner: s.saveSetups},
		{pattern: "PUT /api/runner/plugins/{id}/source", runner: s.saveSource},
		{pattern: "PUT /api/runner/plugins/{id}/error", runner: s.saveError},
		{pattern: "GET /api/runner/parts", runner: s.machineParts},
		{pattern: "GET /api/runner/parts/{id}/{hash}", runner: s.machineCode},
		{pattern: "GET /api/runner/agent-parts", runner: s.agentParts},
		{pattern: "GET /api/runner/agent-parts/{id}/{hash}", runner: s.agentCode},
		{pattern: "GET /api/runner/tools", runner: s.agentTools},
		{pattern: "POST /api/runner/tools/{id}/{tool}", runner: s.callTool},
		{pattern: "PUT /api/runner/logs/{id}", runner: s.takeMachineLog},
		{pattern: "GET /api/runner/calls/{id}", runner: s.giveMachineCall},
		{pattern: "PUT /api/runner/calls/{id}", runner: s.takeMachineAnswer},
		{pattern: "POST /api/runner/identity", runner: s.machineIdentity},
		{pattern: "GET /repo.git/info/refs", git: s.listBranches},
		{pattern: "POST /repo.git/git-upload-pack", git: s.sendCommits},
		{pattern: "POST /repo.git/git-receive-pack", git: s.takeBranches},
		{pattern: "POST /api/plugin-host/join", open: s.joinPluginHost},
		{pattern: "GET /api/plugin-host/control", host: s.pluginHostControl},
		{pattern: "GET /api/plugin-host/plugins", host: s.serverParts},
		{pattern: "GET /api/plugin-host/plugins/{id}/{hash}", host: s.serverCode},
		{pattern: "PUT /api/plugin-host/logs/{id}", host: s.takeLog},
		{pattern: "GET /api/plugin-host/calls/{id}", host: s.giveCall},
		{pattern: "PUT /api/plugin-host/calls/{id}", host: s.takeAnswer},
		{pattern: "POST /api/plugin-host/plugins/{id}/machines/{machine}/call", host: s.callFromPluginHost},
		{pattern: "GET /api/plugin-host/machines", host: s.pluginHostMachines},
		{pattern: "GET /api/plugin-host/machines/{id}/connect", host: s.connectPluginHost},
		{pattern: "GET /api/plugin-host/sessions", host: s.pluginHostSessions},
		{pattern: "GET /api/plugin-host/plugins/{id}/store", host: s.storedKeys},
		{pattern: "GET /api/plugin-host/plugins/{id}/store/value", host: s.storedValue},
		{pattern: "PUT /api/plugin-host/plugins/{id}/store/value", host: s.setStored},
		{pattern: "DELETE /api/plugin-host/plugins/{id}/store/value", host: s.deleteStored},
		{pattern: "POST /api/plugin-host/identity", host: s.pluginsIdentity},
	}
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	for _, r := range s.routes() {
		handle := r.open
		if r.page != nil {
			handle = s.inBrowser(r.page)
		}
		if r.app != nil {
			handle = with(s.authorize, r.app)
		}
		if r.runner != nil {
			handle = with(s.authorizeRunner, r.runner)
		}
		if r.git != nil {
			handle = s.withGit(r.git)
		}
		if r.host != nil {
			handle = with(s.authorizePluginHost, r.host)
		}
		mux.HandleFunc(r.pattern, handle)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if part, ok := s.webPart(r.Host); ok {
			s.serveWeb(w, r, part)
			return
		}
		noStore(w.Header())
		mux.ServeHTTP(w, r)
	})
}

func noStore(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}

// with lets only those through to handle whose token or key works.
func with[T any](authorize func(*http.Request) (T, error), handle func(http.ResponseWriter, *http.Request, T)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, err := authorize(r)
		if err != nil {
			fail(w, err)
			return
		}
		handle(w, r, who)
	}
}

// authorize is the only check of an app's token and of whether its person is on the list.
func (s *server) authorize(r *http.Request) (App, error) {
	token := secretOf(r)
	if token == "" {
		return App{}, refusedNoToken
	}
	ctx, cancel := checking(r)
	defer cancel()
	return s.store.useToken(ctx, token, false, s.Allowed)
}

// authorizeRunner is the same for the key of a runner.
func (s *server) authorizeRunner(r *http.Request) (Machine, error) {
	return s.useKey(r, secretOf(r))
}

func (s *server) useKey(r *http.Request, key string) (Machine, error) {
	if key == "" {
		return Machine{}, refusedNoKey
	}
	ctx, cancel := checking(r)
	defer cancel()
	return s.store.useKey(ctx, key, s.Allowed)
}

func secretOf(r *http.Request) string {
	scheme, secret, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return secret
}

// checking is the time for a check. Without the limit, a database that hangs would hold up the end of the server.
func checking(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
}

func (s *server) allows(sub string) bool {
	return slices.Contains(s.Allowed, sub)
}

// refusal is an answer that a program can tell apart by its code, and that has a text for the person.
type refusal struct {
	status int
	Code   string `json:"code"`
	Text   string `json:"error"`
}

func (r *refusal) Error() string { return r.Text }

var (
	refusedNoToken = &refusal{http.StatusUnauthorized, "no_token", "This address needs the token of an app."}
	refusedUnknown = &refusal{http.StatusUnauthorized, "unknown_token", "The server does not know this app. Sign in again."}
	refusedRemoved = &refusal{http.StatusUnauthorized, "removed", "This app was removed on the server. Sign in again."}
	refusedExpired = &refusal{http.StatusUnauthorized, "expired", "This app was not used for 90 days. Sign in again."}
	refusedPerson  = &refusal{http.StatusForbidden, "not_allowed", "You are not on the list of people who can use this server."}
	refusedNoApp   = &refusal{http.StatusNotFound, "no_app", "There is no such app."}
	refusedRequest = &refusal{http.StatusBadRequest, "bad_request", "The request is not valid."}
	refusedCode    = &refusal{http.StatusForbidden, "bad_code", "This sign-in has ended. Sign in again."}

	// These two are only for the pages.
	refusedOtherSite = &refusal{http.StatusForbidden, "other_site", "This did not come from one of the server's own pages, so nothing has changed."}
	refusedOtherName = &refusal{http.StatusBadRequest, "other_name", "That is not the name of the machine, so nothing has changed."}

	refusedNoKey          = &refusal{http.StatusUnauthorized, "no_key", "This address needs the key of a runner."}
	refusedUnknownKey     = &refusal{http.StatusUnauthorized, "unknown_key", "The server does not know this key. Another runner may have joined as the same machine, or the server's database was lost, or restored from a backup that is older than this key. To join again, get a new command for this machine in the app. If the app does not show the machine, add it there."}
	refusedMachineRemoved = &refusal{http.StatusUnauthorized, "removed", "This machine was removed on the server. Add it again in the app."}
	refusedName           = &refusal{http.StatusBadRequest, "bad_name", "A name has 1 to 100 characters, without line breaks and invisible marks."}
	refusedToken          = &refusal{http.StatusForbidden, "bad_token", "This token does not work. A token works once, and only for a while. If a command in the app had it, get a new command there."}
	refusedNoMachine      = &refusal{http.StatusNotFound, "no_machine", "There is no such machine."}
	refusedNotConnected   = &refusal{http.StatusServiceUnavailable, "not_connected", "The machine is not connected to the server."}
	refusedUpdating       = &refusal{http.StatusServiceUnavailable, "updating", "The machine is updating its runner."}
	refusedNoAnswer       = &refusal{http.StatusGatewayTimeout, "no_answer", "The machine did not answer."}
	refusedSameKey        = &refusal{http.StatusConflict, "same_key", "Another runner with the same key is connected."}
	refusedNoCall         = &refusal{http.StatusNotFound, "no_call", "Nobody waits for this connection."}
	refusedNoPermission   = &refusal{http.StatusForbidden, "no_permission", "The person does not allow this machine to reach their other machines. Only they can change that, in the app's panel “Machines and apps”."}
	refusedOwnMachine     = &refusal{http.StatusBadRequest, "own_machine", "This is the machine that asks."}
	refusedOldRunner      = &refusal{http.StatusServiceUnavailable, "old_runner", "The runner of this machine is too old for connections of other machines."}

	refusedOldForPorts = &refusal{http.StatusServiceUnavailable, "old_runner", "The runner of this machine is too old for web addresses."}
	refusedNoPort      = &refusal{http.StatusBadGateway, "no_port", "Nothing listens on this port of the machine."}

	refusedOldForSSH = &refusal{http.StatusServiceUnavailable, "old_runner", "The runner of this machine is too old for SSH."}
	refusedSSHKey    = &refusal{http.StatusBadRequest, "bad_key", "This is not the public part of a key for SSH."}

	refusedNoBackend = &refusal{http.StatusConflict, "no_backend", "The server has no backend that could do this. A machine that joined with a command cannot be started or stopped."}
	refusedSize      = &refusal{http.StatusBadRequest, "bad_size", "A machine needs at least one processor, one MiB of memory and one GiB of disk."}
	refusedCreating  = &refusal{http.StatusConflict, "creating", "The server is still creating this machine, which then joins by itself."}
	refusedGone      = &refusal{http.StatusConflict, "gone", "This machine does not exist any more. You can only remove it from the list."}
	refusedExists    = &refusal{http.StatusConflict, "exists", "The server has made this machine, which has to be deleted and not only removed from the list. This app may be too old for that."}
	refusedDeleting  = &refusal{http.StatusConflict, "deleting", "The server is deleting this machine."}
	refusedConfirm   = &refusal{http.StatusConflict, "other_loss", "What would be lost with this machine is not what you have confirmed. Look at it again."}

	refusedSleepTime = &refusal{http.StatusBadRequest, "bad_sleep_time", "A machine goes to sleep after a whole number of minutes, from 1 up to a year, or never."}
	refusedAsleep    = &refusal{http.StatusServiceUnavailable, "asleep", "The machine is asleep. It starts again once something needs it."}
	refusedWaking    = &refusal{http.StatusServiceUnavailable, "waking", "The machine is starting."}

	refusedNoSessions = &refusal{http.StatusNotFound, "no_sessions", "The machine has not sent its list of sessions yet."}

	refusedNoPlugin    = &refusal{http.StatusNotFound, "no_plugin", "There is no such plugin, or its folder is not linked, or it has another build."}
	refusedPluginID    = &refusal{http.StatusBadRequest, "bad_plugin", repo.PluginIDRule + " Rename the folder."}
	refusedLinked      = &refusal{http.StatusConflict, "linked", "The plugin with the name of this folder is linked to another folder. End that link first, or change the folder of that plugin."}
	refusedFolder      = &refusal{http.StatusBadRequest, "bad_folder", "The path of the folder has to have 1 to 1000 characters, and no invisible ones."}
	refusedFolderTaken = &refusal{http.StatusConflict, "folder_taken", "This folder is linked as another plugin. End that link first."}
	refusedOtherPart   = &refusal{http.StatusConflict, "plugin_changed", "The plugin has changed since the app asked you, so your yes does not count. Answer again."}
	refusedNoSource    = &refusal{http.StatusConflict, "no_source", "The server has no files of a linked folder for this plugin. If a folder is linked, they come once its machine is connected and the plugin can be built."}
	refusedNoState     = &refusal{http.StatusNotFound, "no_state", "The branch main has no such state of this plugin."}
	refusedSame        = &refusal{http.StatusConflict, "no_change", "The branch main already has the plugin like this."}

	refusedNoBranch     = &refusal{http.StatusNotFound, "no_branch", "There is no such branch."}
	refusedCommit       = &refusal{http.StatusConflict, "other_commit", "The branch has another commit by now. Look at that one first."}
	refusedBehind       = &refusal{http.StatusConflict, "behind_main", "The branch main has commits that this branch lacks. Have an agent merge main into the branch, and push it again. If the branch began before main did, git merge needs --allow-unrelated-histories."}
	refusedBothChanged  = &refusal{http.StatusConflict, "behind_main", "Both your repo and its remote have commits that the other one lacks, so the server does not push. Have an agent merge the branch remote/main into a new branch from main, and push that one. After your yes to it, the remote gets the result. If the two began apart, git merge needs --allow-unrelated-histories."}
	refusedOnMain       = &refusal{http.StatusConflict, "no_change", "The branch main has all of this branch already."}
	refusedOtherMain    = &refusal{http.StatusConflict, "other_main", "The branch main has changed since you looked at this branch. Look at it again."}
	refusedNoRequest    = &refusal{http.StatusNotFound, "no_request", "This request does not wait for your answer any more."}
	refusedManyRequests = &refusal{http.StatusConflict, "many_requests", "The person has not answered the last 20 requests of this machine yet."}
	refusedRemote       = &refusal{http.StatusBadRequest, "bad_remote", "The address of a remote has to be one such as https://github.com/example/plugins.git, without a login in it."}
	refusedMoved        = &refusal{http.StatusConflict, "repo_changed", "Your repo has just changed. Try again."}

	refusedNoProject     = &refusal{http.StatusNotFound, "no_project", "There is no such project on the branch main of your repo."}
	refusedProjectExists = &refusal{http.StatusConflict, "project_exists", "There is already a project with this name."}
	refusedNoOutput      = &refusal{http.StatusServiceUnavailable, "old_runner", "The runner of this machine is too old to send the output of its scripts."}
	refusedPlaced        = &refusal{http.StatusConflict, "on_machine", "The project is on another machine. Take it off that one first."}

	refusedNotPlaced = &refusal{http.StatusConflict, "on_no_machine", "The project is on no machine."}
	refusedLeaves    = &refusal{http.StatusConflict, "leaving", "The project leaves its machine now."}
	refusedLoss      = &refusal{http.StatusConflict, "other_loss", "What would be lost with this project is not what you have confirmed. Look at it again."}
	refusedUpdates   = &refusal{http.StatusBadRequest, "bad_update_time", "Updates run after a whole number of days, from 1 up to a year, or never."}

	refusedUnknownHostKey = &refusal{http.StatusUnauthorized, "unknown_key", "The server does not know this key. Another plugin host may have joined, or the server's database was lost, or restored from a backup that is older than this key. To join again, get a new token on the server's page for the plugin host."}
	refusedHostToken      = &refusal{http.StatusForbidden, "bad_token", "This token does not work. A token works once, and only for an hour. Get a new one on the server's page for the plugin host."}
	refusedNoPluginHost   = &refusal{http.StatusServiceUnavailable, "no_plugin_host", "The plugin host is not connected to the server."}
	refusedHostSilent     = &refusal{http.StatusGatewayTimeout, "no_answer", "The plugin host did not answer."}
	refusedNoServerPart   = &refusal{http.StatusConflict, "no_server_part", "No server part of this plugin runs: it has none, you have not said yes to it yet, or the plugin is turned off."}
	refusedPartFailed     = &refusal{http.StatusServiceUnavailable, "part_failed", "The server part of this plugin has ended, and starts again by itself. The panel “Plugins” shows why."}
	refusedCallTime       = &refusal{http.StatusGatewayTimeout, "call_timeout", "This part of the plugin did not answer within a minute."}
	refusedTooManyCalls   = &refusal{http.StatusTooManyRequests, "too_many_calls", "This part of the plugin has not answered the last 100 calls yet."}
	refusedNoMachinePart  = &refusal{http.StatusConflict, "no_machine_part", "No machine part of this plugin runs: it has none, you have not said yes to it yet, or the plugin is turned off."}
	refusedNoParts        = &refusal{http.StatusServiceUnavailable, "old_runner", "The runner of this machine is too old to run a part of a plugin."}
	refusedNoTool         = &refusal{http.StatusNotFound, "no_tool", "There is no such tool any more. The plugin has changed, is turned off, or waits for the person's yes. Once the agent starts again, it has the tools that there are."}
	refusedNoPlugins      = &refusal{http.StatusServiceUnavailable, "old_runner", "The runner of this machine is too old to let a plugin manage its sessions."}
	refusedTooLong        = &refusal{http.StatusRequestEntityTooLarge, "too_long", "The arguments of a call can have at most 1 MiB."}
	refusedStoreFull      = &refusal{http.StatusConflict, "store_full", "The store of a plugin can have at most 1 MiB, with its keys."}

	refusedNoIdentity = &refusal{http.StatusNotFound, "no_identity", "This server has no identity set up, so it signs no tokens. Whoever runs it has to set HYPERSPANNER_IDENTITY_KEY_FILE."}
	refusedAudience   = &refusal{http.StatusBadRequest, "bad_audience", "The receiver of the token has to have 1 to 1000 characters, and no invisible ones."}

	refusedNoRelease = &refusal{http.StatusNotFound, "no_release", "This server does not have a release, as one from the source."}

	refusedStop = &refusal{http.StatusServiceUnavailable, "stopping", "The server is stopping."}
)

func refusedTooMany(max int) error {
	return &refusal{http.StatusConflict, "too_many", fmt.Sprintf("The server makes no more than %d machines. Whoever runs it can change that number.", max)}
}

// fail answers with the refusal that err is.
// Any other error is a fault of the server, which never looks like a refusal.
func fail(w http.ResponseWriter, err error) {
	why := refusalOf(err)
	answer(w, why.status, why)
}

// refusalOf also logs the error.
func refusalOf(err error) *refusal {
	var why *refusal
	if errors.As(err, &why) {
		slog.Warn("refused", "code", why.Code)
		return why
	}
	slog.Error("a request failed", "error", err)
	return &refusal{http.StatusInternalServerError, "failed", "The server has a problem. Its log says more."}
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

// answerDone is for a request whose answer has nothing to say, unless it failed.
func answerDone(w http.ResponseWriter, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.db.Ping(ctx); err != nil {
		slog.Error("the database does not answer", "error", err)
		http.Error(w, "the database does not answer", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

func (s *server) listApps(w http.ResponseWriter, r *http.Request, app App) {
	apps, err := s.store.apps(r.Context(), app.owner)
	if err != nil {
		fail(w, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"apps": apps, "self": app.ID})
}

func (s *server) removeApp(w http.ResponseWriter, r *http.Request, app App) {
	answerDone(w, s.removeAppByID(r.Context(), app, r.PathValue("id")))
}

// removeAppByID removes one of the person's apps or browsers.
func (s *server) removeAppByID(ctx context.Context, app App, id string) error {
	// If the caller goes away meanwhile, the removed app still loses its connections.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	removed, err := s.store.removeApp(ctx, app.owner, id)
	if err != nil {
		return err
	}
	s.conns.end(removed.ID, closeRemoved)
	slog.Info("app removed", "app", removed.ID, "name", removed.Name, "by", app.ID)
	return nil
}
