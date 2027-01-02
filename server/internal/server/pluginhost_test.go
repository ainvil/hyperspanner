package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/programtest"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// realPluginHost is the runner's program as a plugin host, with the real Node.
// It runs in a scope with a limit of its own, since some of its programs fill their memory.
type realPluginHost struct {
	t     *testing.T
	state string
	env   []string
	log   *safeBuffer
	proc  *exec.Cmd
}

// pluginHostToken gets a token on the server's page.
func (s *testServer) pluginHostToken(sub string) string {
	s.t.Helper()
	page := s.openPages(sub).press("/plugin-host")
	equal(s.t, page.StatusCode, http.StatusOK)
	token := regexp.MustCompile(`<pre class="command">([\w-]+)</pre>`).FindStringSubmatch(page.body)
	if token == nil {
		s.t.Fatalf("the page has no token:\n%s", page.body)
	}
	return token[1]
}

// newPluginHost gives the plugin host these variables too, as in NAME=value.
func newPluginHost(s *testServer, token string, env ...string) *realPluginHost {
	s.t.Helper()
	h := &realPluginHost{t: s.t, state: s.t.TempDir(), log: &safeBuffer{}}
	h.env = append(os.Environ(), "XDG_RUNTIME_DIR="+fmt.Sprintf("/run/user/%d", os.Getuid()),
		"HYPERSPANNER_PUBLIC_URL="+s.url, "HYPERSPANNER_PLUGIN_HOST_TOKEN="+token)
	h.env = append(h.env, env...)
	s.t.Cleanup(func() {
		h.stop()
		if s.t.Failed() {
			s.t.Logf("the plugin host's log:\n%s", h.log)
		}
	})
	h.start()
	return h
}

func (h *realPluginHost) start() {
	h.t.Helper()
	h.proc = programtest.Bind(exec.Command("systemd-run", "--user", "--scope", "--collect", "--quiet", "--property=MemoryMax=1G", "--property=MemorySwapMax=0", "--",
		runnerProgram, "plugins", "--state-dir", h.state))
	h.proc.Env, h.proc.Stderr = h.env, h.log
	check(h.t, h.proc.Start())
}

func (h *realPluginHost) stop() {
	if h.proc != nil {
		h.proc.Process.Signal(syscall.SIGTERM)
		h.proc.Wait()
		h.proc = nil
	}
}

// signs is a service on the network, which the programs call with a text.
type signs struct {
	*httptest.Server
	mu   sync.Mutex
	seen []sign
}

type sign struct {
	text string
	at   time.Time
}

func newSigns(t *testing.T) *signs {
	s := &signs{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seen = append(s.seen, sign{r.URL.Query().Get("text"), time.Now()})
	}))
	t.Cleanup(s.Close)
	return s
}

// env is the variable with the address of the service.
func (s *signs) env() string { return "SIGNS=" + s.URL }

// of returns the times of the calls with this text since a time.
func (s *signs) of(text string, since time.Time) (times []time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, one := range s.seen {
		if one.text == text && one.at.After(since) {
			times = append(times, one.at)
		}
	}
	return times
}

// goesOn checks that a program calls now, and that another one does not.
func (s *signs) goesOn(t *testing.T, text string, ended ...string) {
	t.Helper()
	since := time.Now()
	eventually(t, 10*time.Second, text+" runs", func() bool { return len(s.of(text, since)) > 0 })
	since = time.Now()
	time.Sleep(300 * time.Millisecond)
	for _, other := range ended {
		if len(s.of(other, since)) > 0 {
			t.Fatalf("%s still runs", other)
		}
	}
}

// signsAs is the code of a server part that calls the service ten times a second.
func signsAs(text string) string {
	return fmt.Sprintf(`import type { Program } from "hyperspanner/program";
const say = () => fetch(process.env.SIGNS + "?text=" + %q);
export default (() => { say(); setInterval(say, 100); }) satisfies Program;`, text)
}

