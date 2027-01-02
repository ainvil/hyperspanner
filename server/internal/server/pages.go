package server

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// On these pages, the person manages their machines and signed-in apps in a browser.
// They need no script. A page with a form to fill in or with a command does not refresh itself, since a refresh would take away what the person has typed or has yet to copy.

//go:embed pages.tmpl
var pagesText string

var pagesTemplate = template.Must(template.New("").Funcs(template.FuncMap{
	"style": func() template.CSS { return style },
	"when":  func(t time.Time) string { return t.UTC().Format("2 January 2006, 15:04 UTC") },
	"gib":   func(mib int32) int32 { return mib / 1024 },
	"after": func(after sleepTime) string {
		switch after {
		case 0:
			return "Never."
		case 1:
			return "After 1 minute without use."
		}
		return fmt.Sprintf("After %d minutes without use.", after)
	},
}).Parse(pagesText))

// browserLasts is how long a browser stays signed in without use. The database has the same time in `live`.
const browserLasts = 30 * 24 * time.Hour

// refreshAfter is the number of seconds after which a page loads again while something goes on.
const refreshAfter = "3"

// managePage is a page of this file.
type managePage struct {
	Title   string
	Back    string // the address of the page before, if there is one
	Content template.HTML
}

// show sends the page that the template with this name makes of data.
func show(w http.ResponseWriter, status int, title, back, name string, data any) {
	var content, all bytes.Buffer
	err := pagesTemplate.ExecuteTemplate(&content, name, data)
	if err == nil {
		// The template has escaped what it took from data.
		err = pagesTemplate.ExecuteTemplate(&all, "page", managePage{title, back, template.HTML(content.String())})
	}
	if err != nil {
		slog.Error("could not make a page", "page", name, "error", err)
		http.Error(w, "The server has a problem. Its log says more.", http.StatusInternalServerError)
		return
	}
	pageHeaders(w.Header(), "'self'")
	w.WriteHeader(status)
	w.Write(all.Bytes())
}

// showRefusal says why something did not work. Any error but a refusal is a fault of the server.
func showRefusal(w http.ResponseWriter, err error, back string) {
	why := refusalOf(err)
	show(w, why.status, "That did not work", back, "problem", why.Text)
}

func showSignin(w http.ResponseWriter, why string) {
	show(w, http.StatusUnauthorized, "Sign in", "", "signin", why)
}

