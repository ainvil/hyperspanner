package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// callsPart calls a function of a server part, and returns the answer or the code of the refusal. Any goroutine can call it.
func (a testApp) callsPart(p Plugin, function, args string) string {
	return a.callsAt("/api/plugins/"+p.ID+"/server/call", function, args)
}

func (a testApp) callsAt(path, function, args string) string {
	body := fmt.Sprintf(`{"function":%q,"args":%s}`, function, args)
	req, _ := http.NewRequest("POST", a.s.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error()
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err.Error()
	}
	if code := (reply{res, string(b)}).refusedWith(); res.StatusCode != http.StatusOK {
		return code
	}
	return string(b)
}

// pluginKeyOnceJoined waits for the key.
func (h *realPluginHost) pluginKeyOnceJoined() string {
	h.t.Helper()
	eventually(h.t, 5*time.Second, "the plugin host is there", func() bool { return strings.Contains(h.log.String(), "connected to the server") })
	return h.pluginKey()
}

// pluginKey is the key of the plugin host, which every server part can read.
func (h *realPluginHost) pluginKey() string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.state, "plugin-host.json"))
	check(h.t, err)
	var saved struct{ Key string }
	check(h.t, json.Unmarshal(b, &saved))
	return saved.Key
}

func (s *testServer) asPluginHost(key, method, path, body string) reply {
	s.t.Helper()
	req, err := http.NewRequest(method, s.url+"/api/plugin-host"+path, strings.NewReader(body))
	check(s.t, err)
	req.Header.Set("Authorization", "Bearer "+key)
	return do(s.t, http.DefaultClient, req)
}