// withServer is a plugin that has only a server part.
func withServer(name, code string) map[string]string {
	return map[string]string{"plugin.json": fmt.Sprintf(`{"name": %q, "api": 2, "server": "server.ts"}`, name), "server.ts": code}
}

func (r *testRunner) saves(p Plugin, files map[string]string) {
	r.s.t.Helper()
	if res := r.sendsSource(p.ID, *p.Folder, files); res.StatusCode != http.StatusNoContent {
		r.s.t.Fatalf("the server does not take the source: %s", res.body)
	}
}

// allowServer says yes to the server part of a plugin with this link, or without one if it has none.
func (a testApp) allowServer(p Plugin) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]*string{"machine": p.Machine, "folder": p.Folder})
	return a.call("POST", "/api/plugins/"+p.ID+"/server", string(body))
}

// installs links a folder with these files, and says yes to the server part.
func (a testApp) installs(box *testRunner, folder string, files map[string]string) Plugin {
	a.s.t.Helper()
	p := a.link(box.id, folder)
	box.saves(p, files)
	equal(a.s.t, a.allowServer(p).StatusCode, http.StatusNoContent)
	return p
}

// serverPart waits until the app's list has the server part in this state.
func serverPart(t *testing.T, list func() []Plugin, id, state string) (part ServerPart) {
	t.Helper()
	var last string
	defer func() {
		if t.Failed() {
			t.Logf("the last state was %q", last)
		}
	}()
	eventually(t, 15*time.Second, "the server part is "+state, func() bool {
		for _, p := range list() {
			if p.ID != id {
				continue
			}
			last = ""
			if p.Server != nil {
				part, last = *p.Server, p.Server.State
			}
		}
		return last == state
	})
	return part
}

