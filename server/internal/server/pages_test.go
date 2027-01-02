package server

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// testPages is a browser in which a person has signed in to the server's pages.
type testPages struct {
	s       *testServer
	browser *http.Client
}

const phone = "Mozilla/5.0 (Android 16; Mobile; rv:150.0) Gecko/150.0 Firefox/150.0"

// openPages signs a person in, as from the link on the first page.
func (s *testServer) openPages(sub string) testPages {
	s.t.Helper()
	p := testPages{s, browser(s.t)}
	res := p.signIn(sub)
	equal(s.t, res.StatusCode, http.StatusSeeOther)
	equal(s.t, res.location(), "/")
	return p
}

// signIn returns the server's answer to the browser that comes back from the login provider.
func (p testPages) signIn(sub string) reply {
	p.s.t.Helper()
	toProvider := get(p.s.t, p.browser, p.s.url+"/login/browser")
	equal(p.s.t, toProvider.StatusCode, http.StatusSeeOther)
	back := post(p.s.t, p.browser, toProvider.location(), url.Values{"sub": {sub}})
	req, err := http.NewRequest("GET", back.location(), nil)
	check(p.s.t, err)
	req.Header.Set("User-Agent", phone)
	return do(p.s.t, p.browser, req)
}

// cookie is the secret of the browser.
func (p testPages) cookie() string {
	p.s.t.Helper()
	address, err := url.Parse(p.s.url)
	check(p.s.t, err)
	for _, c := range p.browser.Jar.Cookies(address) {
		if c.Name == "hyperspanner-browser" {
			return c.Value
		}
	}
	return ""
}

// open returns a page that has to have all of these texts.
func (p testPages) open(path string, texts ...string) reply {
	p.s.t.Helper()
	res := get(p.s.t, p.browser, p.s.url+path)
	equal(p.s.t, res.StatusCode, http.StatusOK)
	p.has(res, texts...)
	return res
}

func (p testPages) has(res reply, texts ...string) {
	p.s.t.Helper()
	for _, text := range texts {
		if !strings.Contains(html.UnescapeString(res.body), text) {
			p.s.t.Fatalf("the page lacks %q:\n%s", text, res.body)
		}
	}
}

// press sends a form, given as names and values.
func (p testPages) press(path string, fields ...string) reply {
	p.s.t.Helper()
	form := url.Values{}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return post(p.s.t, p.browser, p.s.url+path, form)
}

// goes sends a form that has to lead to the page next.
func (p testPages) goes(next, path string, fields ...string) {
	p.s.t.Helper()
	res := p.press(path, fields...)
	if res.StatusCode != http.StatusSeeOther || res.location() != next {
		p.s.t.Fatalf("%s leads to %d %q:\n%s", path, res.StatusCode, res.location(), res.body)
	}
}

// refuses sends a form that the server has to refuse with this.
func (p testPages) refuses(want *refusal, path string, fields ...string) {
	p.s.t.Helper()
	res := p.press(path, fields...)
	equal(p.s.t, res.StatusCode, want.status)
	p.has(res, want.Text)
}

func TestBrowserSignsIn(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	app.addMachine("box")
	pages := s.openPages("ada")
	secret := pages.cookie()
	home := pages.open("/", "box", "Mac", "Firefox on Android", "This browser")
	cookie := home.Header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "hyperspanner-browser="+secret+"; ") || !strings.HasSuffix(cookie, "; Path=/; Max-Age=2592000; HttpOnly; SameSite=Lax") {
		t.Errorf("the cookie is %q", cookie)
	}
	if policy := home.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "default-src 'none'") || !strings.Contains(policy, "frame-ancestors 'none'") {
		t.Errorf("the page's policy is %q", policy)
	}
	var hashed bool
	check(t, s.db.QueryRow(context.Background(), `SELECT token_hash = $1 FROM apps WHERE browser`, hash(secret)).Scan(&hashed))
	equal(t, hashed, true)
	equal(t, strings.Contains(s.log.String(), secret), false)

	// Another person sees none of it.
	other := s.openPages("alan")
	if body := other.open("/").body; strings.Contains(body, ">box<") || strings.Contains(body, ">Mac<") {
		t.Errorf("alan sees what is ada's:\n%s", body)
	}
	box := app.machines()[0].ID
	for _, path := range []string{"", "/settings", "/command", "/remove", "/deletion"} {
		equal(t, get(t, other.browser, s.url+"/machines/"+box+path).StatusCode, http.StatusNotFound)
	}
	other.refuses(refusedNoApp, "/apps/"+app.id+"/remove")
	other.refuses(refusedNoMachine, "/machines/"+box+"/remove")

	// The secret of a browser is not the token of an app, and the other way around.
	equal(t, testApp{s, "", secret}.call("GET", "/api/machines").refusedWith(), "unknown_token")
	req, err := http.NewRequest("GET", s.url+"/", nil)
	check(t, err)
	req.AddCookie(&http.Cookie{Name: "hyperspanner-browser", Value: app.token})
	equal(t, do(t, browser(t), req).StatusCode, http.StatusUnauthorized)

	// The cookie ends after 30 days without use, and each use begins them again.
	s.sql(`UPDATE apps SET used = now() - interval '30 days' + interval '1 minute'`)
	pages.open("/")
	s.sql(`UPDATE apps SET used = now() - interval '29 days'`)
	pages.open("/")
	s.sql(`UPDATE apps SET used = now() - interval '30 days'`)
	ended := get(t, pages.browser, s.url+"/")
	equal(t, ended.StatusCode, http.StatusUnauthorized)
	pages.has(ended, "not signed in any more")
	equal(t, pages.cookie(), "")
	equal(t, strings.Contains(app.call("GET", "/api/apps").body, "Firefox"), false)
}