// signInBrowser gives the browser its cookie, and sends it to the pages, or back to the web address that it came from.
func (s *server) signInBrowser(w http.ResponseWriter, r *http.Request, sub, secret string, web *webSignin) error {
	person, err := s.store.person(r.Context(), s.store.db, sub)
	if err != nil {
		return err
	}
	browser, err := s.store.addApp(r.Context(), person, browserName(r.UserAgent()), secret, true)
	if err != nil {
		return err
	}
	slog.Info("browser signed in", "app", browser.ID, "name", browser.Name, "sub", sub)
	s.setCookie(w, signinCookie, "", -1)
	s.setBrowserCookie(w, secret)
	if web != nil && s.Web != nil {
		s.toWebAddress(w, r, browser, *web)
		return nil
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}

func (s *server) setBrowserCookie(w http.ResponseWriter, secret string) {
	s.setCookie(w, browserCookie, secret, int(browserLasts/time.Second))
}

// browserName tells the person's browsers apart in the list of apps, as in "Firefox on Android".
func browserName(agent string) string {
	first := func(other string, names ...string) string {
		for i := 0; i < len(names); i += 2 {
			if strings.Contains(agent, names[i]) {
				return names[i+1]
			}
		}
		return other
	}
	// Most browsers also name others that they are like, so the order counts.
	browser := first("A browser", "Edg", "Edge", "OPR/", "Opera", "FxiOS/", "Firefox", "Firefox/", "Firefox", "CriOS/", "Chrome", "Chrome/", "Chrome", "Safari/", "Safari")
	system := first("", "iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "Mac OS X", "Mac", "Windows", "Windows", "CrOS", "ChromeOS", "Linux", "Linux")
	if system == "" {
		return browser
	}
	return browser + " on " + system
}

func (s *server) browserSecret(r *http.Request) string {
	cookie, err := r.Cookie(s.cookieName(browserCookie))
	if err != nil {
		return ""
	}
	return cookie.Value
}

// browserOf is the only check of the cookie of a signed-in browser.
func (s *server) browserOf(r *http.Request) (App, error) {
	secret := s.browserSecret(r)
	if secret == "" {
		return App{}, refusedNoToken
	}
	ctx, cancel := checking(r)
	defer cancel()
	return s.store.useToken(ctx, secret, true, s.Allowed)
}

// isSignedOut says whether a new sign-in would help after this error of browserOf.
func isSignedOut(err error) bool {
	return errors.Is(err, refusedNoToken) || errors.Is(err, refusedUnknown) || errors.Is(err, refusedRemoved) || errors.Is(err, refusedExpired)
}

// inBrowser lets only those through to handle who are signed in to the pages, and only a change that one of these pages asks for.
func (s *server) inBrowser(handle func(http.ResponseWriter, *http.Request, App)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.ownPages.Check(r); err != nil {
			slog.Warn("refused a change", "why", "it did not come from the server's own page", "error", err)
			showRefusal(w, refusedOtherSite, "/")
			return
		}
		browser, err := s.browserOf(r)
		if errors.Is(err, refusedNoToken) {
			showSignin(w, "")
			return
		}
		if isSignedOut(err) {
			s.setCookie(w, browserCookie, "", -1)
			showSignin(w, "This browser is not signed in any more.")
			return
		}
		if err != nil {
			showRefusal(w, err, "")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			showRefusal(w, refusedRequest, "/")
			return
		}
		s.setBrowserCookie(w, s.browserSecret(r)) // so that its 30 days begin again
		handle(w, r, browser)
	}
}

// done sends the browser on after a change, or says why it did not work.
func done(w http.ResponseWriter, r *http.Request, err error, next, back string) {
	if err != nil {
		showRefusal(w, err, back)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// machineView is a machine as the pages show it.
type machineView struct {
	Machine
	Standing string
	Moves    bool // something goes on, so the page loads again
	// Sleeps says that the server can put the machine to sleep. After is the time that holds for it.
	Sleeps bool
	After  sleepTime

	NeedTexts                             []string
	CanStart, CanRetry, CanStop, CanRenew bool
	Unlisted                              bool   // deleting it only takes it from the list
	Retries                               bool   // the person has just had the runner try its update again
	Identity, Owner                       string // the `sub` and the `owner` of its tokens, or empty if the server signs none
	Web                                   string // the address of a web server on its port 5173, as an example, or empty if there are no web addresses
}

func (s *server) view(ctx context.Context, m Machine, all sleepTime) machineView {
	v := machineView{Machine: m, Sleeps: s.backend.has(m), After: all}
	if m.SleepAfter != nil {
		v.After = *m.SleepAfter
	}
	v.NeedTexts = needTexts(m.Needs)
	gone, deleted, fresh := m.is(stateGone), m.Deletion.runs(), m.is(stateCreating, stateJoining)
	v.Unlisted = m.Backend == nil || gone
	v.CanRenew = !gone && !deleted && !fresh
	starts := false
	if v.Sleeps {
		wanted := *m.Wanted == stateRunning
		starts = !m.Connected && wanted && s.backend.starts(ctx, m.ID)
		if !gone && !deleted {
			v.CanStart, v.CanRetry, v.CanStop = !wanted, wanted && m.Error != nil, wanted && !fresh
		}
		v.Moves = !gone && (fresh || *m.Wanted != *m.State || starts)
	}
	updates := m.Update != nil && m.Update.Error == ""
	v.Moves = v.Moves || !m.Deletion.waits() || updates || m.UnusedToken
	v.Standing = standing(m, starts, updates)
	return v
}

// standing says in a few words how a machine is.
func standing(m Machine, starts, updates bool) string {
	switch {
	case m.Deletion.runs():
		return "Is being deleted"
	case m.Deletion != nil && m.Deletion.By != nil:
		return "An agent asks you to delete it"
	case m.Deletion != nil:
		return "Would be deleted, but waits for your answer"
	case updates:
		return "Updates its runner to version " + m.Update.Version
	case m.is(stateCreating):
		return "Is being created"
	case m.is(stateJoining):
		return "Is created, and has yet to join"
	case m.is(stateGone):
		return "Does not exist any more"
	case m.is(stateStopped) && *m.Wanted == stateStopped:
		return "Stopped"
	case m.is(stateRunning) && *m.Wanted == stateStopped:
		return "Stops"
	case m.is(stateStopped) || starts:
		return "Starts"
	case m.is(stateRunning) && m.Connected:
		return "Running"
	case m.is(stateRunning):
		return "Running, but not connected"
	case m.Connected:
		return "Connected"
	}
	return "Not connected"
}

// needTexts says what the machine is needed for. Several sessions can have the same need, which is then one line.
func needTexts(needs []need) (texts []string) {
	times := map[string]int{}
	for _, n := range needs {
		text := n.words()
		if times[text]++; times[text] == 1 {
			texts = append(texts, text)
		}
	}
	for i, text := range texts {
		if times[text] > 1 {
			texts[i] = fmt.Sprintf("%s ×%d", text, times[text])
		}
	}
	return texts
}

// words says what a need is. A newer runner can have kinds that are not here.
func (n need) words() string {
	words := map[string]string{
		"agent": "An agent works", "subagent": "Subagents work", "process": "Processes run in the background", "script": "A script runs", "plugin": "A plugin works",
		"operation": "The runner works on a request", "use": "You use a session in an app", "web": "You use a page at a web address", "ssh": "Somebody is logged in over SSH", "terminal": "You use a terminal",
		"report": "A report is on its way", "update": "The runner updates itself", "unknown": "The runner cannot find out whether something needs it",
	}[n.Kind]
	if words == "" {
		words = n.Kind
	}
	if n.Text != "" && n.Kind != "report" { // a report's text is the ID of a machine
		words += " (" + n.Text + ")"
	}
	return words
}

func (s *server) homePage(w http.ResponseWriter, r *http.Request, app App) {
	machines, err := s.machinesOf(r.Context(), app)
	var apps []App
	if err == nil {
		apps, err = s.store.apps(r.Context(), app.owner)
	}
	var after sleepTime
	if err == nil {
		after, err = s.store.sleepAfter(r.Context(), app.owner)
	}
	var host string
	if err == nil {
		host, err = s.pluginHostStanding(r.Context(), app.owner)
	}
	if err != nil {
		showRefusal(w, err, "")
		return
	}
	views := make([]machineView, len(machines))
	for i, m := range machines {
		views[i] = s.view(r.Context(), m, after)
	}
	if slices.ContainsFunc(views, func(v machineView) bool { return v.Moves }) {
		w.Header().Set("Refresh", refreshAfter)
	}
	show(w, http.StatusOK, "Machines", "", "home", map[string]any{
		"Machines": views, "Apps": apps, "Self": app.ID, "Sleeps": s.backend != nil, "SleepAfter": after, "PluginHost": host,
	})
}

// sleepForm is what the template "sleep" needs. Minutes is 0 for never, and -1 if a machine has no time of its own.
type sleepForm struct{ Minutes, Most int }

// sleepValue is what the same form sends, as the API takes it.
func sleepValue(r *http.Request) json.RawMessage {
	switch r.PostFormValue("sleep") {
	case "default":
		return json.RawMessage("null")
	case "never":
		return json.RawMessage(`"never"`)
	}
	minutes, _ := strconv.Atoi(r.PostFormValue("minutes")) // 0 if it is not a number, which the server refuses
	return json.RawMessage(strconv.Itoa(minutes))
}

func (s *server) settingsPage(w http.ResponseWriter, r *http.Request, app App) {
	after, err := s.store.sleepAfter(r.Context(), app.owner)
	if err != nil {
		showRefusal(w, err, "/")
		return
	}
	show(w, http.StatusOK, "When machines sleep", "/", "settings", sleepForm{int(after), maxSleepAfter})
}

func (s *server) changeSettingsOnPage(w http.ResponseWriter, r *http.Request, app App) {
	var after sleepTime
	err := after.UnmarshalJSON(sleepValue(r))
	if err == nil {
		err = s.setSleepAfter(r.Context(), app, after)
	}
	done(w, r, err, "/", "/settings")
}

func (s *server) appRemovalPage(w http.ResponseWriter, r *http.Request, app App) {
	apps, err := s.store.apps(r.Context(), app.owner)
	at := slices.IndexFunc(apps, func(a App) bool { return a.ID == r.PathValue("id") })
	if err == nil && at < 0 {
		err = refusedNoApp
	}
	if err != nil {
		showRefusal(w, err, "/")
		return
	}
	title := "Remove an app"
	if apps[at].ID == app.ID {
		title = "Sign out"
	}
	show(w, http.StatusOK, title, "/", "app", map[string]any{"App": apps[at], "Self": apps[at].ID == app.ID})
}

func (s *server) removeAppOnPage(w http.ResponseWriter, r *http.Request, app App) {
	id := r.PathValue("id")
	err := s.removeAppByID(r.Context(), app, id)
	if err == nil && id == app.ID {
		w.Header().Del("Set-Cookie") // the one that inBrowser has renewed
		s.setCookie(w, browserCookie, "", -1)
	}
	done(w, r, err, "/", "/")
}

func (s *server) newMachinePage(w http.ResponseWriter, r *http.Request, app App) {
	var size *Size
	if s.backend != nil {
		filled := Size{}.filled()
		size = &filled
	}
	show(w, http.StatusOK, "Add a machine", "/", "new", map[string]any{"Size": size})
}

func (s *server) createMachineOnPage(w http.ResponseWriter, r *http.Request, app App) {
	const back = "/machines/new"
	// number returns 0 for what is not a size. The server would fill that in, which is not what the person sees in the form.
	number := func(field string, most int64) int32 {
		n, err := strconv.ParseInt(r.PostFormValue(field), 10, 32)
		if err != nil || n < 1 || n > most {
			return 0
		}
		return int32(n)
	}
	cpus, memory, disk := number("cpus", math.MaxInt32), number("memory", math.MaxInt32/1024), number("disk", math.MaxInt32)
	if cpus == 0 || memory == 0 || disk == 0 {
		showRefusal(w, refusedSize, back)
		return
	}
	m, err := s.createMachine(r.Context(), app.owner, app.ID, "", r.PostFormValue("name"), Size{cpus, memory * 1024, disk})
	done(w, r, err, "/machines/"+m.ID, back)
}

func (s *server) addMachineOnPage(w http.ResponseWriter, r *http.Request, app App) {
	m, token, err := s.addJoining(r.Context(), app, r.PostFormValue("name"))
	s.showCommand(w, m, token, err, "/machines/new")
}

// showCommand shows a token the only time that anybody sees it.
func (s *server) showCommand(w http.ResponseWriter, m Machine, token string, err error, back string) {
	if err != nil {
		showRefusal(w, err, back)
		return
	}
	show(w, http.StatusOK, "Command for the machine", "/", "command", map[string]any{"ID": m.ID, "Name": m.Name, "Command": s.runnerInstallCommand(token)})
}

// onMachine returns the machine that a page is about. If there is none, it shows that, and ok is false.
func (s *server) onMachine(w http.ResponseWriter, r *http.Request, app App) (v machineView, ok bool) {
	m, err := s.store.machine(r.Context(), app.owner, r.PathValue("id"))
	var after sleepTime
	if err == nil {
		after, err = s.store.sleepAfter(r.Context(), app.owner)
	}
	if errors.Is(err, refusedNoMachine) {
		show(w, http.StatusNotFound, "No such machine", "/", "no-machine", nil)
		return v, false
	}
	if err != nil {
		showRefusal(w, err, "/")
		return v, false
	}
	s.describe(&m)
	return s.view(r.Context(), m, after), true
}

func pathOf(id string) string { return "/machines/" + id }

func (s *server) machinePage(w http.ResponseWriter, r *http.Request, app App) {
	m, ok := s.onMachine(w, r, app)
	if !ok {
		return
	}
	if m.Moves {
		w.Header().Set("Refresh", refreshAfter)
	} else if r.URL.Query().Has("retries") {
		// The runner may not have answered yet, so the server still has the last error.
		m.Retries = true
		w.Header().Set("Refresh", refreshAfter+"; url="+pathOf(m.ID))
	}
	if s.Web != nil && m.short != "" {
		m.Web = s.origin(webAddress{5173, m.short})
	}
	if s.Identity != nil {
		m.Identity, m.Owner = identityOfMachine(m.ID), m.owner
	}
	show(w, http.StatusOK, m.Name, "/", "machine", m)
}

func (s *server) wantOnPage(state string) func(http.ResponseWriter, *http.Request, App) {
	return func(w http.ResponseWriter, r *http.Request, app App) {
		back := pathOf(r.PathValue("id"))
		_, err := s.order(r.Context(), app.owner, app.ID, r.PathValue("id"), state)
		done(w, r, err, back, back)
	}
}

func (s *server) updateMachineOnPage(w http.ResponseWriter, r *http.Request, app App) {
	back := pathOf(r.PathValue("id"))
	done(w, r, s.updateAgain(r.Context(), app, r.PathValue("id")), back+"?retries", back)
}

func (s *server) machineSettingsPage(w http.ResponseWriter, r *http.Request, app App) {
	m, ok := s.onMachine(w, r, app)
	if !ok {
		return
	}
	form := sleepForm{-1, maxSleepAfter}
	if m.SleepAfter != nil {
		form.Minutes = int(*m.SleepAfter)
	}
	show(w, http.StatusOK, "Settings of "+m.Name, pathOf(m.ID), "machine-settings", struct {
		machineView
		sleepForm
	}{m, form})
}

// changeMachineOnPage takes one of the forms of that page. Each has only its own fields.
func (s *server) changeMachineOnPage(w http.ResponseWriter, r *http.Request, app App) {
	var q machineChange
	if r.PostForm.Has("name") {
		q.Name = new(r.PostFormValue("name"))
	}
	if r.PostForm.Has("others") {
		q.ReachesOthers = new(r.PostFormValue("others") == "true")
	}
	if r.PostForm.Has("sleep") {
		q.SleepAfter = sleepValue(r)
	}
	path := pathOf(r.PathValue("id"))
	_, err := s.applyMachineChange(r.Context(), app, r.PathValue("id"), q)
	done(w, r, err, path, path+"/settings")
}

func (s *server) commandPage(w http.ResponseWriter, r *http.Request, app App) {
	if m, ok := s.onMachine(w, r, app); ok {
		show(w, http.StatusOK, "New command", pathOf(m.ID), "renew", m)
	}
}

func (s *server) renewTokenOnPage(w http.ResponseWriter, r *http.Request, app App) {
	m, token, err := s.renewMachineToken(r.Context(), app, r.PathValue("id"))
	s.showCommand(w, m, token, err, pathOf(r.PathValue("id")))
}

func (s *server) removalPage(w http.ResponseWriter, r *http.Request, app App) {
	m, ok := s.onMachine(w, r, app)
	if ok && !m.Unlisted {
		http.Redirect(w, r, pathOf(m.ID)+"/deletion", http.StatusSeeOther)
	} else if ok {
		show(w, http.StatusOK, "Remove "+m.Name, pathOf(m.ID), "removal", m)
	}
}

func (s *server) removeMachineOnPage(w http.ResponseWriter, r *http.Request, app App) {
	done(w, r, s.unlist(r.Context(), app, r.PathValue("id")), "/", pathOf(r.PathValue("id")))
}

// deletionPage shows how far the deletion of a machine is and what it waits for, or else the form that begins one.
func (s *server) deletionPage(w http.ResponseWriter, r *http.Request, app App) {
	m, ok := s.onMachine(w, r, app)
	if !ok {
		return
	}
	name := "deletion"
	switch {
	case m.Unlisted:
		http.Redirect(w, r, pathOf(m.ID)+"/remove", http.StatusSeeOther)
		return
	case !m.Deletion.waits():
		name = "deletion-runs"
		w.Header().Set("Refresh", refreshAfter)
	case m.Deletion != nil:
		name = "deletion-asks"
	}
	show(w, http.StatusOK, "Delete "+m.Name, pathOf(m.ID), name, m)
}

// deleteMachineOnPage begins a deletion, or confirms the loss that the page has shown. For that, the form has the ID of the deletion.
// Both need the machine's name, since a deletion that would lose nothing does not ask again.
func (s *server) deleteMachineOnPage(w http.ResponseWriter, r *http.Request, app App) {
	id := r.PathValue("id")
	path := pathOf(id) + "/deletion"
	m, err := s.store.machine(r.Context(), app.owner, id)
	// A browser shows several spaces as one.
	if err == nil && !slices.Equal(strings.Fields(r.PostFormValue("name")), strings.Fields(m.Name)) {
		err = refusedOtherName
	}
	if err == nil {
		m, err = s.requestDeletion(r.Context(), app, id, r.PostFormValue("confirm"))
	}
	if err == nil && m.Deletion == nil {
		path = "/"
	}
	done(w, r, err, path, path)
}

func (s *server) cancelDeletionOnPage(w http.ResponseWriter, r *http.Request, app App) {
	path := pathOf(r.PathValue("id"))
	_, err := s.giveUpDeletion(r.Context(), app, r.PathValue("id"))
	done(w, r, err, path, path)
}