func TestServerPart(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list, seen := app.followPlugins(), newSigns(t)

	// The yes to the link does not count for a part that the folder gains later.
	both := sourceOf("Hello", "app")
	plugin := app.link(box.id, "/hello")
	box.saves(plugin, both)
	eventually(t, time.Second, "the app part is there", func() bool { return len(list()) == 1 && list()[0].Hash != nil && list()[0].Server == nil })
	hash := *list()[0].Hash
	both["plugin.json"] = `{"name": "Hello", "api": 2, "app": "index.ts", "server": "server.ts"}`
	both["server.ts"] = signsAs("one")
	box.saves(plugin, both)
	serverPart(t, list, plugin.ID, partAsks)
	equal(t, *list()[0].Hash, hash)
	equal(t, app.call("GET", "/api/plugins/"+plugin.ID+"/server/log").refusedWith(), "no_plugin_host")

	s.openPages("ada").open("/plugin-host", "None has joined yet")
	token := s.pluginHostToken("ada")
	host := newPluginHost(s, token, seen.env())
	eventually(t, 5*time.Second, "the plugin host is there", func() bool { return strings.Contains(host.log.String(), "connected to the server") })
	s.openPages("ada").open("/", "Connected. It runs the parts")
	time.Sleep(time.Second)
	equal(t, len(seen.of("one", time.Time{})), 0)
	serverPart(t, list, plugin.ID, partAsks)

	// Only the yes of the same person to this same link counts.
	equal(t, s.signIn("alan", "Mac").allowServer(plugin).refusedWith(), "no_plugin")
	equal(t, app.allowServer(Plugin{ID: plugin.ID}).refusedWith(), "plugin_changed")
	elsewhere, other := plugin, "/other"
	elsewhere.Folder = &other
	equal(t, app.allowServer(elsewhere).refusedWith(), "plugin_changed")
	equal(t, app.allowServer(plugin).StatusCode, http.StatusNoContent)
	serverPart(t, list, plugin.ID, wire.ProgramRuns)
	seen.goesOn(t, "one")

	// A new version replaces the old one, and a change to the app part alone does not.
	both["index.ts"] = "export default 2"
	box.saves(plugin, both)
	eventually(t, time.Second, "the app part has changed", func() bool { return *list()[0].Hash != hash })
	equal(t, strings.Count(host.log.String(), " runs\n"), 1)
	both["server.ts"] = signsAs("two")
	box.saves(plugin, both)
	seen.goesOn(t, "two", "one")
	serverPart(t, list, plugin.ID, wire.ProgramRuns)

	// It goes on without its machine, and after a restart of the server or the plugin host, whose token is used up.
	box.conn.Close()
	s.stop()
	seen.goesOn(t, "two")
	s.start()
	list = app.followPlugins()
	serverPart(t, list, plugin.ID, wire.ProgramRuns)
	equal(t, strings.Count(host.log.String(), " runs\n"), 2)
	host.stop()
	serverPart(t, list, plugin.ID, partNotConnected)
	seen.goesOnNot(t, "two")
	host.start()
	serverPart(t, list, plugin.ID, wire.ProgramRuns)
	seen.goesOn(t, "two")

	// It ends with the part, and with the plugin.
	box.connect()
	box.saves(plugin, sourceOf("Hello", "app"))
	eventually(t, 5*time.Second, "there is no server part", func() bool { return list()[0].Server == nil })
	eventually(t, 10*time.Second, "the program ends", func() bool { return len(seen.of("two", time.Now().Add(-500*time.Millisecond))) == 0 })
	box.saves(plugin, withServer("Hello", signsAs("three")))
	seen.goesOn(t, "three")
	eventually(t, time.Second, "there is no app part", func() bool { return list()[0].Hash == nil && list()[0].Changed != nil })
	equal(t, app.call("DELETE", "/api/plugins/"+plugin.ID).StatusCode, http.StatusNoContent)
	eventually(t, 10*time.Second, "the program ends", func() bool { return len(seen.of("three", time.Now().Add(-500*time.Millisecond))) == 0 })
	eventually(t, time.Second, "its folder is gone", func() bool {
		left, _ := filepath.Glob(filepath.Join(host.state, "programs", "*"))
		return len(left) == 0
	})

	// The yes to a commit counts for the server parts in it. A linked folder still needs its own, and ends with its machine.
	g := app.addMachine("second").join().git().clone()
	commit := g.commit(inRepo("hello", withServer("Hello", signsAs("main"))))
	g.run("push", "origin", "HEAD:change")
	equal(t, app.says("change", commit).StatusCode, http.StatusOK)
	seen.goesOn(t, "main")
	plugin = app.link(box.id, "/hello")
	seen.goesOn(t, "main")
	box.saves(plugin, withServer("Hello", signsAs("folder")))
	serverPart(t, list, plugin.ID, partAsks)
	eventually(t, 10*time.Second, "the program ends", func() bool { return len(seen.of("main", time.Now().Add(-500*time.Millisecond))) == 0 })
	equal(t, app.allowServer(plugin).StatusCode, http.StatusNoContent)
	seen.goesOn(t, "folder", "main")
	equal(t, app.call("DELETE", "/api/machines/"+box.id).StatusCode, http.StatusNoContent)
	seen.goesOn(t, "main")
	eventually(t, 10*time.Second, "the program of the folder ends", func() bool { return len(seen.of("folder", time.Now().Add(-500*time.Millisecond))) == 0 })
	equal(t, app.call("DELETE", "/api/plugins/"+plugin.ID).StatusCode, http.StatusNoContent)
	eventually(t, 10*time.Second, "the program ends", func() bool { return len(seen.of("main", time.Now().Add(-500*time.Millisecond))) == 0 })
	if text := s.log.String() + host.log.String(); strings.Contains(text, token) {
		t.Error("a log has the token")
	}
}

// goesOnNot checks that a program does not call any more.
func (s *signs) goesOnNot(t *testing.T, text string) {
	t.Helper()
	since := time.Now()
	time.Sleep(500 * time.Millisecond)
	equal(t, len(s.of(text, since)), 0)
}