func TestBrowserIsSignedOut(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	pages, other := s.openPages("ada"), s.openPages("ada")
	id := regexp.MustCompile(`This browser</p><a href="/apps/([^/]+)/remove"`).FindStringSubmatch(pages.open("/").body)[1]

	// The app's list has the browsers too, and can sign one out.
	equal(t, strings.Count(app.call("GET", "/api/apps").body, `"Firefox on Android"`), 2)
	equal(t, app.call("DELETE", "/api/apps/"+id).StatusCode, http.StatusNoContent)
	equal(t, get(t, pages.browser, s.url+"/").StatusCode, http.StatusUnauthorized)

	other.open("/apps/"+app.id+"/remove", "Remove “", "Mac")
	other.goes("/", "/apps/"+app.id+"/remove")
	equal(t, app.call("GET", "/api/apps").refusedWith(), "removed")
	self := regexp.MustCompile(`This browser</p><a href="(/apps/[^/]+/remove)"`).FindStringSubmatch(other.open("/").body)[1]
	other.open(self, "Sign out of this browser?")
	other.goes("/", self)
	equal(t, other.cookie(), "")
	equal(t, get(t, other.browser, s.url+"/").StatusCode, http.StatusUnauthorized)
}

func TestBrowserOfAPersonNotOnTheList(t *testing.T) {
	s := newServer(t, "ada")
	eve := testPages{s, browser(t)}
	res := eve.signIn("eve")
	equal(t, res.StatusCode, http.StatusForbidden)
	eve.has(res, "You are not on the list", "eve")
	equal(t, eve.cookie(), "")
	equal(t, get(t, eve.browser, s.url+"/").StatusCode, http.StatusUnauthorized)

	s.signIn("ada", "Mac").addMachine("box")
	ada := s.openPages("ada")
	s.stop()
	s.env["HYPERSPANNER_ALLOWED_SUBS"] = "alan"
	s.start()
	res = get(t, ada.browser, s.url+"/")
	equal(t, res.StatusCode, http.StatusForbidden)
	equal(t, strings.Contains(res.body, ">box<"), false)
}

// A browser sends the cookie with some requests that another site has it send.
func TestChangesFromOtherSites(t *testing.T) {
	s, app, f := newBackendServer(t)
	r := app.created(f, "box")
	pages := s.openPages("ada")
	before := app.call("GET", "/api/machines").body
	for _, route := range (&server{}).routes() {
		method, path, _ := strings.Cut(route.pattern, " ")
		if route.page == nil || method == "GET" {
			continue
		}
		id := r.id
		if strings.HasPrefix(path, "/apps/") {
			id = app.id
		}
		for header, value := range map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "same-site"} {
			form := url.Values{"name": {"box"}, "sleep": {"never"}, "others": {"true"}, "cpus": {"1"}, "memory": {"1"}, "disk": {"1"}}
			req, err := http.NewRequest(method, s.url+strings.ReplaceAll(path, "{id}", id), strings.NewReader(form.Encode()))
			check(t, err)
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set(header, value)
			res := do(t, pages.browser, req)
			if res.StatusCode != http.StatusForbidden || !strings.Contains(html.UnescapeString(res.body), refusedOtherSite.Text) {
				t.Errorf("%s with %s %q answers %d:\n%s", route.pattern, header, value, res.StatusCode, res.body)
			}
		}
	}
	equal(t, app.call("GET", "/api/machines").body, before)
	equal(t, app.call("GET", "/api/settings").body, `{"sleepAfter":30,"updateEvery":7,"personalUpdateEvery":null}`+"\n")
}

