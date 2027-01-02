package server

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A web server on a port of a machine has an address of its own, below the server's second domain.
// The server checks the login of each request, and passes it on through the machine's runner.
// The steps are in server/docs/protocol.md.

const (
	webCookie      = "hyperspanner-web"       // has the secret of a login at one address
	webStateCookie = "hyperspanner-web-state" // ties a login on its way to the browser that it began in

	// webLoginPath is the only path of a web address that does not go to the machine.
	webLoginPath = "/.hyperspanner/login"

	// maxWebPath is how long the path and the query can be for the browser to come back to them after a login. The server's cookie for its own sign-in has them too.
	maxWebPath = 2000

	// webIdle is how long a connection to a web server waits for the next request. Many web servers end one after five seconds, and a request that comes just then would be lost.
	webIdle = 3 * time.Second
)

// webAddress is the first part of a web address's domain, such as 5173--dev-box.
type webAddress struct {
	port    int
	machine string // its short name
}

func (a webAddress) String() string { return strconv.Itoa(a.port) + "--" + a.machine }

// Two forms of one address would be two places for the browser, so a port has no zeros before it.
var webForm = regexp.MustCompile(`^([1-9][0-9]{0,4})--([a-z0-9]+(?:-[a-z0-9]+)*)$`)

func parseWebAddress(text string) (a webAddress, ok bool) {
	found := webForm.FindStringSubmatch(text)
	if found == nil {
		return a, false
	}
	a.port, _ = strconv.Atoi(found[1])
	a.machine = found[2]
	return a, a.port <= 65535
}

// webPart returns what a request's host has before the second domain. It is not ok for any other host.
func (s *server) webPart(host string) (part string, ok bool) {
	if s.Web == nil {
		return "", false
	}
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == s.Web.Hostname() {
		return "", true
	}
	return strings.CutSuffix(host, "."+s.Web.Hostname())
}

// origin is the web address as a browser names it.
func (s *server) origin(a webAddress) string {
	return s.Web.Scheme + "://" + a.String() + "." + s.Web.Host
}

// webFormOf returns the web addresses of a machine with {port} in place of the port, or the empty text without a second domain.
func (s *server) webFormOf(m Machine) string {
	if s.Web == nil || m.short == "" {
		return ""
	}
	return s.Web.Scheme + "://{port}--" + m.short + "." + s.Web.Host
}

// opensPage says whether the request is for a page, as after a click on a link or after sending a form. The page can be in a frame.
// A browser from before 2023 does not say so itself.
func opensPage(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "" {
		return strings.Contains(r.Header.Get("Accept"), "text/html")
	}
	return r.Header.Get("Sec-Fetch-Mode") == "navigate"
}