// serverLog returns what the server part has printed.
func (a testApp) serverLog(p Plugin) string {
	a.s.t.Helper()
	res := a.call("GET", "/api/plugins/"+p.ID+"/server/log")
	equal(a.s.t, res.StatusCode, http.StatusOK)
	var q struct{ Log string }
	check(a.s.t, json.Unmarshal([]byte(res.body), &q))
	return q.Log
}

func TestServerPartThatCrashes(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list, seen := app.followPlugins(), newSigns(t)
	newPluginHost(s, s.pluginHostToken("ada"), seen.env(), "OWN=the person's own")

	crashes := app.installs(box, "/crashes", withServer("Crashes", `export default async () => {
		console.log("has", process.env.OWN, process.env.HYPERSPANNER_PLUGIN_HOST_TOKEN);
		await fetch(process.env.SIGNS + "?text=start");
		throw new Error("this went wrong");
	}`))
	part := serverPart(t, list, crashes.ID, wire.ProgramFailed)
	if !strings.Contains(part.Error, "Error: this went wrong") || !strings.Contains(part.Error, "plugin.mjs") {
		t.Errorf("the error is %q", part.Error)
	}
	eventually(t, 20*time.Second, "it has started four times", func() bool { return len(seen.of("start", time.Time{})) >= 4 })
	starts := seen.of("start", time.Time{})
	for i, pause := range []time.Duration{1, 2, 4} {
		if got := starts[i+1].Sub(starts[i]); got < pause*time.Second || got > pause*time.Second+1500*time.Millisecond {
			t.Errorf("pause %d took %v", i+1, got)
		}
	}
	for _, want := range []string{"has the person's own undefined\n", "this went wrong", "It starts again in 2s."} {
		if !strings.Contains(app.serverLog(crashes), want) {
			t.Errorf("the log lacks %q:\n%s", want, app.serverLog(crashes))
		}
	}

	// Each other way to end has a text that says what happened.
	for what, c := range map[string]struct{ code, want string }{
		"exits":      {`export default () => process.exit(3)`, "exit status 3"},
		"ends":       {`export default () => process.exit()`, "It has ended by itself."},
		"no default": {`export const x = 1`, "has no function as its default export"},
		"its module": {`throw new Error("while it loads"); export default () => {}`, "while it loads"},
		"a promise":  {`export default () => { setTimeout(() => Promise.reject(new Error("later")), 50) }`, "later"},
		"long":       {`export default () => { throw new Error("\u0001".repeat(1e6)) }`, "Error: "},
	} {
		p := app.installs(box, "/"+strings.ReplaceAll(what, " ", "-"), withServer(what, c.code))
		if got := serverPart(t, list, p.ID, wire.ProgramFailed); !strings.Contains(got.Error, c.want) {
			t.Errorf("%s: %q", what, got.Error)
		}
	}

	// The corrected one starts at once, and not after the pause.
	box.saves(crashes, withServer("Crashes", signsAs("corrected")))
	eventually(t, 3*time.Second, "the corrected one runs", func() bool { return len(seen.of("corrected", time.Time{})) > 0 })

	// What it prints is no record, and the log keeps its end only.
	talks := app.installs(box, "/talks", withServer("Talks", `import { spawnSync } from "node:child_process";
export default () => {
	process.stdout.write('{"t":"error","error":"not a record"}\n');
	spawnSync("echo", ["from another program"], { stdio: "inherit" });
	for (let i = 0; i < 100_000; i++) console.log("line", i);
	console.log("the end");
	setInterval(() => {}, 1000);
}`))
	serverPart(t, list, talks.ID, wire.ProgramRuns)
	eventually(t, 5*time.Second, "the log is there", func() bool { return strings.HasSuffix(app.serverLog(talks), "line 99999\nthe end\n") })
	if text := app.serverLog(talks); len(text) > wire.MaxLogBytes || len(text) < wire.MaxLogBytes/2 || !strings.HasPrefix(text, "line ") {
		t.Errorf("the log has %d bytes, and begins with %.50q", len(text), text)
	}
	equal(t, app.serverLog(Plugin{ID: "none"}), "")
}