func TestPagesChangeMachines(t *testing.T) {
	s, app, f := newBackendServer(t)
	pages := s.openPages("ada")
	pages.open("/", "You have not added a machine yet.")
	pages.open("/machines/new", `name="cpus" required min="1" value="4"`, `name="memory" required min="1" value="8"`, `name="disk" required min="1" value="40"`)
	create := func(name, cpus, memory, disk string) []string {
		return []string{"name", name, "cpus", cpus, "memory", memory, "disk", disk}
	}
	pages.refuses(refusedName, "/machines/create", create("", "1", "1", "1")...)
	for _, size := range [][]string{create("x", "0", "1", "1"), create("x", "", "1", "1"), create("x", "1", "2097152", "1"), create("x", "1", "1", "-1")} {
		pages.refuses(refusedSize, "/machines/create", size...)
	}
	equal(t, len(app.machines()), 0)
	res := pages.press("/machines/create", create("a <b>box</b>", "2", "4", "20")...)
	equal(t, res.StatusCode, http.StatusSeeOther)
	id := app.machines()[0].ID
	equal(t, res.location(), "/machines/"+id)
	equal(t, *app.machines()[0].Size, Size{2, 4096, 20})
	page := "/machines/" + id
	if body := pages.open(page).body; strings.Contains(body, "<b>") {
		t.Errorf("the name is part of the page:\n%s", body)
	}

	// A page does not refresh if that would take away what the person types, or a command.
	app.reaches(id, stateJoining)
	equal(t, pages.open("/", "has yet to join").Header.Get("Refresh"), "3")
	equal(t, pages.open(page, "has yet to join").Header.Get("Refresh"), "3")
	for _, path := range []string{"/machines/new", "/settings", page + "/settings", page + "/deletion"} {
		equal(t, pages.open(path).Header.Get("Refresh"), "")
	}
	pages.refuses(refusedCreating, page+"/command")
	r := app.boots(f, id).connect()
	eventually(t, 10*time.Second, "the page stays as it is", func() bool { return pages.open(page).Header.Get("Refresh") == "" })
	pages.open(page, "Running", "2 processors, 4096 MiB of memory, 20 GiB of disk")
	r.says(`{"t":"needs","needs":[{"kind":"ssh","text":"1"},{"kind":"a new one"},{"kind":"agent","session":"one"},{"kind":"agent","session":"two"},{"kind":"report","session":"one","text":"an-id"}]}`)
	eventually(t, 5*time.Second, "the page says what needs the machine", func() bool {
		body := pages.open(page).body
		return strings.Contains(body, "Somebody is logged in over SSH (1)") && strings.Contains(body, "a new one") &&
			strings.Contains(body, "<li>An agent works ×2</li><li>A report is on its way</li>")
	})

	pages.goes(page, page+"/stop")
	app.reaches(id, stateStopped)
	pages.open(page, "Stopped", "Start")
	f.write("fault", "start begun fail always")
	pages.goes(page, page+"/start")
	eventually(t, 10*time.Second, "the page says why the start failed", func() bool { return strings.Contains(pages.open(page).body, "it failed at begun") })
	pages.open(page, "Try again now")
	f.remove("fault")
	pages.goes(page, page+"/start")
	app.reaches(id, stateRunning)

	pages.goes("/", "/settings", "sleep", "minutes", "minutes", "45")
	pages.open("/", "After 45 minutes without use.")
	pages.refuses(refusedSleepTime, "/settings", "sleep", "minutes", "minutes", "0")
	pages.refuses(refusedSleepTime, "/settings", "sleep", "default")
	pages.open(page, "After 45 minutes without use. That is your setting for all machines.")
	pages.goes(page, page+"/settings", "sleep", "never", "minutes", "30")
	pages.open(page, "Never.")
	equal(t, int(*app.machine(id).SleepAfter), 0)
	for _, minutes := range []string{"", "null", `"never"`} {
		pages.refuses(refusedSleepTime, page+"/settings", "sleep", "minutes", "minutes", minutes)
	}
	pages.goes(page, page+"/settings", "sleep", "default", "minutes", "30")
	equal(t, app.machine(id).SleepAfter == nil, true)

	pages.goes(page, page+"/settings", "others", "true")
	equal(t, app.machine(id).ReachesOthers, true)
	pages.goes(page, page+"/settings", "name", "devbox")
	pages.refuses(refusedName, page+"/settings", "name", " \n")
	m := app.machine(id)
	equal(t, m.Name, "devbox")
	equal(t, m.ReachesOthers, true)
	pages.goes(page, page+"/settings", "others", "false")
	equal(t, app.machine(id).ReachesOthers, false)
	pages.refuses(refusedExists, page+"/remove")
}

