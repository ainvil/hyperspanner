package server

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/oauth2"
)

func TestSignIn(t *testing.T) {
	s := newServer(t, "someone, ada")
	person, verifier := browser(t), oauth2.GenerateVerifier()

	page := s.toConfirm(person, "ada", verifier, `Ada's <b>Mac</b>`)
	equal(t, page.StatusCode, http.StatusOK)
	if !strings.Contains(page.body, "Ada&#39;s &lt;b&gt;Mac&lt;/b&gt;") {
		t.Fatalf("the page does not name the app:\n%s", page.body)
	}
	policy := page.Header.Get("Content-Security-Policy")
	if !strings.Contains(policy, "frame-ancestors 'none'") || !strings.Contains(policy, "form-action 'self'") {
		t.Fatalf("the page's policy is %q", policy)
	}
	secret := pageSecret(t, page)
	toApp := post(t, person, s.url+"/login/confirm", url.Values{"secret": {secret}})
	code := codeOnPage(t, toApp)
	// The yes works once too.
	equal(t, post(t, person, s.url+"/login/confirm", url.Values{"secret": {secret}}).StatusCode, http.StatusForbidden)

	res := s.exchange(code, verifier)
	equal(t, res.StatusCode, http.StatusOK)
	var got struct {
		Token string
		App   App
	}
	check(t, json.Unmarshal([]byte(res.body), &got))
	token, err := base64.RawURLEncoding.DecodeString(got.Token)
	check(t, err)
	equal(t, len(token), 32)
	app := testApp{s, got.App.ID, got.Token}
	app.connect(websocket.DialOptions{}).CloseNow()

	// The database and the log have none of the secrets.
	var dump string
	check(t, s.db.QueryRow(context.Background(),
		`SELECT coalesce(string_agg(apps::text, ''), '') || (SELECT coalesce(string_agg(signins::text, ''), '') FROM signins) FROM apps`).Scan(&dump))
	eventually(t, 5*time.Second, "the log says that the app is lost", func() bool { return strings.Contains(s.log.String(), "app lost") })
	for name, value := range map[string]string{
		"token": got.Token, "code": code, "verifier": verifier, "page's secret": secret, "client secret": clientSecret,
		"database's password": strings.Split(strings.Split(postgres, "@")[0], ":")[2],
	} {
		if strings.Contains(s.log.String(), value) || strings.Contains(dump, value) {
			t.Errorf("the log or the database has the %s", name)
		}
	}
	for _, event := range []string{"app added", "app connected", "sub=ada"} {
		if !strings.Contains(s.log.String(), event) {
			t.Errorf("the log lacks %q", event)
		}
	}
}

func TestPersonNotOnTheList(t *testing.T) {
	for _, allowed := range []string{"", "ada,alan"} {
		t.Run("the list "+allowed, func(t *testing.T) {
			s := newServer(t, allowed)
			page := s.toConfirm(browser(t), "eve|42", oauth2.GenerateVerifier(), "Eve's Mac")
			equal(t, page.StatusCode, http.StatusForbidden)
			if !strings.Contains(page.body, "<code>eve|42</code>") || secretField.MatchString(page.body) {
				t.Fatalf("the page does not only name the person's sub:\n%s", page.body)
			}
			var rows int
			check(t, s.db.QueryRow(context.Background(),
				`SELECT (SELECT count(*) FROM people) + (SELECT count(*) FROM signins) + (SELECT count(*) FROM apps)`).Scan(&rows))
			equal(t, rows, 0)
			eventually(t, 5*time.Second, "the log has the refusal", func() bool {
				log := s.log.String()
				return strings.Contains(log, "not on the list") && strings.Contains(log, "eve|42")
			})
		})
	}
}