func TestServerPartsAreApart(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list, seen := app.followPlugins(), newSigns(t)
	host := newPluginHost(s, s.pluginHostToken("ada"), seen.env())
	good := app.installs(box, "/good", withServer("Good", signsAs("good")))
	seen.goesOn(t, "good")

	// This one hangs, and does not end when it is asked to.
	hangs := app.installs(box, "/hangs", withServer("Hangs", `import { writeFileSync } from "node:fs";
export default () => {
	process.on("SIGTERM", () => {});
	writeFileSync("hangs", String(process.pid));
	for (;;);
}`))
	// The other two take memory, one by itself and one with programs of which none has too much.
	fills := app.installs(box, "/fills", withServer("Fills", `const taken: Buffer[] = [];
export default () => { setInterval(() => taken.push(Buffer.alloc(2e7, 1)), 20) };`))
	family := app.installs(box, "/family", withServer("Family", `import { spawn } from "node:child_process";
export default () => {
	const child = 'fetch(process.env.SIGNS + "?text=child"); const b = Buffer.alloc(5e7, 1); setInterval(() => b.length, 1000)';
	for (let i = 0; i < 4; i++) setTimeout(() => spawn(process.execPath, ["-e", child], { stdio: "inherit" }), 200 * i);
}`))
	for _, p := range []Plugin{fills, family} {
		part := serverPart(t, list, p.ID, wire.ProgramFailed)
		equal(t, part.Error, "It used more than 256 MiB of memory, so the plugin host has ended it.")
	}
	serverPart(t, list, hangs.ID, wire.ProgramStarts)
	seen.goesOn(t, "good")
	serverPart(t, list, good.ID, wire.ProgramRuns)
	equal(t, strings.Count(host.log.String(), good.ID+" runs\n"), 1)
	app.call("DELETE", "/api/plugins/"+fills.ID)
	app.call("DELETE", "/api/plugins/"+family.ID)

	found, _ := filepath.Glob(filepath.Join(host.state, "programs", hangs.ID+"-*", "hangs"))
	equal(t, len(found), 1)
	b, err := os.ReadFile(found[0])
	check(t, err)
	pid, err := strconv.Atoi(string(b))
	check(t, err)
	check(t, syscall.Kill(pid, 0))
	box.saves(hangs, withServer("Hangs", signsAs("does not hang")))
	eventually(t, 10*time.Second, "the next version replaces the one that hangs", func() bool { return len(seen.of("does not hang", time.Time{})) > 0 })
	equal(t, syscall.Kill(pid, 0), error(syscall.ESRCH))

	// Nothing is left of a plugin host that has ended, or was ended.
	host.proc.Process.Kill()
	host.proc.Wait()
	host.proc = nil
	eventually(t, 5*time.Second, "the programs end with the plugin host", func() bool {
		return len(seen.of("good", time.Now().Add(-500*time.Millisecond))) == 0
	})
}