func TestPagesAddAMachineWithACommand(t *testing.T) {
	s := newServer(t, "ada")
	app, pages := s.signIn("ada", "Mac"), s.openPages("ada")
	if body := pages.open("/machines/new").body; strings.Contains(body, "/machines/create") {
		t.Errorf("a server without a backend offers to create a machine:\n%s", body)
	}
	pages.refuses(refusedNoBackend, "/machines/create", "name", "x", "cpus", "1", "memory", "1", "disk", "1")
	command := regexp.MustCompile(`(?s)<pre class="command">curl -fsSL '` + regexp.QuoteMeta(s.url) + `/install-runner.sh' \| HYPERSPANNER_TOKEN=([\w-]+) sh</pre>`)
	shown := func(res reply) testMachine {
		t.Helper()
		equal(t, res.StatusCode, http.StatusOK)
		equal(t, res.Header.Get("Refresh"), "")
		res.body = html.UnescapeString(res.body)
		found := command.FindStringSubmatch(res.body)
		if found == nil {
			t.Fatalf("the page has no command:\n%s", res.body)
		}
		return testMachine{s, app.machines()[0].ID, found[1]}
	}
	pages.refuses(refusedName, "/machines/join", "name", "")
	first := shown(pages.press("/machines/join", "name", "box"))
	page := "/machines/" + first.id
	equal(t, pages.open(page, "Not connected").Header.Get("Refresh"), "3")
	r := first.join().connect()
	equal(t, pages.open(page, "Connected").Header.Get("Refresh"), "")
	pages.refuses(refusedNoBackend, page+"/stop")
	pages.refuses(refusedNoBackend, page+"/deletion", "name", "box")

	r.says(`{"t":"update","version":"new","error":"no <i>space</i>"}`)
	eventually(t, 5*time.Second, "the page has the runner's error", func() bool { return strings.Contains(pages.open(page).body, "no &lt;i&gt;space") })
	pages.goes(page+"?retries", page+"/update")
	res := pages.open(page+"?retries", "told the runner to update itself again")
	equal(t, res.Header.Get("Refresh"), "3; url="+page)
	r.says(`{"t":"update","version":"new"}`)
	eventually(t, 5*time.Second, "the page follows the update", func() bool { return strings.Contains(pages.open(page).body, "Updates its runner") })

	pages.open(page+"/command", "Get a new command")
	shown(pages.press(page + "/command")).join()
	equal(t, get(t, pages.browser, s.url+page+"/deletion").location(), page+"/remove")
	pages.open(page+"/remove", "Its sessions go on there")
	pages.goes("/", page+"/remove")
	equal(t, len(app.machines()), 0)
	res = get(t, pages.browser, s.url+page)
	equal(t, res.StatusCode, http.StatusNotFound)
	pages.has(res, "This machine is not in your list")
}

var confirmField = regexp.MustCompile(`name="confirm" value="([^"]+)"`)