// fillsTab says whether the page is for a tab of its own.
func fillsTab(r *http.Request) bool {
	return opensPage(r) && (r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Dest") == "document")
}

// isNavigation says whether the request only asks for such a page, and does not send a form.
func isNavigation(r *http.Request) bool { return r.Method == http.MethodGet && fillsTab(r) }

// isUse says whether the request counts as use of a page by the person, which keeps the machine awake.
// The script of a forgotten tab asks for news, mostly with GET. Its POST counts, since the server cannot tell that from a change.
func isUse(r *http.Request) bool {
	return opensPage(r) || !slices.Contains([]string{http.MethodGet, http.MethodHead, http.MethodOptions}, r.Method)
}

// fromElsewhere says whether a page of another address sends the request. The other web addresses and the server itself count too, although they are the same site for a browser.
// A link there may still lead here. A browser from before 2023 only says so for a WebSocket and for what is not a GET.
func fromElsewhere(r *http.Request, own string) bool {
	origin := r.Header.Get("Origin")
	if r.Header.Get("Upgrade") != "" {
		return origin != own // a browser always names the origin of a WebSocket
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "":
		return origin != "" && origin != own
	}
	return !isNavigation(r)
}

func (s *server) serveWeb(w http.ResponseWriter, r *http.Request, part string) {
	a, ok := parseWebAddress(part)
	if !ok {
		showWebProblem(w, r, http.StatusNotFound, page{
			Title: "There is no such address",
			Text:  "The address of a web server begins with its port and the short name of its machine, as in 5173--dev-box.",
		})
		return
	}
	if fromElsewhere(r, s.origin(a)) {
		showWebProblem(w, r, http.StatusForbidden, page{Title: "That did not work", Text: "A page of another address may not send requests to this one."})
		return
	}
	if r.URL.Path == webLoginPath {
		s.endWebLogin(w, r, a)
		return
	}
	browser, m, err := s.useWebCookie(r, a)
	if errors.Is(err, errNoSignin) {
		s.startWebLogin(w, r, a)
		return
	}
	var l *link
	if err == nil {
		l, err = s.newLink(browser.ID, func() error {
			_, _, err := s.useWebCookie(r, a)
			if errors.Is(err, errNoSignin) {
				err = refusedUnknown // ends the link
			}
			return err
		})
	}
	if err != nil {
		showWebError(w, r, a, m, err)
		return
	}
	defer l.close()
	s.passOn(w, r, a, m, l)
}

// useWebCookie is the only check of a login at a web address. Without one that works there, the error is errNoSignin.
func (s *server) useWebCookie(r *http.Request, a webAddress) (App, Machine, error) {
	cookie, err := r.Cookie(s.cookieName(webCookie))
	if err != nil {
		return App{}, Machine{}, errNoSignin
	}
	ctx, cancel := checking(r)
	defer cancel()
	return s.store.useWebLogin(ctx, cookie.Value, a, s.Allowed)
}

// refusedNoAnswerOnPort is for what the connection to the web server ends with, such as an answer that is not HTTP.
var refusedNoAnswerOnPort = &refusal{http.StatusBadGateway, "port_no_http", "The web server ended the connection, or does not speak HTTP."}

// passOn sends the request to the web server on the machine, until it has the answer or l ends.
func (s *server) passOn(w http.ResponseWriter, r *http.Request, a webAddress, m Machine, l *link) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	control := http.NewResponseController(w)
	defer context.AfterFunc(l.ctx, func() {
		cancel()
		// A browser that does not read would hold up the end. The second is for a page that says why.
		soon := time.Now().Add(time.Second)
		control.SetReadDeadline(soon)
		control.SetWriteDeadline(soon)
	})()
	if m.is(stateGone) {
		showWebError(w, r, a, m, refusedGone)
		return
	}
	if s.backend.has(m) && isUse(r) {
		s.backend.usePage(m.ID, a)
	}
	err := s.reach(ctx, m, opensPage(r), func() error {
		if s.runners.get(m.ID) != nil {
			return nil
		}
		err := s.notConnected(m)
		// The page that waits looks again without waking the machine, and has to learn this too.
		if errors.Is(err, refusedNotConnected) && s.backend.has(m) && s.backend.starts(ctx, m.ID) {
			err = refusedWaking
		}
		return err
	})
	if err != nil {
		showWebError(w, r, a, m, err)
		return
	}
	// An upload, and an answer that goes on, can take as long as they need.
	if err := control.SetReadDeadline(time.Time{}); err != nil {
		showWebError(w, r, a, m, err)
		return
	}
	proxy := httputil.ReverseProxy{
		Transport: s.ports,
		ErrorLog:  slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", net.JoinHostPort(m.ID, strconv.Itoa(a.port)) // for dialPort. The header Host stays
			p.Out.URL.RawQuery = p.In.URL.RawQuery                                                  // also if Go could not parse it
			p.Out.Header.Set("X-Forwarded-Proto", s.Web.Scheme)
			dropCookies(p.Out.Header, s.cookieName(webCookie), s.cookieName(webStateCookie))
		},
		ModifyResponse: func(res *http.Response) error {
			res.Header.Set(answerFrom, "machine")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			slog.Debug("a request got no answer from a web server", "machine", m.ID, "port", a.port, "error", err)
			var why *refusal
			if context.Cause(l.ctx) == closeStop {
				err = refusedStop
			} else if l.ctx.Err() != nil {
				err = refusedUnknown
			} else if !errors.As(err, &why) {
				err = refusedNoAnswerOnPort
			}
			showWebError(w, r, a, m, err)
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

// dropCookies takes the cookies with these names out of a request, and leaves the others as they are.
func dropCookies(h http.Header, names ...string) {
	var kept []string
	for _, line := range h.Values("Cookie") {
		for cookie := range strings.SplitSeq(line, ";") {
			cookie = strings.TrimSpace(cookie)
			name, _, _ := strings.Cut(cookie, "=")
			if cookie != "" && !slices.Contains(names, strings.TrimSpace(name)) {
				kept = append(kept, cookie)
			}
		}
	}
	h.Del("Cookie")
	if len(kept) > 0 {
		h.Set("Cookie", strings.Join(kept, "; "))
	}
}

// newPortTransport sends requests to the ports of machines. Each address is the ID of a machine with a port.
func (s *server) newPortTransport() *http.Transport {
	return &http.Transport{
		DialContext:         s.dialPort,
		DisableCompression:  true, // the browser asks for it itself
		MaxIdleConnsPerHost: 100,  // a page of a development server loads hundreds of files at once
		IdleConnTimeout:     webIdle,
	}
}

func (s *server) dialPort(ctx context.Context, _, address string) (net.Conn, error) {
	machine, text, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(text)
	if err != nil {
		return nil, err
	}
	m := Machine{ID: machine}
	if c := s.runners.get(m.ID); c != nil && c.v < servesPorts {
		return nil, refusedOldForPorts
	}
	runner, err := s.askRunner(ctx, m, map[string]any{"for": "port", "port": port})
	if err != nil {
		return nil, err
	}
	runner.conn.TakesEnd = true
	return portConn{runner}, nil
}

// portConn is a connection to a port of a machine.
type portConn struct{ runner *link }

func (c portConn) Read(p []byte) (int, error)  { return c.runner.conn.Read(p) }
func (c portConn) Write(p []byte) (int, error) { return c.runner.conn.Write(p) }
func (c portConn) Close() error                { c.runner.end(closeOther); return nil }

// The server's transport does not use the rest.

func (c portConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c portConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c portConn) SetDeadline(time.Time) error      { return errors.ErrUnsupported }
func (c portConn) SetReadDeadline(time.Time) error  { return errors.ErrUnsupported }
func (c portConn) SetWriteDeadline(time.Time) error { return errors.ErrUnsupported }

// showWebError says why a request did not get to the web server on the machine.
func showWebError(w http.ResponseWriter, r *http.Request, a webAddress, m Machine, err error) {
	var why *refusal
	if !errors.As(err, &why) {
		why = refusalOf(err) // with the error in the log
	}
	// A refusal is not in the log, since a page that looks again and again would fill it.
	status, p := why.status, page{Title: "That did not work", Text: why.Text}
	switch why {
	case refusedUnknown:
		p = page{Title: "You are not signed in any more", Text: "Load the page again to sign in."}
	case refusedNoPort:
		p = page{Title: "Nothing listens on port " + strconv.Itoa(a.port), Text: "On “" + m.Name + "”, no web server uses this port."}
	case refusedWaking:
		p = page{Title: "The machine is waking up", Text: "“" + m.Name + "” is starting."}
		if fillsTab(r) && !isNavigation(r) {
			p.Text += " It did not get what you sent, so send it again in a moment."
		}
	case refusedAsleep:
		p = page{Title: "The machine is asleep", Text: "Load the page again to wake “" + m.Name + "”."}
	}
	p.Waits = status >= 500 && isNavigation(r)
	showWebProblem(w, r, status, p)
}

// answerFrom is the header that says whether an answer comes from the "server" or from the web server on the "machine". The script of a page that waits reads it.
const answerFrom = "Hyperspanner-Answer"

// showWebProblem answers with a page, or with its title and its text on two lines if the request is not for a page in a tab.
func showWebProblem(w http.ResponseWriter, r *http.Request, status int, p page) {
	noStore(w.Header())
	w.Header().Set(answerFrom, "server")
	if fillsTab(r) {
		showPage(w, status, p)
		return
	}
	http.Error(w, p.Title+"\n"+p.Text, status)
}

// webSignin is a login at a web address on its way through the server's own pages.
type webSignin struct {
	Address string `json:"address"` // a webAddress
	Path    string `json:"path"`    // where the browser was, with its query
	State   string `json:"state"`   // the hash of the secret in the cookie webStateCookie
}

func (q webSignin) valid() bool {
	_, ok := parseWebAddress(q.Address)
	state, err := base64.RawURLEncoding.DecodeString(q.State)
	return ok && strings.HasPrefix(q.Path, "/") && len(q.Path) <= maxWebPath && err == nil && len(state) == len(hash(""))
}

// startWebLogin sends the browser to the server's own address. It does so for each machine, whether there is one or not.
func (s *server) startWebLogin(w http.ResponseWriter, r *http.Request, a webAddress) {
	if !isNavigation(r) {
		showWebProblem(w, r, http.StatusUnauthorized, page{Title: "You are not signed in", Text: "Open this address in a tab of its own to sign in."})
		return
	}
	// Several tabs can sign in at once, and share the cookie.
	secret := newSecret()
	if cookie, err := r.Cookie(s.cookieName(webStateCookie)); err == nil && len(cookie.Value) == len(secret) {
		secret = cookie.Value
	}
	s.setCookie(w, webStateCookie, secret, 600)
	path := r.URL.RequestURI()
	if len(path) > maxWebPath {
		path = "/"
	}
	q := url.Values{"address": {a.String()}, "path": {path}, "state": {base64.RawURLEncoding.EncodeToString(hash(secret))}}
	noStore(w.Header())
	http.Redirect(w, r, s.Public.JoinPath("login/web").String()+"?"+q.Encode(), http.StatusSeeOther)
}

// loginWeb is the page of the server to which a web address sends a browser without a login.
func (s *server) loginWeb(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	web := webSignin{q.Get("address"), q.Get("path"), q.Get("state")}
	if s.Web == nil || !web.valid() || fromElsewhere(r, s.Public.String()) {
		showPage(w, http.StatusBadRequest, page{Title: "This sign-in cannot start", Text: "Open the address of the web server again."})
		return
	}
	browser, err := s.browserOf(r)
	if isSignedOut(err) {
		s.toProvider(w, r, attempt{Browser: true, Web: &web})
		return
	}
	if err != nil {
		showRefusal(w, err, "")
		return
	}
	s.setBrowserCookie(w, s.browserSecret(r)) // so that its 30 days begin again
	s.toWebAddress(w, r, browser, web)
}

// toWebAddress sends a signed-in browser back to the web address, with a code.
func (s *server) toWebAddress(w http.ResponseWriter, r *http.Request, browser App, web webSignin) {
	a, _ := parseWebAddress(web.Address)
	state, _ := base64.RawURLEncoding.DecodeString(web.State)
	code := newSecret()
	if err := s.store.addWebLogin(r.Context(), browser, a, state, code); err != nil {
		showRefusal(w, err, "/")
		return
	}
	http.Redirect(w, r, s.origin(a)+webLoginPath+"?"+url.Values{"code": {code}, "path": {web.Path}}.Encode(), http.StatusSeeOther)
}

// endWebLogin takes the code, and gives the browser its cookie for this address.
func (s *server) endWebLogin(w http.ResponseWriter, r *http.Request, a webAddress) {
	noStore(w.Header())
	q := r.URL.Query()
	next := s.origin(a) + "/"
	if path := q.Get("path"); strings.HasPrefix(path, "/") {
		next = s.origin(a) + path
	}
	err := errNoSignin
	secret := newSecret()
	if state, noCookie := r.Cookie(s.cookieName(webStateCookie)); noCookie == nil {
		err = s.store.endWebLogin(r.Context(), a, q.Get("code"), state.Value, secret)
	}
	if err == nil {
		s.setCookie(w, webCookie, secret, int(browserLasts/time.Second))
		slog.Info("browser signed in to a web address", "address", a)
	} else if errors.Is(err, errNoSignin) {
		// The person may have loaded this page again, or gone back to it.
		_, _, err = s.useWebCookie(r, a)
	}
	if errors.Is(err, errNoSignin) {
		showPage(w, http.StatusForbidden, page{Title: signinEnded.Title, Text: signinEnded.Text, Again: next})
		return
	}
	if err != nil {
		showFault(w, err)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// addWebLogin keeps a login at an address for a minute, until the browser brings the code there.
func (s *store) addWebLogin(ctx context.Context, browser App, a webAddress, state []byte, code string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM web_logins WHERE expires <= now()`); err != nil {
		return err
	}
	added, err := s.db.Exec(ctx, `
		INSERT INTO web_logins (secret_hash, state_hash, browser, machine, port, expires)
		SELECT $1, $2, $3, id, $4, now() + interval '1 minute' FROM machines
		WHERE owner = $5 AND short_name = $6 AND removed IS NULL`, hash(code), state, browser.ID, a.port, browser.owner, a.machine)
	if err == nil && added.RowsAffected() == 0 {
		err = refusedNoMachine
	}
	return err
}

// endWebLogin replaces the code by the secret of the cookie, so the code works once.
func (s *store) endWebLogin(ctx context.Context, a webAddress, code, state, secret string) error {
	changed, err := s.db.Exec(ctx, `
		UPDATE web_logins SET secret_hash = $1, state_hash = NULL, expires = now() + interval '30 days' FROM machines
		WHERE web_logins.secret_hash = $2 AND web_logins.state_hash = $3 AND web_logins.expires > now() AND web_logins.port = $4
			AND machines.id = web_logins.machine AND short_name = $5 AND removed IS NULL`, hash(secret), hash(code), hash(state), a.port, a.machine)
	if err == nil && changed.RowsAffected() == 0 {
		err = errNoSignin
	}
	return err
}

// useWebLogin returns the browser with this login, and the machine of the address. It counts as use of the browser, but not more often than once a minute, since a page can send hundreds of requests at once.
func (s *store) useWebLogin(ctx context.Context, secret string, a webAddress, allowed []string) (browser App, m Machine, err error) {
	var old bool
	err = s.db.QueryRow(ctx, `
		SELECT `+appColumns+`, apps.used < now() - interval '1 minute', `+machineColumns+`
		FROM web_logins JOIN apps ON apps.id = web_logins.browser JOIN people ON people.id = apps.owner JOIN machines ON machines.id = web_logins.machine
		WHERE web_logins.secret_hash = $1 AND web_logins.state_hash IS NULL AND web_logins.expires > now() AND web_logins.port = $2 AND short_name = $3
			AND machines.owner = apps.owner AND machines.removed IS NULL AND `+live+` AND issuer = $4 AND sub = ANY($5)`,
		hash(secret), a.port, a.machine, s.issuer, allowed).
		Scan(append([]any{&browser.ID, &browser.Name, &browser.Created, &browser.Used, &browser.owner, &old}, m.columns()...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoSignin
	}
	if err == nil && old {
		_, err = s.db.Exec(ctx, `UPDATE apps SET used = now() WHERE id = $1`, browser.ID)
	}
	return browser, m, err
}