func TestTokenOfAPluginHost(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list, seen := app.followPlugins(), newSigns(t)
	p := app.installs(box, "/hello", withServer("Hello", signsAs("hello")))
	serverPart(t, list, p.ID, partNoHost)

	// The plugin host of another person does not get it.
	other := newPluginHost(s, s.pluginHostToken("alan"), seen.env())
	eventually(t, 5*time.Second, "the other plugin host is there", func() bool { return strings.Contains(other.log.String(), "connected to the server") })
	time.Sleep(500 * time.Millisecond)
	serverPart(t, list, p.ID, partNoHost)
	equal(t, len(seen.of("hello", time.Time{})), 0)

	// A token ends after an hour, and with the next one.
	late := s.pluginHostToken("ada")
	s.sql(`UPDATE plugin_hosts SET token_expires = now()`)
	waits := newPluginHost(s, late, seen.env())
	eventually(t, 5*time.Second, "it says what it needs", func() bool { return strings.Contains(waits.log.String(), "get one on the page "+s.url+"/plugin-host") })
	first := newPluginHost(s, s.pluginHostToken("ada"), seen.env())
	serverPart(t, list, p.ID, wire.ProgramRuns)

	// Another plugin host takes its place, so that the plugins do not run twice.
	second := newPluginHost(s, s.pluginHostToken("ada"), seen.env())
	eventually(t, 10*time.Second, "the second one runs the plugin", func() bool { return strings.Contains(second.log.String(), p.ID+" runs") })
	serverPart(t, list, p.ID, wire.ProgramRuns)
	first.stop()
	seen.goesOn(t, "hello")
	second.stop()
	seen.goesOnNot(t, "hello")
	if strings.Count(first.log.String(), " runs\n") != 1 {
		t.Error("the first one has started the plugin again")
	}
}