func TestPagesDeleteAMachine(t *testing.T) {
	s, app, f := newBackendServer(t)
	d := app.deletionRunner(f, "my  box")
	title := `a secret <script>title</script>`
	d.loss = Loss{
		Sessions: []LostSession{
			{ID: "one", Title: &title, Transcript: true, Problem: "the script <b>fails</b>", Work: []LostWork{{Path: "/home/ada/<i>tree", Changes: []string{"?? <u>new"}, Commits: []string{"abc a secret commit"}}}},
			{ID: "two", Transcript: true, Work: []LostWork{}},
		},
		Repos: []LostRepo{{LostWork: LostWork{Path: "/home/ada/x", Changes: []string{}, Commits: []string{"def another", "and 7 more"}, Problem: "the remote does not answer", Rest: "hash"}, Sessions: []string{"one"}}},
	}
	d.serves()
	pages := s.openPages("ada")
	page := "/machines/" + d.id
	path := page + "/deletion"
	equal(t, get(t, pages.browser, s.url+page+"/remove").location(), path)
	equal(t, confirmField.MatchString(pages.open(path, "its whole disk", "files that Git ignores", "repos outside the home folder").body), false)
	pages.refuses(refusedOtherName, path)
	pages.refuses(refusedOtherName, path, "name", "box")
	equal(t, app.machine(d.id).Deletion == nil, true)

	// Giving it up.
	pages.goes(path, path, "name", "my box")
	first := app.asks(d.id)
	asks := pages.open(path, title, "the script <b>fails</b>", "/home/ada/<i>tree", "?? <u>new", "abc a secret commit", "New session",
		"/home/ada/x", "def another", "and 7 more", "the remote does not answer", "Its transcript is only on this machine.", "files that Git ignores")
	for _, tag := range []string{"<script", "<b>", "<i>", "<u>"} {
		if strings.Contains(asks.body, tag) {
			t.Errorf("a text of the person is part of the page: %s\n%s", tag, asks.body)
		}
	}
	equal(t, asks.Header.Get("Refresh"), "")
	equal(t, confirmField.FindStringSubmatch(asks.body)[1], first.ID)
	pages.open("/", "waits for your answer")
	pages.goes(page, path+"/cancel")
	equal(t, app.machine(d.id).Deletion == nil, true)

	// What another app has asked meanwhile is not what this page has shown.
	pages.goes(path, path, "name", "my box")
	shown := app.asks(d.id)
	app.deletes(d.id, "")
	newer := app.asks(d.id)
	equal(t, newer.ID == shown.ID, false)
	pages.refuses(refusedConfirm, path, "name", "my box", "confirm", shown.ID)
	pages.refuses(refusedOtherName, path, "name", "other", "confirm", newer.ID)
	equal(t, app.machine(d.id).Deletion.ID, newer.ID)
	equal(t, f.count("calls", "delete "+d.id), 0)

	f.write("fault", "delete begun fail always")
	pages.goes(path, path, "name", "my box", "confirm", newer.ID)
	eventually(t, 20*time.Second, "the page says why the delete failed", func() bool { return strings.Contains(pages.open(path).body, "it failed at begun") })
	equal(t, pages.open(path, "too late").Header.Get("Refresh"), "3")
	pages.refuses(refusedDeleting, path+"/cancel")
	f.remove("fault")
	app.deleted(f, d.id)
	equal(t, get(t, pages.browser, s.url+path).StatusCode, http.StatusNotFound)
	if strings.Contains(s.log.String(), "secret <") || strings.Contains(s.log.String(), "secret commit") {
		t.Error("the log has a title or a commit")
	}
}

// Without the backend, the server only takes the machine from its list.
func TestPagesForgetAMachine(t *testing.T) {
	s, app, f := newBackendServer(t)
	id := app.created(f, "box").id
	pages := s.openPages("ada")
	s.stop()
	delete(s.env, "HYPERSPANNER_BACKEND")
	s.start()
	path := "/machines/" + id + "/deletion"
	pages.goes(path, path, "name", "box")
	asks := pages.open(path, "from the list?", "The machine can still exist.", "Remove it from the list")
	pages.goes("/", path, "name", "box", "confirm", confirmField.FindStringSubmatch(asks.body)[1])
	equal(t, app.has(id), false)
	equal(t, f.power(id), stateRunning)
}

func TestStandingOfAMachine(t *testing.T) {
	text := func(s string) *string { return &s }
	made := func(wanted, state string, connected bool) Machine {
		return Machine{Connected: connected, backendFields: backendFields{Backend: text("x"), Wanted: &wanted, State: &state}}
	}
	for _, c := range []struct {
		m      Machine
		starts bool
		want   string
	}{
		{Machine{}, false, "Not connected"},
		{Machine{Connected: true}, false, "Connected"},
		{made("running", "running", true), false, "Running"},
		{made("running", "running", false), true, "Starts"},
		{made("running", "running", false), false, "Running, but not connected"},
		{made("running", "stopped", false), false, "Starts"},
		{made("stopped", "running", true), false, "Stops"},
		{made("stopped", "stopped", false), false, "Stopped"},
		{made("stopped", "creating", false), false, "Is being created"},
		{made("running", "gone", false), false, "Does not exist any more"},
	} {
		equal(t, standing(c.m, c.starts, false), c.want)
	}
}

func TestNameOfABrowser(t *testing.T) {
	for agent, want := range map[string]string{
		phone: "Firefox on Android",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1": "Safari on iPhone",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/150.0 Mobile/15E148 Safari/604.1":  "Chrome on iPhone",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36":                   "Chrome on Mac",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36 Edg/150.0.0.0":           "Edge on Windows",
		"Mozilla/5.0 (X11; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0":                                                                  "Firefox on Linux",
		"":            "A browser",
		"curl/8\n<b>": "A browser",
	} {
		equal(t, browserName(agent), want)
	}
}
