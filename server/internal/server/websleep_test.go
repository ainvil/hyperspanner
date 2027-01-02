package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// In these tests, a minute without use takes a second (helpers_test.go).

// A browser sends these headers with the requests of a page's script, and with a form.
var (
	byScript = []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "cors", "Sec-Fetch-Dest", "empty"}
	byForm   = []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}
)

// sends sends a request to the web server from a page at the same address.
func (s *testServer) sends(b *http.Client, method, address string, headers []string) reply {
	s.t.Helper()
	return do(s.t, b, request(s.t, method, address+"/", nil, append([]string{"Origin", address}, headers...)...))
}

// waits does what the script of a page that waits does, until the web server answers.
func (s *testServer) waits(b *http.Client, address string) {
	s.t.Helper()
	eventually(s.t, 20*time.Second, "the web server answers", func() bool {
		res := s.sends(b, "GET", address, byScript)
		if res.Header.Get(answerFrom) == "machine" {
			return true
		}
		equal(s.t, res.Header.Get(answerFrom), "server")
		equal(s.t, res.StatusCode, http.StatusServiceUnavailable)
		equal(s.t, res.body, "The machine is waking up\n“box” is starting.\n")
		return false
	})
}

func TestSleepWithAWebAddress(t *testing.T) {
	s, app, f := newBackendServer(t)
	s.openWeb()
	m := app.newSleeper(f, "box")
	port := serve(t, "127.0.0.1:0", echo)
	address := s.web("box", port)
	b := s.webBrowser()
	opens := func() reply { return do(t, b, request(t, "GET", address+"/", nil, clicked...)) }
	res, _ := s.visit(b, "ada", address+"/")
	equal(t, res.echoed(t).Method, "GET")
	m.needed() // nothing has to keep a machine awake that never sleeps

	// Each kind of use keeps the machine awake for the set time.
	app.sleepsAfter(m.id, "3")
	for _, use := range []func() reply{
		func() reply { return s.sends(b, "POST", address, byScript) },
		func() reply { return s.sends(b, "POST", address, byForm) },
		opens,
		func() reply { return do(t, b, request(t, "GET", address+"/", nil, "Accept", "text/html,*/*")) }, // an old browser
		func() reply { return s.sends(b, "DELETE", address, byScript) },
	} {
		use().echoed(t)
		time.Sleep(2 * time.Second)
		m.needed("web")
		equal(t, app.machine(m.id).Needs[0], need{Kind: "web", Text: fmt.Sprintf("%d--box", port)})
		equal(t, m.stops(), 0)
	}
	s.openPages("ada").open(pathOf(m.id), fmt.Sprintf("You use a page at a web address (%d--box)", port))

	// A tab that asks for news does not.
	dial := func() (*websocket.Conn, *http.Response, error) {
		return s.webSocket(b, strings.Replace(address, "http", "ws", 1), address)
	}
	socket, _, err := dial()
	check(t, err)
	defer socket.CloseNow()
	eventually(t, 10*time.Second, "the machine goes to sleep", func() bool {
		for _, method := range []string{"GET", "HEAD", "OPTIONS"} {
			s.sends(b, method, address, byScript)
		}
		socket.Write(context.Background(), websocket.MessageText, []byte("news?")) // fails once the machine is off
		return *app.machine(m.id).Wanted == stateStopped
	})
	app.reaches(m.id, stateStopped)

	// It does not wake the machine either, and neither does a change by a script.
	for _, method := range []string{"GET", "HEAD", "OPTIONS", "POST"} {
		res := s.sends(b, method, address, byScript)
		equal(t, res.StatusCode, http.StatusServiceUnavailable)
		if method != "HEAD" {
			equal(t, res.body, "The machine is asleep\nLoad the page again to wake “box”.\n")
		}
	}
	_, answer, err := dial()
	equal(t, err != nil && answer != nil && answer.StatusCode == http.StatusServiceUnavailable, true)
	time.Sleep(time.Second)
	starts := func() int { return f.count("calls", "start "+m.id) }
	equal(t, starts(), 0)
	equal(t, *app.machine(m.id).Wanted, stateStopped)

	// Opening the page does, and then the page waits.
	app.sleepsAfter(m.id, `"never"`)
	res = opens()
	equal(t, res.StatusCode, http.StatusServiceUnavailable)
	equal(t, res.looksAgain() && strings.Contains(res.body, "The machine is waking up") && strings.Contains(res.body, "“box” is starting."), true)
	s.waits(b, address)
	equal(t, starts(), 1)
	opens().echoed(t)

	// Sending a form does too, but the page cannot send it again by itself.
	m.sleeps()
	res = s.sends(b, "POST", address, byForm)
	equal(t, res.StatusCode, http.StatusServiceUnavailable)
	equal(t, !res.looksAgain() && strings.Contains(res.body, "<h1>The machine is waking up</h1>") && strings.Contains(res.body, "send it again"), true)
	s.waits(b, address)
	equal(t, starts(), 2)
}

