// Package server signs in people and their apps, and holds the control connection of each app.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

type server struct {
	Config
	store    *store
	provider atomic.Pointer[provider] // nil until the first sign-in has reached the login provider
	conns    conns
}

// Serve runs the server until ctx ends.
func Serve(ctx context.Context, c Config) error {
	store, err := openStore(ctx, c.DatabaseURL, c.Issuer)
	if err != nil {
		return err
	}
	defer store.db.Close()
	s := &server{Config: c, store: store}
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	h := &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, netConn{}, conn)
		},
	}
	served := make(chan error, 1)
	go func() { served <- h.Serve(listener) }()
	slog.Info("listening", "address", listener.Addr(), "version", c.Version)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	slog.Info("stopping")
	s.conns.shut()
	ending, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if h.Shutdown(ending) != nil {
		h.Close() // some requests took too long
	}
	return nil
}

// netConn is the key under which a request's context has its network connection.
type netConn struct{}

// route is one address of the server.
// It has either open, which anybody can call, or app, which needs the token of an app.
type route struct {
	pattern string
	open    http.HandlerFunc
	app     func(http.ResponseWriter, *http.Request, App)
}

// A test calls each of these without a token.
func (s *server) routes() []route {
	return []route{
		{pattern: "GET /health", open: s.health},
		{pattern: "GET /login", open: s.login},
		{pattern: "GET /login/callback", open: s.callback},
		{pattern: "POST /login/confirm", open: s.confirm},
		{pattern: "POST /login/token", open: s.exchange},
		{pattern: "GET /api/apps", app: s.listApps},
		{pattern: "DELETE /api/apps/{id}", app: s.removeApp},
		{pattern: "GET /api/app/control", app: s.control},
	}
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	for _, r := range s.routes() {
		handle := r.open
		if r.app != nil {
			handle = s.withApp(r.app)
		}
		mux.HandleFunc(r.pattern, handle)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

// withApp lets only an app with a token that works through to handle.
func (s *server) withApp(handle func(http.ResponseWriter, *http.Request, App)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		app, err := s.authorize(r)
		if err != nil {
			fail(w, err)
			return
		}
		handle(w, r, app)
	}
}

// authorize is the only check of an app's token and of whether its person is on the list.
func (s *server) authorize(r *http.Request) (App, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return App{}, refusedNoToken
	}
	// Without the limit, a database that hangs would hold up the end of the server.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	return s.store.useToken(ctx, token, s.Allowed)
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
	refusedStop    = &refusal{http.StatusServiceUnavailable, "stopping", "The server is stopping."}
)

// fail answers with the refusal that err is.
// Any other error is a fault of the server, which never looks like a refusal.
func fail(w http.ResponseWriter, err error) {
	var why *refusal
	if errors.As(err, &why) {
		slog.Warn("refused", "code", why.Code)
	} else {
		slog.Error("a request failed", "error", err)
		why = &refusal{http.StatusInternalServerError, "failed", "The server has a problem. Its log says more."}
	}
	answer(w, why.status, why)
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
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
	// If the caller goes away meanwhile, the removed app still loses its connections.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	removed, err := s.store.removeApp(ctx, app.owner, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	s.conns.end(removed.ID, closeRemoved)
	slog.Info("app removed", "app", removed.ID, "name", removed.Name, "by", app.ID)
	w.WriteHeader(http.StatusNoContent)
}