// TestWithoutToken covers every address, since the server serves only what routes returns.
func TestWithoutToken(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	runner := app.addMachine("box").join()
	s.sql(`INSERT INTO plugin_hosts (owner, key_hash) SELECT id, $1 FROM people`, hash("the-key-of-a-plugin-host"))
	// What anybody gets. Add an address here only if it gives out nothing but the login, a health check, an installer, or the public key for identities and where it is.
	open := map[string]int{
		"GET /health":                  http.StatusOK,
		"GET /install.sh":              http.StatusOK,
		"GET /install-runner.sh":       http.StatusOK,
		"GET /release/" + linuxArchive: http.StatusOK,
		"GET /release/" + macArchive:   http.StatusOK,
		// This server has no key for signed identities.
		"GET /.well-known/openid-configuration": http.StatusNotFound,
		"GET " + keysPath:                       http.StatusNotFound,
		"GET /login":                            http.StatusBadRequest,
		"GET /login/browser":                    http.StatusSeeOther,
		"GET /login/web":                        http.StatusBadRequest,
		"GET /login/callback":                   http.StatusForbidden,
		"POST /login/confirm":                   http.StatusForbidden,
		"POST /login/token":                     http.StatusBadRequest,
		// It gives out a key, but only for a token that an app got.
		"POST /api/runner/join": http.StatusBadRequest,
		// The same, for a token from the server's page.
		"POST /api/plugin-host/join": http.StatusBadRequest,
	}
	for _, route := range (&server{}).routes() {
		method, path, _ := strings.Cut(route.pattern, " ")
		// The secret that works here, and those that work only elsewhere.
		secrets, id := []string{app.token, runner.key, "the-key-of-a-plugin-host"}, app.id
		if route.runner != nil || route.git != nil {
			secrets[0], secrets[1] = secrets[1], secrets[0]
		}
		if route.host != nil {
			secrets[0], secrets[2] = secrets[2], secrets[0]
		}
		secret := secrets[0]
		if strings.Contains(path, "/machines/") {
			id = runner.id
		}
		path = strings.NewReplacer("{id}", id, "{$}", "").Replace(path)
		for _, header := range []string{"", "Bearer", "Bearer wrong", "Basic " + secret, secret, "Bearer " + secrets[1], "Bearer " + secrets[2],
			"Basic " + base64.StdEncoding.EncodeToString([]byte(secret+":")), "Basic " + base64.StdEncoding.EncodeToString([]byte("hyperspanner:"+secrets[1]))} {
			// A secret in the address does not count.
			req, err := http.NewRequest(method, s.url+path+"?token="+secret+"&access_token="+secret+"&key="+secret, nil)
			check(t, err)
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			res := do(t, browser(t), req)
			want, ok := open[route.pattern]
			if route.page != nil {
				want = http.StatusUnauthorized
				if !strings.Contains(res.body, `href="/login/browser"`) || strings.Contains(res.body, ">box<") {
					t.Errorf("%s with %q shows\n%s", route.pattern, header, res.body)
				}
			} else if route.git != nil {
				want = http.StatusUnauthorized
				equal(t, res.Header.Get("WWW-Authenticate"), `Basic realm="hyperspanner"`)
			} else if !ok {
				want = http.StatusUnauthorized
				if code := res.refusedWith(); !slices.Contains([]string{"no_token", "unknown_token", "no_key", "unknown_key"}, code) {
					t.Errorf("%s with %q is refused with %q", route.pattern, header, code)
				}
			}
			if res.StatusCode != want {
				t.Errorf("%s with %q answers %d, want %d", route.pattern, header, res.StatusCode, want)
			}
		}
	}
	equal(t, get(t, browser(t), s.url+"/nothing").StatusCode, http.StatusNotFound)
	equal(t, app.call("GET", "/api/apps").StatusCode, http.StatusOK)
	equal(t, len(app.machines()), 1)
	runner.connect()
}

func TestPersonLeavesTheList(t *testing.T) {
	s := newServer(t, "ada,alan")
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	conn := ada.connect(websocket.DialOptions{})
	verifier := oauth2.GenerateVerifier()
	code := s.appCode("ada", verifier, "Second Mac")

	ended := make(chan error, 1)
	go func() {
		_, _, err := conn.Read(context.Background())
		ended <- err
	}()
	s.stop()
	equal(t, websocket.CloseStatus(<-ended), websocket.StatusServiceRestart)
	s.env["HYPERSPANNER_ALLOWED_SUBS"] = "alan"
	s.start()

	for _, path := range []string{"/api/apps", controlPath} {
		res := ada.call("GET", path)
		equal(t, res.StatusCode, http.StatusForbidden)
		equal(t, res.refusedWith(), "not_allowed")
	}
	equal(t, s.exchange(code, verifier).refusedWith(), "not_allowed")
	alan.connect(websocket.DialOptions{})
}