// The page that waits looks again without waking the machine, and still learns why it does not start.
func TestWebAddressOfAMachineThatDoesNotStart(t *testing.T) {
	s, app, f := newBackendServer(t)
	s.openWeb()
	r := app.created(f, "box").connect()
	address := s.web("box", 5173)
	b := s.webBrowser()
	app.must(r.id, "stop")
	app.reaches(r.id, stateStopped)
	r.conn.End(nil)
	f.write("fault", "start begun fail always")
	res, _ := s.visit(b, "ada", address+"/")
	equal(t, res.looksAgain() && strings.Contains(res.body, "The machine is waking up"), true)
	says := func(text string) {
		t.Helper()
		eventually(t, 20*time.Second, "the page says "+text, func() bool {
			return strings.Contains(s.sends(b, "GET", address, byScript).body, text)
		})
	}
	says("The machine could not be started: ")
	res = do(t, b, request(t, "GET", address+"/", nil, clicked...))
	equal(t, res.looksAgain() && strings.Contains(res.body, "it failed at begun"), true)

	// It starts, but its runner does not come.
	f.remove("fault")
	says("“box” is starting.")
	says("The machine is not connected to the server.")

	// No page can wake one that somebody has deleted.
	app.must(r.id, "stop")
	app.reaches(r.id, stateStopped)
	f.remove(r.id + ".json")
	app.reaches(r.id, stateGone)
	res = do(t, b, request(t, "GET", address+"/", nil, clicked...))
	equal(t, res.StatusCode, http.StatusConflict)
	equal(t, !res.looksAgain() && strings.Contains(res.body, "does not exist any more"), true)
}

// The person uses a page just as the machine is about to sleep, or as an agent wants to stop it.
func TestUseOfAPageBeforeAStop(t *testing.T) {
	s, app, f := newBackendServer(t)
	s.openWeb()
	r := app.created(f, "box")
	r.v = servesPorts
	r.connect()
	address := s.web("box", 5173)
	b := s.webBrowser()
	hears := func(what string) connectRecord {
		t.Helper()
		return within(t, 10*time.Second, "the runner hears "+what, func() connectRecord {
			for q := range r.apps {
				if q.T == what {
					return q
				}
			}
			return connectRecord{}
		})
	}
	// uses has the runner answer that nothing listens on the port.
	uses := func(send func() reply) {
		t.Helper()
		answers := make(chan reply, 1)
		go func() { answers <- send() }()
		check(t, r.conn.WriteRecord(map[string]any{"t": "connect", "id": hears("connect").ID}))
		equal(t, within(t, 10*time.Second, "the server answers", func() reply { return <-answers }).StatusCode, http.StatusBadGateway)
	}
	uses(func() reply { res, _ := s.visit(b, "ada", address+"/"); return res })

	check(t, r.conn.WriteRecord(map[string]any{"t": "needs", "needs": []need{}}))
	app.sleepsAfter(r.id, "1")
	q := hears("sleep")
	uses(func() reply { return s.sends(b, "POST", address, byScript) })
	app.sleepsAfter(r.id, "30")
	check(t, r.conn.WriteRecord(map[string]any{"t": "sleep", "id": q.ID, "needs": []need{}}))
	hears("wake")
	equal(t, *app.machine(r.id).Wanted, stateRunning)

	eventually(t, 5*time.Second, "the page needs the machine", func() bool { return len(app.machine(r.id).Needs) == 1 })
	agent := app.asker()
	res := testApp{s: s, token: agent.key}.call("POST", "/api/runner/machines/"+r.id+"/stop", `{"by":{"session":"me","title":"Tidy up"}}`)
	equal(t, res.refusedWith(), "needed")
	if !strings.Contains(res.body, "The person uses a page at the web address 5173--box") {
		t.Error(res.body)
	}
}