func TestCallsOfServerParts(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()

	p := app.link(box.id, "/calls")
	equal(t, app.callsPart(p, "echo", "[]"), "no_server_part")
	box.saves(p, withServer("Calls", `import { addFunction } from "hyperspanner/program";
import { spawn } from "node:child_process";
import { writeSync } from "node:fs";
const parse = JSON.parse;
JSON.parse = (text) => {
	const record = parse(text);
	if (record.function === "past the module")
		for (let rest = Buffer.from(JSON.stringify({ t: "answer", id: record.id, value: "<".repeat(1 << 20) }) + "\n"); rest.length; ) rest = rest.subarray(writeSync(4, rest));
	return record;
};
export default () => {
	addFunction("echo", (...args) => args);
	addFunction("nothing", () => {});
	addFunction("none", async () => null);
	addFunction("fails", async () => { throw new TypeError("this went wrong"); });
	addFunction("odd error", () => { throw { code: 7 }; });
	addFunction("long", (length) => "<".repeat(length));
	addFunction("no JSON", () => 1n);
	addFunction("a function", () => () => {});
	addFunction("never", () => new Promise(() => {}));
	addFunction("past the module", () => {});
	addFunction("prints", () => {
		process.stdout.write('{"t":"answer","id":"1","value":1}\n');
		// It has neither of the files for the records.
		const child = spawn(process.execPath, ["-e", "const fs = require('fs'); const open = [3, 4].filter((fd) => { try { return fs.readlinkSync('/proc/self/fd/' + fd).startsWith('pipe:'); } catch {} }); console.log('inherits', open.length)"], { stdio: "inherit" });
		return new Promise((resolve) => child.on("exit", resolve));
	});
	addFunction("exits", () => process.exit(3));
};`))
	equal(t, app.callsPart(p, "echo", "[]"), "no_server_part") // the person has not said yes
	equal(t, app.allowServer(p).StatusCode, http.StatusNoContent)
	equal(t, app.callsPart(p, "echo", "[]"), "no_plugin_host")
	host := newPluginHost(s, s.pluginHostToken("ada"))
	eventually(t, 5*time.Second, "the plugin host is there", func() bool { return strings.Contains(host.log.String(), "connected to the server") })

	// It waits for a part that is still starting. The text has what JSON for HTML escapes, and what some take for the end of a line.
	text := `[1,null,{"a":"<b>&é\n"},"` + "\u2028" + `"]`
	equal(t, app.callsPart(p, "echo", text), `{"value":`+text+`}`)

	never := make(chan string, 1)
	began := time.Now()
	go func() { never <- app.callsPart(p, "never", "[]") }()

	for _, c := range []struct{ function, args, want string }{
		{"nothing", "[]", `{}`},
		{"none", "[]", `{"value":null}`},
		{"fails", "[]", `{"error":"this went wrong"}`},
		{"odd error", "[]", `{"error":"{ code: 7 }"}`},
		{"other", "[]", `{"error":"This part of the plugin has no function “other”."}`},
		{"toString", "[]", `{"error":"This part of the plugin has no function “toString”."}`},
		{"no JSON", "[]", `{"error":"Do not know how to serialize a BigInt"}`},
		{"a function", "[]", `{"error":"The answer is not a JSON value."}`},
		{"long", "[1048574]", `{"value":"` + strings.Repeat("<", 1<<20-2) + `"}`},
		{"long", "[1048575]", `{"error":"The answer has more than 1024 KiB."}`},
		{"echo", `["` + strings.Repeat("<", 1<<20-4) + `"]`, `{"value":["` + strings.Repeat("<", 1<<20-4) + `"]}`},
		{"echo", `["` + strings.Repeat("\u2028", (1<<20-4)/3) + `"]`, `{"value":["` + strings.Repeat("\u2028", (1<<20-4)/3) + `"]}`},
		{"past the module", "[]", `{"error":"The answer has more than 1 MiB."}`},
		{"echo", "[1,\n2]", `{"value":[1,2]}`},
		{"echo", `["` + strings.Repeat("<", 1<<20-3) + `"]`, "too_long"},
		{"echo", `["` + strings.Repeat("<", 2<<20) + `"]`, "too_long"},
		{"echo", `{}`, "bad_request"},
		{"echo", `null`, "bad_request"},
		{"", `[]`, "bad_request"},
		{"prints", "[]", `{"value":0}`},
	} {
		if got := app.callsPart(p, c.function, c.args); got != c.want {
			t.Errorf("%s(%.50s): %.200q, and not %.200q", c.function, c.args, got, c.want)
		}
	}
	log := app.call("GET", "/api/plugins/"+p.ID+"/server/log").body
	for _, want := range []string{"The function “fails” has failed: TypeError: this went", "plugin.mjs", "inherits 0"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}

	// Only an app of the person can call it.
	alan := s.signIn("alan", "Mac")
	equal(t, alan.callsPart(p, "echo", "[]"), "no_plugin")
	equal(t, app.callsPart(Plugin{ID: "none"}, "echo", "[]"), "no_plugin")
	equal(t, s.asPluginHost(host.pluginKey(), "GET", "/calls/none", "").refusedWith(), "no_call")
	equal(t, s.asPluginHost(host.pluginKey(), "PUT", "/calls/none", "{}").refusedWith(), "no_call")

	// Many at the same time each get their own answer, also while another plugin hangs.
	hangs := app.installs(box, "/hangs", withServer("Hangs", `import { addFunction } from "hyperspanner/program";
export default () => addFunction("hang", () => { for (;;); });`))
	serverPart(t, list, hangs.ID, wire.ProgramRuns)
	refused := make(chan string, maxOpenCalls+1)
	for range maxOpenCalls + 1 {
		go func() { refused <- app.callsPart(hangs, "hang", "[]") }()
	}
	equal(t, <-refused, "too_many_calls")
	var all sync.WaitGroup
	for i := range 60 {
		all.Go(func() {
			want := fmt.Sprintf("[%d]", i)
			if got := app.callsPart(p, "echo", want); got != `{"value":`+want+`}` {
				t.Errorf("call %d got %s", i, got)
			}
		})
	}
	all.Wait()
	// The next version answers what the one that hangs did not.
	box.saves(hangs, withServer("Hangs", `import { addFunction } from "hyperspanner/program";
export default () => addFunction("hang", () => "no more");`))
	equal(t, app.callsPart(hangs, "hang", "[]"), `{"value":"no more"}`)
	equal(t, <-refused, `{"error":"This part of the plugin has ended before it answered."}`)

	equal(t, <-never, "call_timeout")
	if took := time.Since(began); took < wire.CallTimeout || took > wire.CallTimeout+5*time.Second {
		t.Errorf("the call ended after %v", took)
	}

	equal(t, app.callsPart(p, "exits", "[]"), `{"error":"This part of the plugin has ended before it answered."}`)
	serverPart(t, list, p.ID, wire.ProgramFailed)
	equal(t, app.callsPart(p, "echo", "[]"), "part_failed")
	serverPart(t, list, p.ID, wire.ProgramRuns)
	equal(t, app.callsPart(p, "echo", "[1]"), `{"value":[1]}`)
}