func TestTokenEndsWithoutUse(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	recent := func() (recent bool) {
		check(t, s.db.QueryRow(context.Background(), `SELECT used > now() - interval '1 minute' FROM apps`).Scan(&recent))
		return recent
	}

	s.sql(`UPDATE apps SET used = now() - interval '90 days' + interval '1 minute'`)
	conn := app.connect(websocket.DialOptions{})
	equal(t, recent(), true)
	// An open connection counts as use.
	conn.CloseRead(context.Background())
	s.sql(`UPDATE apps SET used = now() - interval '80 days'`)
	eventually(t, checkEvery+5*time.Second, "the use is noted", recent)
	conn.CloseNow()

	s.sql(`UPDATE apps SET used = now() - interval '90 days'`)
	for range 2 {
		equal(t, app.call("GET", "/api/apps").refusedWith(), "expired")
		equal(t, app.call("GET", controlPath).refusedWith(), "expired")
	}
}

func TestRemoveApp(t *testing.T) {
	s := newServer(t, "ada,alan")
	mac, old, alan := s.signIn("ada", "Mac"), s.signIn("ada", "Old Mac"), s.signIn("alan", "Alan's Mac")

	var list struct {
		Apps []App
		Self string
	}
	check(t, json.Unmarshal([]byte(mac.call("GET", "/api/apps").body), &list))
	names := []string{}
	for _, app := range list.Apps {
		names = append(names, app.Name)
	}
	if !slices.Equal(names, []string{"Mac", "Old Mac"}) || list.Self != mac.id {
		t.Fatalf("the list is %+v", list)
	}

	stays, other := mac.connect(websocket.DialOptions{}), alan.connect(websocket.DialOptions{})
	first, second := old.connect(websocket.DialOptions{}), old.connect(websocket.DialOptions{})
	deaf, stubborn := old.connectDeaf(), old.connectDeaf()
	stubbornEnd := make(chan error, 1)
	go func() {
		in := bufio.NewReader(stubborn)
		if _, err := in.ReadBytes(0x88); err != nil { // the first byte of the close
			stubbornEnd <- err
			return
		}
		// A whole message, then the head of one with 2^40 bytes, which comes slowly.
		stubborn.Write([]byte{0x81, 0x81, 0, 0, 0, 0, 'x', 0x81, 0xff, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
		go func() {
			for err := error(nil); err == nil; time.Sleep(50 * time.Millisecond) {
				_, err = stubborn.Write([]byte{'x'})
			}
		}()
		_, err := io.Copy(io.Discard, in)
		stubbornEnd <- err
	}()

	// Only its own person can remove an app.
	equal(t, alan.call("DELETE", "/api/apps/"+old.id).refusedWith(), "no_app")
	equal(t, mac.call("DELETE", "/api/apps/nonsense").refusedWith(), "no_app")
	equal(t, old.call("GET", "/api/apps").StatusCode, http.StatusOK)

	equal(t, mac.call("DELETE", "/api/apps/"+old.id).StatusCode, http.StatusNoContent)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, conn := range []*websocket.Conn{first, second} {
		_, _, err := conn.Read(ctx)
		equal(t, websocket.CloseStatus(err), 4001)
	}
	deadline, _ := ctx.Deadline()
	deaf.SetReadDeadline(deadline)
	_, err := io.Copy(io.Discard, deaf)
	check(t, err) // none, as the connection ended before the deadline
	select {
	case <-stubbornEnd:
	case <-ctx.Done():
		t.Fatal("the stubborn app is still connected")
	}

	for _, path := range []string{"/api/apps", controlPath} {
		res := old.call("GET", path)
		equal(t, res.StatusCode, http.StatusUnauthorized)
		equal(t, res.refusedWith(), "removed")
	}
	equal(t, mac.call("DELETE", "/api/apps/"+old.id).StatusCode, http.StatusNoContent)
	for _, conn := range []*websocket.Conn{stays, other} {
		reading := conn.CloseRead(context.Background())
		check(t, conn.Ping(reading))
	}
}

// TestRemovalNobodyTold covers a removal whose server did not learn that it worked.
func TestRemovalNobodyTold(t *testing.T) {
	s := newServer(t, "ada")
	conn := s.signIn("ada", "Mac").connect(websocket.DialOptions{})
	s.sql(`UPDATE apps SET removed = now()`)
	ctx, cancel := context.WithTimeout(context.Background(), checkEvery+5*time.Second)
	defer cancel()
	_, _, err := conn.Read(ctx)
	equal(t, websocket.CloseStatus(err), 4001)
}

// TestRemoveWhileConnecting removes an app while its connections open, so that some are between the check of the token and the list of connections.
func TestRemoveWhileConnecting(t *testing.T) {
	s := newServer(t, "ada")
	mac := s.signIn("ada", "Mac")
	for range 15 {
		old := s.signIn("ada", "Old Mac")
		var connecting sync.WaitGroup
		for i := range 8 {
			connecting.Go(func() {
				time.Sleep(time.Duration(i) * time.Millisecond)
				conn, _, err := old.dial(websocket.DialOptions{})
				if err != nil {
					return // refused already
				}
				defer conn.CloseNow()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				for err == nil {
					_, _, err = conn.Read(ctx)
				}
				if got := websocket.CloseStatus(err); got != 4001 {
					t.Errorf("a connection of a removed app ended with %v", err)
				}
			})
		}
		time.Sleep(4 * time.Millisecond)
		equal(t, mac.call("DELETE", "/api/apps/"+old.id).StatusCode, http.StatusNoContent)
		connecting.Wait()
	}
}

func TestCode(t *testing.T) {
	s := newServer(t, "ada")
	verifier := oauth2.GenerateVerifier()
	newCode := func() string { return s.appCode("ada", verifier, "Mac") }

	t.Run("works once", func(t *testing.T) {
		code := newCode()
		var exchanges sync.WaitGroup
		got := make(chan int, 10)
		for range cap(got) {
			exchanges.Go(func() { got <- s.exchange(code, verifier).StatusCode })
		}
		exchanges.Wait()
		close(got)
		worked := 0
		for status := range got {
			if status == http.StatusOK {
				worked++
			} else {
				equal(t, status, http.StatusForbidden)
			}
		}
		equal(t, worked, 1)
	})
	t.Run("works for one minute", func(t *testing.T) {
		code := newCode()
		s.sql(`UPDATE signins SET expires = expires - interval '50 seconds'`)
		equal(t, s.exchange(code, verifier).StatusCode, http.StatusOK)
		code = newCode()
		s.sql(`UPDATE signins SET expires = expires - interval '60 seconds'`)
		equal(t, s.exchange(code, verifier).refusedWith(), "bad_code")
	})
	t.Run("needs the app's verifier", func(t *testing.T) {
		code := newCode()
		equal(t, s.exchange(code, "").refusedWith(), "bad_request")
		equal(t, s.exchange(code, oauth2.GenerateVerifier()).refusedWith(), "bad_code")
		equal(t, s.exchange(code, verifier).refusedWith(), "bad_code") // the wrong one has used it up
	})
	t.Run("needs the person's yes", func(t *testing.T) {
		secret := pageSecret(t, s.toConfirm(browser(t), "ada", verifier, "Mac"))
		equal(t, s.exchange(secret, verifier).refusedWith(), "bad_code")
	})
}

func TestConfirmationEnds(t *testing.T) {
	s := newServer(t, "ada")
	person := browser(t)
	secret := pageSecret(t, s.toConfirm(person, "ada", oauth2.GenerateVerifier(), "Mac"))
	s.sql(`UPDATE signins SET expires = expires - interval '10 minutes'`)
	equal(t, post(t, person, s.url+"/login/confirm", url.Values{"secret": {secret}}).StatusCode, http.StatusForbidden)
}

func TestAnotherProviderHasOtherPeople(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	s.sql(`UPDATE people SET issuer = 'https://another.example'`)
	equal(t, app.call("GET", "/api/apps").refusedWith(), "not_allowed")
	var list struct{ Apps []App }
	check(t, json.Unmarshal([]byte(s.signIn("ada", "New Mac").call("GET", "/api/apps").body), &list))
	equal(t, len(list.Apps), 1)
}

func TestGuideForNewAddressOfProvider(t *testing.T) {
	guide, err := os.ReadFile("../../docs/deploy/README.md")
	check(t, err)
	_, after, _ := strings.Cut(string(guide), "```sql\n")
	commands, _, ok := strings.Cut(after, "```")
	if !ok {
		t.Fatal("the guide has no SQL")
	}
	s := newServer(t, "ada, bob, eve")
	ada, bob := s.signIn("ada", "Mac"), s.signIn("bob", "Mac")
	// As if the server had another address of the provider until now.
	s.sql(`UPDATE people SET issuer = 'https://login.example.com'`)
	equal(t, ada.call("GET", "/api/apps").refusedWith(), "not_allowed")
	s.signIn("ada", "New Mac")        // is another person now
	eve := s.signIn("eve", "New Mac") // was not there before

	commands = strings.ReplaceAll(commands, "https://new-login.example.com", issuer)
	s.sql(commands)
	s.sql(commands) // a second time changes nothing
	for _, app := range []testApp{ada, bob, eve} {
		equal(t, app.call("GET", "/api/apps").StatusCode, http.StatusOK)
	}
	var list struct{ Apps []App }
	check(t, json.Unmarshal([]byte(s.signIn("ada", "Next Mac").call("GET", "/api/apps").body), &list))
	equal(t, len(list.Apps), 2) // without the one of the person in between
}

func TestLoginRefusesRequest(t *testing.T) {
	s := newServer(t, "ada")
	good := url.Values{"name": {"Mac"}, "code_challenge": {oauth2.S256ChallengeFromVerifier("x")}}
	for name, values := range map[string][]string{
		"name":           {"", " ", strings.Repeat("x", 101), "Mac\a", "Mac \u202e", "\xff"},
		"code_challenge": {"", "short", strings.Repeat("?", 43)},
		"port":           {"43210"}, // an old app, which would wait there for the code
	} {
		for _, value := range values {
			q := maps.Clone(good)
			q[name] = []string{value}
			res := get(t, browser(t), s.url+"/login?"+q.Encode())
			if res.StatusCode != http.StatusBadRequest || res.Header.Get("Set-Cookie") != "" {
				t.Errorf("%s=%q answers %d", name, value, res.StatusCode)
			}
			if command := html.EscapeString("curl -fsSL '" + s.url + "/install.sh' | sh"); name == "port" && !strings.Contains(res.body, command) {
				t.Errorf("the page for an old app does not say how to update it:\n%s", res.body)
			}
		}
	}
	equal(t, get(t, browser(t), s.url+"/login?"+good.Encode()).StatusCode, http.StatusSeeOther)
}

func TestSignInStaysInOneBrowser(t *testing.T) {
	s := newServer(t, "ada")
	verifier := oauth2.GenerateVerifier()
	person, stranger := browser(t), browser(t)

	// Somebody else's link back from the provider, with and without a sign-in of one's own.
	back := post(t, stranger, get(t, stranger, s.loginAddress(verifier, "Mac")).location(), url.Values{"sub": {"ada"}}).location()
	equal(t, get(t, person, back).StatusCode, http.StatusForbidden)
	get(t, person, s.loginAddress(verifier, "Mac"))
	equal(t, get(t, person, back).StatusCode, http.StatusForbidden)

	// Another name than the login page has checked.
	forger := browser(t)
	back = post(t, forger, get(t, forger, s.loginAddress(verifier, "Mac")).location(), url.Values{"sub": {"ada"}}).location()
	address, err := url.Parse(s.url)
	check(t, err)
	cookie := forger.Jar.Cookies(address)[0]
	value, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	check(t, err)
	changed := strings.Replace(string(value), `"Mac"`, `""`, 1)
	if changed == string(value) {
		t.Fatalf("the cookie has no name: %s", value)
	}
	forger.Jar.SetCookies(address, []*http.Cookie{{Name: cookie.Name, Value: base64.RawURLEncoding.EncodeToString([]byte(changed))}})
	equal(t, get(t, forger, back).StatusCode, http.StatusForbidden)

	// The yes for somebody else's page.
	secret := pageSecret(t, s.toConfirm(stranger, "ada", verifier, "Mac"))
	confirm := s.url + "/login/confirm"
	equal(t, post(t, browser(t), confirm, url.Values{"secret": {secret}}).StatusCode, http.StatusForbidden)
	equal(t, post(t, person, confirm, url.Values{"secret": {secret}}).StatusCode, http.StatusForbidden)
	equal(t, post(t, stranger, confirm, nil).StatusCode, http.StatusForbidden)

	// The yes from another site's page, even in the right browser.
	for header, value := range map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "same-site"} {
		req, err := http.NewRequest("POST", confirm, strings.NewReader(url.Values{"secret": {secret}}.Encode()))
		check(t, err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set(header, value)
		equal(t, do(t, stranger, req).StatusCode, http.StatusForbidden)
	}
	equal(t, post(t, stranger, confirm, url.Values{"secret": {secret}}).StatusCode, http.StatusOK)
}

func TestIDTokenIsChecked(t *testing.T) {
	s := newServer(t, "ada")
	for claims, want := range map[string]int{
		`{}`:                             http.StatusOK,
		`{"nonce":"another"}`:            http.StatusBadGateway,
		`{"aud":"another"}`:              http.StatusBadGateway,
		`{"iss":"https://evil.example"}`: http.StatusBadGateway,
		`{"exp":1}`:                      http.StatusBadGateway,
		`{"sub":""}`:                     http.StatusForbidden,
		`{"sub":"eve","email":"ada"}`:    http.StatusForbidden,
	} {
		person := browser(t)
		toProvider := get(t, person, s.loginAddress(oauth2.GenerateVerifier(), "Mac")).location()
		back := post(t, person, toProvider, url.Values{"sub": {"ada"}, "claims": {claims}}).location()
		if got := get(t, person, back).StatusCode; got != want {
			t.Errorf("an ID token with %s gets %d, want %d", claims, got, want)
		}
	}
}

func TestCookieOverHTTPS(t *testing.T) {
	s := newServer(t, "ada")
	s.stop()
	s.env["HYPERSPANNER_PUBLIC_URL"] = "https://hyperspanner.example/"
	s.start()
	res := get(t, browser(t), s.loginAddress("x", "Mac"))
	cookie := res.Header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "__Host-hyperspanner-signin=") || !strings.HasSuffix(cookie, "; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Lax") {
		t.Errorf("the cookie is %q", cookie)
	}
	if !strings.Contains(res.location(), url.QueryEscape("https://hyperspanner.example/login/callback")) {
		t.Errorf("the provider gets %q", res.location())
	}
}

func TestPings(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	pings := make(chan time.Time, 100)
	conn := app.connect(websocket.DialOptions{OnPingReceived: func(context.Context, []byte) bool {
		pings <- time.Now()
		return true
	}})
	conn.CloseRead(context.Background())
	deaf := app.connectDeaf()
	began := time.Now()
	deaf.SetReadDeadline(began.Add(25 * time.Second))
	_, err := io.Copy(io.Discard, deaf)
	check(t, err)
	if took := time.Since(began); took < 14*time.Second {
		t.Errorf("the server gave up after %v", took)
	}
	if n := len(pings); n < 2 {
		t.Errorf("the server sent %d pings in %v", n, time.Since(began))
	}
	check(t, conn.Ping(context.Background())) // the one that answers stays
}

func TestDatabaseFault(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	s.sql(`ALTER TABLE apps RENAME TO elsewhere`)
	res := app.call("GET", "/api/apps")
	equal(t, res.StatusCode, http.StatusInternalServerError)
	equal(t, res.refusedWith(), "failed") // the app keeps its token
}

func TestNewerDatabase(t *testing.T) {
	s := newServer(t, "ada")
	s.stop()
	s.sql(`INSERT INTO schema_version VALUES (1000)`)
	cmd := exec.Command(program)
	for name, value := range s.env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "its tables have version 1000") {
		t.Fatalf("the server says %v:\n%s", err, out)
	}
}