// TestYesToServerParts links, saves, answers, moves, and accepts and removes what main has, in random orders, and compares what the plugin host gets with a model.
func TestYesToServerParts(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	body, _ := json.Marshal(map[string]string{"token": s.pluginHostToken("ada")})
	req, err := http.NewRequest("POST", s.url+"/api/plugin-host/join", strings.NewReader(string(body)))
	check(t, err)
	res := do(t, http.DefaultClient, req)
	var host struct{ Key string }
	check(t, json.Unmarshal([]byte(res.body), &host))

	sources, hashOf := []map[string]string{sourceOf("Hello", "none")}, map[int]string{}
	for i := 1; i < 4; i++ {
		files := withServer("Hello", fmt.Sprintf("export default () => %d", i))
		sources = append(sources, files)
		source, err := bundle.Read([]byte(archiveOf(files)))
		check(t, err)
		built, err := source.Build()
		check(t, err)
		hashOf[i] = built.ServerHash
	}
	g := app.addMachine("second").join().git().clone()

	// built is a build that the server has: none if there is not one, or else the number of its source.
	const none = -1
	type built struct {
		part int
		yes  string // the person's yes to its server part
	}
	var folder string // the linked one
	linked, stays := built{none, ""}, built{none, ""}
	onMain := false // what stays comes from main, and not from a mod
	place := func() Plugin {
		if folder == "" {
			return Plugin{ID: "hello"}
		}
		return Plugin{ID: "hello", Machine: &box.id, Folder: &folder}
	}
	running := func() built {
		if folder != "" && linked.part != none {
			return linked
		}
		return stays
	}
	// asks says whether an answer with the plugin has a server part that waits for the yes.
	asks := func(p Plugin) bool { return p.Server != nil && p.Server.State == partAsks }
	folders := []string{"/a/hello", "/b/hello"}

	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for step := range 400 {
		what := ""
		var got *Plugin
		switch r.IntN(8) {
		case 0:
			to := folders[r.IntN(2)]
			what = "link " + to
			res := app.call("POST", "/api/plugins", placeOf(box.id, to))
			if folder != "" && folder != to {
				equal(t, res.refusedWith(), "linked")
				break
			}
			p := pluginIn(t, res)
			folder, got = to, &p
		case 1:
			what = "unlink"
			equal(t, app.call("DELETE", "/api/plugins/hello/link").StatusCode == http.StatusNoContent, folder != "")
			folder, linked = "", built{none, ""}
		case 2:
			to := folders[r.IntN(2)]
			what = "move to " + to
			res := app.call("PATCH", "/api/plugins/hello", placeOf(box.id, to))
			if folder == "" && stays.part == none {
				equal(t, res.refusedWith(), "no_plugin")
				break
			}
			p := pluginIn(t, res)
			folder, got = to, &p
			if linked.yes != "" {
				linked.yes = "build"
			}
		case 3:
			what = "a yes"
			asked := place()
			if r.IntN(4) == 0 {
				what = "a yes to another place"
				asked.Machine, asked.Folder = nil, nil
				if folder == "" {
					asked = Plugin{ID: "hello", Machine: &box.id, Folder: &folders[0]}
				}
			}
			worked := app.allowServer(asked).StatusCode == http.StatusNoContent
			if folder != "" {
				equal(t, worked, what == "a yes" && linked.part > 0)
				if worked {
					linked.yes = "link"
				}
			} else {
				equal(t, worked, what == "a yes" && stays.part > 0)
				if worked {
					stays.yes = "build"
				}
			}
		case 4:
			next := r.IntN(len(sources)+1) - 1
			what = fmt.Sprintf("main gets %d", next)
			if g.onServer()["main"] != "" {
				g.run("pull", "--quiet", "--ff-only", "origin", "main")
			}
			check(t, os.RemoveAll(filepath.Join(g.dir, "plugins")))
			files := map[string]string{"notes.md": fmt.Sprint(step)}
			if next != none {
				maps.Copy(files, inRepo("hello", sources[next]))
			}
			commit := g.commit(files)
			g.run("push", "--quiet", "origin", "HEAD:change")
			equal(t, app.says("change", commit).StatusCode, http.StatusOK)
			if next != none {
				stays, onMain = built{next, "build"}, true
			} else if onMain {
				stays, onMain = built{none, ""}, false
			}
		case 5:
			if r.IntN(3) > 0 {
				break
			}
			what = "remove"
			equal(t, app.call("DELETE", "/api/plugins/hello").StatusCode == http.StatusNoContent, folder != "" || stays.part != none)
			folder, linked, stays, onMain = "", built{none, ""}, built{none, ""}, false
			if r.IntN(2) == 0 {
				what = "only an old build is there"
				s.sql(`INSERT INTO plugins (owner, id, name, api, changed, server_hash, server_code) SELECT id, 'hello', 'Hello', 2, now(), $1, 'old' FROM people`, hashOf[1])
				stays = built{1, ""}
			}
		default:
			next := r.IntN(len(sources))
			what = fmt.Sprintf("save %d", next)
			if folder == "" {
				equal(t, box.sendsSource("hello", folders[0], sources[next]).refusedWith(), "no_plugin")
				break
			}
			box.saves(place(), sources[next])
			if next != linked.part && linked.yes == "build" {
				linked.yes = ""
			}
			linked.part = next
		}
		for _, b := range []*built{&linked, &stays} {
			if b.part <= 0 && b.yes == "build" {
				b.yes = ""
			}
		}
		runs := running()
		want := []wire.Part{}
		if runs.part > 0 && runs.yes != "" {
			want = append(want, wire.Part{ID: "hello", Hash: hashOf[runs.part]})
		}
		if got != nil && asks(*got) != (linked.part > 0 && linked.yes == "") {
			t.Fatalf("step %d, %s: the app gets %+v", step, what, got.Server)
		}
		req, err := http.NewRequest("GET", s.url+"/api/plugin-host/plugins", nil)
		check(t, err)
		req.Header.Set("Authorization", "Bearer "+host.Key)
		var list struct{ Plugins []wire.Part }
		check(t, json.Unmarshal([]byte(do(t, http.DefaultClient, req).body), &list))
		if !slices.Equal(list.Plugins, want) {
			t.Fatalf("step %d, %s: the plugin host gets %v, and not %v", step, what, list.Plugins, want)
		}
		path := req.URL.Path
		for i := 1; i < len(sources); i++ {
			req.URL.Path = path + "/hello/" + hashOf[i]
			equal(t, do(t, http.DefaultClient, req).StatusCode == http.StatusOK, len(want) > 0 && i == runs.part)
		}
	}
}

// inRepo puts the files of a plugin where the repo has them.
func inRepo(id string, files map[string]string) map[string]string {
	in := map[string]string{}
	for name, text := range files {
		in["plugins/"+id+"/"+name] = text
	}
	return in
}