// TestCallsAfterASave saves and calls at once. Each call reaches the version that was saved last, as an app part needs that is as new.
func TestCallsAfterASave(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()
	newPluginHost(s, s.pluginHostToken("ada"))
	code := func(version int) map[string]string {
		return withServer("Calls", fmt.Sprintf(`import { addFunction } from "hyperspanner/program";
export default () => addFunction("version", () => %d);`, version))
	}
	p := app.installs(box, "/calls", code(0))
	serverPart(t, list, p.ID, wire.ProgramRuns)
	for version := range 8 {
		box.saves(p, code(version))
		equal(t, app.callsPart(p, "version", "[]"), fmt.Sprintf(`{"value":%d}`, version))
	}
}

type update struct {
	Plugin, Machine string
	Value           json.RawMessage
}

// heard has the updates that came to an app.
type heard struct {
	conn *websocket.Conn
	mu   sync.Mutex
	all  []update
}

func (a testApp) hears() *heard {
	a.s.t.Helper()
	h := &heard{conn: a.welcomed(websocket.DialOptions{})}
	h.conn.SetReadLimit(-1)
	go func() {
		for {
			_, record, err := h.conn.Read(context.Background())
			if err != nil {
				return
			}
			var q struct {
				T string
				update
			}
			if json.Unmarshal(record, &q) == nil && q.T == "plugin_update" {
				h.mu.Lock()
				h.all = append(h.all, q.update)
				h.mu.Unlock()
			}
		}
	}()
	return h
}

// of returns the values that came from a plugin.
func (h *heard) of(p Plugin) (values []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range h.all {
		if u.Plugin == p.ID {
			values = append(values, string(u.Value))
		}
	}
	return values
}

func TestUpdates(t *testing.T) {
	s := newServer(t, "ada,alan")
	app, second := s.signIn("ada", "Mac"), s.signIn("ada", "Laptop")
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()
	newPluginHost(s, s.pluginHostToken("ada"))
	code := withServer("Updates", `import { addFunction, sendUpdate } from "hyperspanner/program";
export default () => {
	addFunction("send", (value) => sendUpdate(value));
	addFunction("sendMany", (count, length) => { for (let i = 0; i < count; i++) sendUpdate([i, "<".repeat(length)]); });
};`)
	p := app.installs(box, "/updates", code)
	quiet := app.installs(box, "/quiet", code)
	serverPart(t, list, p.ID, wire.ProgramRuns)

	// Nobody keeps one for an app that comes later.
	equal(t, app.callsPart(p, "send", `["early"]`), `{}`)
	time.Sleep(300 * time.Millisecond)
	apps := []*heard{app.hears(), second.hears()}
	other := s.signIn("alan", "Mac").hears()
	equal(t, app.callsPart(p, "send", `[{"run":"<done>"}]`), `{}`)
	equal(t, app.callsPart(quiet, "send", `[null]`), `{}`)
	for _, a := range apps {
		eventually(t, 5*time.Second, "the updates are there", func() bool { return len(a.of(p)) > 0 && len(a.of(quiet)) > 0 })
		equal(t, strings.Join(a.of(p), " "), `{"run":"<done>"}`)
		equal(t, strings.Join(a.of(quiet), " "), `null`)
	}

	equal(t, app.callsPart(p, "send", `[]`), `{"error":"The update is not a JSON value."}`)
	equal(t, app.callsPart(p, "send", `["`+strings.Repeat("<", 16<<10)+`"]`), `{"error":"The update has more than 16 KiB."}`)

	// The longest one, of characters that Go's encoder would make twice as long.
	longest := `"` + strings.Repeat("\u2028", (16<<10-2)/3) + `"`
	equal(t, app.callsPart(quiet, "send", "["+longest+"]"), `{}`)
	eventually(t, 5*time.Second, "the longest update is there", func() bool { return len(apps[0].of(quiet)) == 2 })
	equal(t, apps[0].of(quiet)[1], longest)

	// So many that the plugin has to wait. All come, in order, and another plugin does not wait with it.
	const count = 400
	many := make(chan string, 1)
	go func() { many <- app.callsPart(p, "sendMany", fmt.Sprintf("[%d, %d]", count, 16<<10-10)) }()
	eventually(t, 10*time.Second, "the first ones come", func() bool { return len(apps[0].of(p)) > 10 })
	began := time.Now()
	equal(t, app.callsPart(quiet, "send", `[1]`), `{}`)
	if took := time.Since(began); took > time.Second {
		t.Errorf("the other plugin had to wait for %v", took)
	}
	equal(t, <-many, `{}`)
	for _, a := range apps {
		eventually(t, 20*time.Second, "all updates are there", func() bool { return len(a.of(p)) == count+1 })
		for i, value := range a.of(p)[1:] {
			if want := fmt.Sprintf(`[%d,"<`, i); !strings.HasPrefix(value, want) {
				t.Fatalf("update %d begins with %.20q", i, value)
			}
		}
	}
	equal(t, len(other.of(p)), 0)
	serverPart(t, list, quiet.ID, wire.ProgramRuns)
}