func TestReadConfig(t *testing.T) {
	good := map[string]string{
		"HYPERSPANNER_LISTEN":             "127.0.0.1:0",
		"HYPERSPANNER_PUBLIC_URL":         "https://hyperspanner.example",
		"HYPERSPANNER_DATABASE_URL":       "postgres://db",
		"HYPERSPANNER_OIDC_ISSUER":        "https://login.example/",
		"HYPERSPANNER_OIDC_CLIENT_ID":     "id",
		"HYPERSPANNER_OIDC_CLIENT_SECRET": "secret",
		"HYPERSPANNER_OIDC_SCOPES":        "openid profile",
		"HYPERSPANNER_ALLOWED_SUBS":       "",
	}
	read := func(env map[string]string) (Config, error) {
		return ReadConfig(func(name string) (string, bool) { value, ok := env[name]; return value, ok })
	}
	c, err := read(good)
	check(t, err)
	if len(c.Allowed) != 0 || c.Issuer != "https://login.example/" || !slices.Equal(c.Scopes, []string{"openid", "profile"}) {
		t.Fatalf("got %+v", c)
	}
	equal(t, c.Backend, "")
	equal(t, c.MaxMachines, 10)
	equal(t, c.NPMRegistry.String(), "https://registry.npmjs.org")
	equal(t, c.Web, nil)
	for _, web := range []string{"https://*.apps.example", "https://*.apps.hyperspanner.example", "https://*.spanner.example:8443"} {
		env := maps.Clone(good)
		env["HYPERSPANNER_WEB_URL"] = web
		c, err := read(env)
		check(t, err)
		equal(t, c.Web.String(), strings.Replace(web, "*.", "", 1))
	}
	usual := maps.Clone(good)
	usual["HYPERSPANNER_WEB_URL"] = "https://*.apps.example:443"
	c, err = read(usual)
	check(t, err)
	equal(t, c.Web.String(), "https://apps.example")
	for name := range good {
		env := maps.Clone(good)
		delete(env, name)
		if _, err := read(env); err == nil || !strings.Contains(err.Error(), name+" is missing") {
			t.Errorf("without %s: %v", name, err)
		}
	}
	for _, bad := range [][2]string{
		{"HYPERSPANNER_PUBLIC_URL", "http://hyperspanner.example"},
		{"HYPERSPANNER_PUBLIC_URL", "https://hyperspanner.example/path"},
		{"HYPERSPANNER_OIDC_ISSUER", "http://login.example"},
		{"HYPERSPANNER_OIDC_SCOPES", "profile"},
		{"HYPERSPANNER_BACKEND", "/no/such/program"},
		{"HYPERSPANNER_MAX_MACHINES", "-1"},
		{"HYPERSPANNER_MAX_MACHINES", "many"},
		{"HYPERSPANNER_IDENTITY_KEY_FILE", "/no/such/file"},
		{"HYPERSPANNER_NPM_REGISTRY", "http://npm.example"},
		{"HYPERSPANNER_WEB_URL", "https://apps.example"},
		{"HYPERSPANNER_WEB_URL", "https://a.*.apps.example"},
		{"HYPERSPANNER_WEB_URL", "https://*.apps.example/"},
		{"HYPERSPANNER_WEB_URL", "https://*.Apps.example"},
		{"HYPERSPANNER_WEB_URL", "https://*.user@apps.example"},
		{"HYPERSPANNER_WEB_URL", "http://*.apps.example"},
		{"HYPERSPANNER_WEB_URL", "http://*.apps.localhost"}, // the server's own address has https
		{"HYPERSPANNER_WEB_URL", "https://*.hyperspanner.example"},
		{"HYPERSPANNER_WEB_URL", "https://*.example"},
	} {
		env := maps.Clone(good)
		env[bad[0]] = bad[1]
		if _, err := read(env); err == nil || !strings.Contains(err.Error(), bad[0]) {
			t.Errorf("%s=%s: %v", bad[0], bad[1], err)
		}
	}
}