func TestStoreOfAPlugin(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()
	host := newPluginHost(s, s.pluginHostToken("ada"))
	code := `import { addFunction, store } from "hyperspanner/program";
export default () => {
	addFunction("get", (key) => store.get(key));
	addFunction("set", (key, value) => store.set(key, value));
	addFunction("delete", (key) => store.delete(key));
	addFunction("keys", () => store.keys());
	addFunction("quickly", async () => {
		for (let i = 0; i < 20; i++) void store.set("quick", i);
		return store.get("quick");
	});
};`
	plugins := []Plugin{app.installs(box, "/one", withServer("One", code)), app.installs(box, "/two", withServer("Two", code))}
	for _, p := range plugins {
		serverPart(t, list, p.ID, wire.ProgramRuns)
	}
	stores := []map[string]string{{}, {}}
	quote := func(text string) string { return `"` + text + `"` } // no key below needs an escape

	// Random changes of both, with restarts between them, and a model of what has to be there.
	keys := []string{"a", "b/c", "..", "é?&=#%", " ", "toString", strings.Repeat("k", 1000)}
	values := []string{`null`, `"<&` + "\u2028" + `"`, `{"b":1,"a":[1.50,{}]}`, `""`, `"\u0000"`, `"` + strings.Repeat("x", 300_000) + `"`}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for step := range 300 {
		which := r.IntN(2)
		p, has, key := plugins[which], stores[which], keys[r.IntN(len(keys))]
		what, want, got := "", "", ""
		switch r.IntN(20) {
		case 0:
			what = "restart the plugin host"
			host.stop()
			serverPart(t, list, p.ID, partNotConnected)
			host.start()
			for _, each := range plugins {
				serverPart(t, list, each.ID, wire.ProgramRuns)
			}
		case 1, 2, 3:
			what, want = "delete "+key, `{}`
			delete(has, key)
			got = app.callsPart(p, "delete", "["+quote(key)+"]")
		case 4, 5, 6, 7, 8, 9, 10, 11:
			value := values[r.IntN(len(values))]
			what, want = fmt.Sprintf("set %s to %.30s", key, value), `{}`
			size := len(key) + len(value)
			for k, v := range has {
				if k != key {
					size += len(k) + len(v)
				}
			}
			// The program writes the value in its own way.
			if value == values[2] {
				value = `{"b":1,"a":[1.5,{}]}`
				size--
			}
			if size > wire.MaxCallBytes {
				want = `{"error":"The store of a plugin can have at most 1 MiB, with its keys."}`
			} else {
				has[key] = value
			}
			got = app.callsPart(p, "set", "["+quote(key)+","+value+"]")
		case 12, 13:
			what = "keys"
			sorted := slices.Sorted(maps.Keys(has))
			for i := range sorted {
				sorted[i] = quote(sorted[i])
			}
			want = `{"value":` + "[" + strings.Join(sorted, ",") + `]}`
			got = app.callsPart(p, "keys", "[]")
		default:
			what, want = "get "+key, `{}`
			if value, ok := has[key]; ok {
				want = `{"value":` + value + `}`
			}
			got = app.callsPart(p, "get", "["+quote(key)+"]")
		}
		if got != want {
			t.Fatalf("step %d, %.60s of plugin %d: %.100q, and not %.100q", step, what, which, got, want)
		}
	}

	one := plugins[0]
	for _, key := range []string{`""`, `"\u0000"`, `1`, quote(strings.Repeat("k", 1001))} {
		if got := app.callsPart(one, "set", "["+key+",1]"); !strings.Contains(got, "A key of the store is a text") {
			t.Errorf("the key %.20s: %s", key, got)
		}
	}
	if got := app.callsPart(one, "set", `["a"]`); got != `{"error":"The value is not a JSON value."}` {
		t.Errorf("without a value: %s", got)
	}
	equal(t, app.callsPart(one, "delete", `["`+keys[0]+`"]`), `{}`)
	s.sql(`DELETE FROM plugin_store`)
	equal(t, app.callsPart(one, "quickly", "[]"), `{"value":19}`)

	// The server refuses what the module would not send, and the key of another person's plugin host.
	key, path := host.pluginKey(), "/plugins/"+one.ID+"/store"
	equal(t, s.asPluginHost(key, "GET", path+"/value?key=quick", "").body, `{"value":19}`)
	equal(t, s.asPluginHost(key, "PUT", path+"/value?key=a", "no JSON").refusedWith(), "bad_request")
	equal(t, s.asPluginHost(key, "PUT", path+"/value?key=a", "\"\xff\"").refusedWith(), "bad_request")
	equal(t, s.asPluginHost(key, "PUT", path+"/value", "1").refusedWith(), "bad_request")
	equal(t, s.asPluginHost(key, "PUT", path+"/value?key=%00", "1").refusedWith(), "bad_request")
	equal(t, s.asPluginHost(key, "PUT", path+"/value?key=a", `"`+strings.Repeat("x", 1<<20)+`"`).refusedWith(), "store_full")
	other := newPluginHost(s, s.pluginHostToken("alan")).pluginKeyOnceJoined()
	for _, request := range [][2]string{{"GET", path}, {"GET", path + "/value?key=quick"}, {"PUT", path + "/value?key=quick"}, {"DELETE", path + "/value?key=quick"}} {
		equal(t, s.asPluginHost(other, request[0], request[1], "1").refusedWith(), "no_plugin")
	}

	// Another person's plugin with the same ID has a store of its own.
	alan := s.signIn("alan", "Mac")
	same := alan.installs(alan.addMachine("box").join().connect(), "/one", withServer("One", code))
	equal(t, same.ID, one.ID)
	equal(t, alan.callsPart(same, "keys", "[]"), `{"value":[]}`)
	equal(t, alan.callsPart(same, "set", `["quick",1]`), `{}`)
	equal(t, app.callsPart(one, "get", `["quick"]`), `{"value":19}`)
}

// TestStoreEndsWithItsPlugin has one plugin come and go in random orders, on main and in a linked folder.
// Its store has to stay as long as one of the two has it, and the next plugin with this ID gets an empty one.
func TestStoreEndsWithItsPlugin(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	box := app.addMachine("box").join().connect()
	key := newPluginHost(s, s.pluginHostToken("ada")).pluginKeyOnceJoined()
	files := withServer("Hello", "export default () => {}")
	g := app.addMachine("second").join().git().clone()
	const path = "/plugins/hello/store/value?key=a"

	linked, onMain, stored := false, false, ""
	// push pushes a branch on which main has the plugin or not, and returns its commit.
	push := func(step int, has bool) string {
		if g.onServer()["main"] != "" {
			g.run("pull", "--quiet", "--ff-only", "origin", "main")
		}
		check(t, os.RemoveAll(filepath.Join(g.dir, "plugins")))
		next := map[string]string{"notes.md": fmt.Sprint(step)}
		if has {
			maps.Copy(next, inRepo("hello", files))
		}
		commit := g.commit(next)
		g.run("push", "--quiet", "origin", "HEAD:change")
		return commit
	}
	link := func() {
		if !linked {
			app.installs(box, "/hello", files)
			linked = true
		}
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	for step := range 150 {
		what := ""
		switch r.IntN(8) {
		case 0, 1:
			what = "link"
			link()
		case 2:
			what = "unlink"
			equal(t, app.call("DELETE", "/api/plugins/hello/link").StatusCode == http.StatusNoContent, linked)
			linked = false
		case 3, 4:
			onMain = r.IntN(2) == 0
			what = fmt.Sprintf("main has it: %v", onMain)
			equal(t, app.says("change", push(step, onMain)).StatusCode, http.StatusOK)
		case 5:
			what = "remove"
			equal(t, app.call("DELETE", "/api/plugins/hello").StatusCode == http.StatusNoContent, linked || onMain)
			linked, onMain = false, false
		case 6:
			what = "remove the machine of the link"
			link()
			equal(t, app.call("DELETE", "/api/machines/"+box.id).StatusCode, http.StatusNoContent)
			linked = false
			box = app.addMachine("box").join().connect()
		default:
			what = "unlink, and take it off main at the same time"
			commit := push(step, false)
			link()
			var both sync.WaitGroup
			both.Go(func() { app.call("DELETE", "/api/plugins/hello/link") })
			both.Go(func() { app.says("change", commit) })
			both.Wait()
			linked, onMain = false, false
		}
		if !linked && !onMain {
			stored = ""
		}
		want := "no_plugin"
		if linked || onMain {
			want = "{" + stored + "}"
		}
		got := s.asPluginHost(key, "GET", path, "")
		if text := cmp.Or(got.refusedWith(), strings.TrimSpace(got.body)); text != want {
			t.Fatalf("step %d, %s: the store has %s, and not %s", step, what, text, want)
		}
		if (linked || onMain) && r.IntN(2) == 0 {
			equal(t, s.asPluginHost(key, "PUT", path, fmt.Sprint(step)).StatusCode, http.StatusNoContent)
			stored = fmt.Sprintf(`"value":%d`, step)
		}
	}
}

// TestMachineAndMainAtTheSameTime removes a machine while main loses what is on it. The two change rows of the same
// tables, and would wait for each other forever if they took their locks in different orders.
func TestMachineAndMainAtTheSameTime(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	g := app.addMachine("second").join().git().clone()
	// If the test fails while it holds the row, the requests wait for it, and the server does not stop before they end.
	t.Cleanup(func() { s.sql(`ROLLBACK`) })
	waiting := func(count int) func() bool {
		return func() (enough bool) {
			// PostgreSQL keeps the list that a transaction reads first, without the connections that open later.
			s.sql(`SELECT pg_stat_clear_snapshot()`)
			check(t, s.db.QueryRow(context.Background(), `
				SELECT count(*) >= $1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`, count).Scan(&enough))
			return enough
		}
	}
	for _, mainFirst := range []bool{true, false} {
		if g.onServer()["main"] != "" {
			g.run("pull", "--quiet", "--ff-only", "origin", "main")
		}
		files := inRepo("hello", withServer("Hello", "export default () => {}"))
		files["projects/shop/project.json"] = `{"repos": ["https://example.com/shop"]}`
		commit := g.commit(files)
		g.run("push", "--quiet", "origin", "HEAD:change")
		equal(t, app.says("change", commit).StatusCode, http.StatusOK)
		box := app.addMachine("box").join().connect()
		app.link(box.id, "/hello")
		equal(t, app.call("PUT", "/api/projects/shop/machine", fmt.Sprintf(`{"machine":%q}`, box.id)).StatusCode, http.StatusNoContent)
		check(t, os.RemoveAll(filepath.Join(g.dir, "plugins")))
		// The project changes, and stays: one that is on a machine cannot leave main.
		commit = g.commit(map[string]string{"projects/shop/project.json": fmt.Sprintf(`{"description": "main first: %v", "repos": ["https://example.com/shop"]}`, mainFirst)})
		g.run("push", "--quiet", "origin", "HEAD:change")

		// Both wait for the person's row, so that each holds all that it locks before.
		main := app.mainNow() // not in the request, since the database connection of the tests is in use then
		requests := []func() reply{
			func() reply { return app.accepts("change", commit, main) },
			func() reply { return app.call("DELETE", "/api/machines/"+box.id) },
		}
		if !mainFirst {
			slices.Reverse(requests)
		}
		s.sql(`BEGIN`)
		s.sql(`SELECT FROM people FOR NO KEY UPDATE`)
		codes := make([]int, len(requests))
		var both sync.WaitGroup
		for i, request := range requests {
			both.Go(func() { codes[i] = request().StatusCode })
			eventually(t, 5*time.Second, "the request waits", waiting(i+1))
		}
		s.sql(`COMMIT`)
		both.Wait()
		for i, code := range codes {
			if code >= 300 {
				t.Errorf("main first: %v, request %d: %d", mainFirst, i, code)
			}
		}
	}
}
