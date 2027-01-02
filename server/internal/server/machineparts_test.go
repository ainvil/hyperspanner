package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// onMachine is the code of a machine part with the function "version". Its other functions follow.
func onMachine(version int, more string) string {
	return fmt.Sprintf(`import { spawn } from "node:child_process";
import { appendFileSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { addFunction, callMachine, identity, sendUpdate, store } from "hyperspanner/program";
const keep: Buffer[] = [];
export default () => {
	console.log("version %[1]d starts");
	addFunction("version", () => %[1]d);
	addFunction("read", (name: string) => readFileSync(homedir() + "/" + name, "utf8"));
	addFunction("pid", () => process.pid);
	%[2]s
};`, version, more)
}

// withMachine is a plugin with a machine part, and a server part whose function "on" calls it.
func withMachine(name, code string) map[string]string {
	return map[string]string{
		"plugin.json": fmt.Sprintf(`{"name": %q, "api": 2, "server": "server.ts", "machine": "machine.ts"}`, name),
		"machine.ts":  code,
		"server.ts": `import { addFunction, callMachine } from "hyperspanner/program";
export default () => addFunction("on", (on: { machine: string; wake?: boolean }, name: string, ...args: unknown[]) => callMachine(on, name, ...args));`,
	}
}

func (a testApp) allowMachine(p Plugin) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]*string{"machine": p.Machine, "folder": p.Folder})
	return a.call("POST", "/api/plugins/"+p.ID+"/machine", string(body))
}

// callsOn calls a function of the machine part. Any goroutine can call it.
func (a testApp) callsOn(p Plugin, machine, function, args string) string {
	return a.callsAt("/api/plugins/"+p.ID+"/machines/"+machine+"/call", function, args)
}

// throughServer has the server part call the machine part.
func (a testApp) throughServer(p Plugin, machine, function string) string {
	return a.callsPart(p, "on", fmt.Sprintf(`[{"machine":%q},%q]`, machine, function))
}

func (a testApp) machineLog(p Plugin, machine string) string {
	return a.call("GET", "/api/plugins/"+p.ID+"/machines/"+machine+"/log").body
}

// pidOn returns the process of the machine part.
func (a testApp) pidOn(p Plugin, machine string) string {
	a.s.t.Helper()
	var got struct{ Value int }
	answer := a.callsOn(p, machine, "pid", "[]")
	if json.Unmarshal([]byte(answer), &got) != nil || got.Value == 0 {
		a.s.t.Fatalf("the machine part has no pid: %s", answer)
	}
	return fmt.Sprint(got.Value)
}

func hasEnded(t *testing.T, pid string) {
	t.Helper()
	eventually(t, 20*time.Second, "the process "+pid+" has ended", func() bool {
		_, err := os.Stat("/proc/" + pid)
		return err != nil
	})
}

func TestMachineParts(t *testing.T) {
	file := filepath.Join(t.TempDir(), "identity.pem")
	writeKey(t, file, 2048)
	s := newServerWith(t, "ada,alan", map[string]string{"HYPERSPANNER_IDENTITY_KEY_FILE": file})
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	newPluginHost(s, s.pluginHostToken("ada"))
	list := app.followPlugins()
	home := func(b *box, name string) string { return filepath.Join(filepath.Dir(b.state), name) }
	one := app.newBox("one")
	check(t, os.WriteFile(home(one, "name"), []byte("this is one"), 0o600))

	code := func(version int) map[string]string {
		return withMachine("Reads", onMachine(version, `
	addFunction("fails", () => { throw new Error("this went wrong"); });
	addFunction("says", (value: unknown) => sendUpdate(value));
	addFunction("stores", () => store.get("a"));
	addFunction("calls", () => callMachine({ machine: "x" }, "version"));
	addFunction("identity", () => identity("https://bao.example.com"));
	addFunction("notes", (text: string) => { appendFileSync("notes", text); return readFileSync("notes", "utf8"); });
	addFunction("first to end", () => readFileSync("/proc/self/oom_score_adj", "utf8").trim());
	addFunction("starts", () => { const child = spawn("sleep", ["300"], { detached: true, stdio: "ignore" }); child.unref(); return child.pid; });`))
	}
	p := app.link(author.id, "/reads")
	equal(t, app.callsOn(p, one.id, "version", "[]"), "no_machine_part")
	author.saves(p, code(1))
	equal(t, app.allowServer(p).StatusCode, http.StatusNoContent)
	serverPart(t, list, p.ID, wire.ProgramRuns)

	// The yes to the server part does not count for this one.
	part := func(state string) {
		t.Helper()
		eventually(t, 5*time.Second, "the machine part is "+state, func() bool {
			return len(list()) == 1 && list()[0].MachinePart != nil && *list()[0].MachinePart == state
		})
	}
	part(partAsks)
	equal(t, app.callsOn(p, one.id, "version", "[]"), "no_machine_part")
	other := p
	other.Folder = new(string)
	equal(t, app.allowMachine(other).StatusCode == http.StatusNoContent, false)
	equal(t, app.allowMachine(p).StatusCode, http.StatusNoContent)
	part(partAllowed)

	equal(t, app.callsOn(p, one.id, "read", `["name"]`), `{"value":"this is one"}`)
	two := app.newBox("two") // which joins after the plugin was installed
	check(t, os.WriteFile(home(two, "name"), []byte("this is two"), 0o600))
	for b, want := range map[*box]string{one: "this is one", two: "this is two"} {
		eventually(t, 10*time.Second, "the machine is connected", func() bool { return app.callsOn(p, b.id, "version", "[]") != "not_connected" })
		equal(t, app.callsOn(p, b.id, "read", `["name"]`), `{"value":"`+want+`"}`)
		equal(t, app.callsPart(p, "on", fmt.Sprintf(`[{"machine":%q},"read","name"]`, b.id)), `{"value":"`+want+`"}`)
	}

	for function, want := range map[string]string{
		"fails":        `{"error":"this went wrong"}`,
		"none":         `{"error":"This part of the plugin has no function “none”."}`,
		"stores":       `{"error":"Only the server part of a plugin has a store. A machine part has its working directory."}`,
		"calls":        `{"error":"Only the app part and the server part of a plugin can call a machine part."}`,
		"first to end": `{"value":"1000"}`,
	} {
		equal(t, app.callsOn(p, one.id, function, "[]"), want)
	}
	equal(t, app.throughServer(p, one.id, "fails"), `{"error":"this went wrong"}`)
	equal(t, app.callsOn(p, author.id, "version", "[]"), "old_runner")
	equal(t, app.callsOn(p, "none", "version", "[]"), "no_machine")
	equal(t, strings.HasPrefix(app.throughServer(p, "none", "version"), `{"error":"`), true)
	alan := s.signIn("alan", "Mac")
	equal(t, alan.callsOn(p, one.id, "version", "[]"), "no_plugin")
	equal(t, alan.callsOn(p, alan.addMachine("his").id, "version", "[]"), "no_plugin")
	equal(t, app.callsOn(p, alan.addMachine("hers").id, "version", "[]"), "no_machine")

	// Its token is that of the machine.
	var token struct{ Value string }
	check(t, json.Unmarshal([]byte(app.callsOn(p, one.id, "identity", "[]")), &token))
	claims, err := base64.RawURLEncoding.DecodeString(strings.Split(token.Value, ".")[1])
	check(t, err)
	if !strings.Contains(string(claims), one.id) {
		t.Errorf("the token is for %s", claims)
	}

	// Each update names its machine.
	hears := app.hears()
	eventually(t, 10*time.Second, "both updates have come", func() bool {
		app.callsOn(p, one.id, "says", `["from one"]`)
		app.callsOn(p, two.id, "says", `["from two"]`)
		hears.mu.Lock()
		defer hears.mu.Unlock()
		found := map[string]string{}
		for _, u := range hears.all {
			found[u.Machine] = string(u.Value)
		}
		return found[one.id] == `"from one"` && found[two.id] == `"from two"`
	})

	// The next call after a save gets the new version. What the part has kept for itself stays.
	equal(t, app.callsOn(p, one.id, "notes", `["a"]`), `{"value":"a"}`)
	for version := 2; version < 6; version++ {
		author.saves(p, code(version))
		want := fmt.Sprintf(`{"value":%d}`, version)
		for _, b := range []*box{one, two} {
			equal(t, app.callsOn(p, b.id, "version", "[]"), want)
			equal(t, app.throughServer(p, b.id, "version"), want)
		}
	}
	equal(t, app.callsOn(p, one.id, "notes", `["b"]`), `{"value":"ab"}`)
	if log := app.machineLog(p, one.id); !strings.Contains(log, "version 1 starts") || !strings.Contains(log, "version 5 starts") {
		t.Errorf("the log has not both versions: %s", log)
	}

	// Without a call, the process ends, and the next call starts another one. What it has left running ends too.
	pid, child := app.pidOn(p, one.id), strings.Trim(app.callsOn(p, one.id, "starts", "[]"), `{}":value`)
	hasEnded(t, pid)
	hasEnded(t, child)
	if next := app.pidOn(p, one.id); next == pid {
		t.Error("the same process goes on")
	}

	// So it does for what a runner that was killed has left.
	child = strings.Trim(app.callsOn(p, one.id, "starts", "[]"), `{}":value`)
	one.proc.Process.Kill()
	one.proc.Wait()
	_, err = os.Stat("/proc/" + child)
	check(t, err)
	one.start()
	hasEnded(t, child)
	eventually(t, 10*time.Second, "the machine is connected again", func() bool { return app.callsOn(p, one.id, "version", "[]") == `{"value":5}` })

	// Turning the plugin off ends it on each machine, and the yes still counts once it is on again.
	pid = app.pidOn(p, two.id)
	equal(t, app.call("POST", "/api/plugins/"+p.ID+"/off").StatusCode, http.StatusNoContent)
	hasEnded(t, pid)
	equal(t, app.callsOn(p, two.id, "version", "[]"), "no_machine_part")
	equal(t, app.call("POST", "/api/plugins/"+p.ID+"/on").StatusCode, http.StatusNoContent)
	equal(t, app.callsOn(p, two.id, "version", "[]"), `{"value":5}`)

	// The yes to a commit on main counts for the machine part in it, also once the link has ended.
	changes := app.changes(p.ID, "")
	equal(t, strings.Join(changes.Parts, " "), "server machine")
	equal(t, app.publishes(p.ID, changes).StatusCode, http.StatusNoContent)
	equal(t, app.call("DELETE", "/api/plugins/"+p.ID+"/link").StatusCode, http.StatusNoContent)
	equal(t, app.callsOn(p, two.id, "version", "[]"), `{"value":5}`)

	// A plugin that goes ends on each machine at once.
	pids := []string{app.pidOn(p, one.id), app.pidOn(p, two.id)}
	equal(t, app.call("DELETE", "/api/plugins/"+p.ID).StatusCode, http.StatusNoContent)
	for _, pid := range pids {
		hasEnded(t, pid)
	}
	equal(t, app.callsOn(p, one.id, "version", "[]"), "no_plugin")
}

// Whatever one machine part does, the runner, the chats and the other parts go on.
func TestMachinePartsThatFail(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	m := app.newBox("box")
	m.open(app, "chat")
	installs := func(folder, code string) Plugin {
		p := app.link(author.id, folder)
		author.saves(p, map[string]string{"plugin.json": `{"name": "P", "api": 2, "machine": "machine.ts"}`, "machine.ts": code})
		equal(t, app.allowMachine(p).StatusCode, http.StatusNoContent)
		return p
	}
	good := installs("/good", onMachine(1, `
	let leave: () => void;
	addFunction("stays", () => new Promise<void>((resolve) => { leave = resolve; }));
	addFunction("leaves", () => leave());`))
	bad := installs("/bad", onMachine(1, `
	addFunction("exits", () => process.exit(3));
	addFunction("throws", () => { setTimeout(() => { throw new Error("nobody catches this"); }); return new Promise(() => {}); });
	addFunction("fills", () => { for (;;) keep.push(Buffer.alloc(8 << 20, 1)); });
	addFunction("hangs", () => { console.log("it hangs"); process.on("SIGTERM", () => {}); for (;;); });`))
	pid, runner := app.pidOn(good, m.id), m.proc.Process.Pid
	stays := make(chan string, 1) // a call that runs all the time, so that this one does not end as unused
	go func() { stays <- app.callsOn(good, m.id, "stays", "[]") }()
	goesOn := func() {
		t.Helper()
		equal(t, app.pidOn(good, m.id), pid)
		l := app.lines(m.id)
		defer l.conn.Close()
		l.ask("attach", "chat", "")
		l.send(`{"session":"chat","rec":{"t":"hello","v":2}}`)
		l.until(`"session":"chat"`, `"t":"snapshot"`)
		equal(t, m.proc.Process.Pid, runner)
	}

	const ended = `{"error":"This part of the plugin has ended before it answered."}`
	for function, why := range map[string]string{"exits": "exit status 3", "throws": "nobody catches this", "fills": "too much memory"} {
		equal(t, app.callsOn(bad, m.id, function, "[]"), ended)
		goesOn()
		eventually(t, 5*time.Second, "the log says "+why, func() bool { return strings.Contains(app.machineLog(bad, m.id), why) })
		equal(t, app.callsOn(bad, m.id, "version", "[]"), `{"value":1}`)
	}

	hangs := make(chan string, 1)
	go func() { hangs <- app.callsOn(bad, m.id, "hangs", "[]") }()
	eventually(t, 5*time.Second, "the call has begun", func() bool { return strings.Contains(app.machineLog(bad, m.id), "it hangs") })
	goesOn()
	author.saves(bad, map[string]string{"plugin.json": `{"name": "P", "api": 2, "machine": "machine.ts"}`, "machine.ts": onMachine(2, "")})
	equal(t, app.callsOn(bad, m.id, "version", "[]"), `{"value":2}`)
	equal(t, <-hangs, ended)
	goesOn()

	// The caller hears why a part cannot start.
	broken := installs("/broken", `throw new Error("it does not start");`)
	for range 2 {
		if got := app.callsOn(broken, m.id, "version", "[]"); !strings.HasPrefix(got, `{"error":"This part of the plugin could not start: `) || !strings.Contains(got, "it does not start") {
			t.Errorf("the call says %s", got)
		}
	}
	goesOn()
	equal(t, app.callsOn(good, m.id, "leaves", "[]"), `{}`)
	equal(t, <-stays, `{}`)
}

// A part that never returns from its entry function ends too once nobody calls it. The call takes the whole minute.
func TestMachinePartThatHangsAtItsStart(t *testing.T) {
	s := newServer(t, "ada")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	m := app.newBox("box")
	p := app.link(author.id, "/hangs")
	author.saves(p, map[string]string{"plugin.json": `{"name": "P", "api": 2, "machine": "machine.ts"}`,
		"machine.ts": `import { writeFileSync } from "node:fs"; writeFileSync("pid", String(process.pid)); for (;;);`})
	equal(t, app.allowMachine(p).StatusCode, http.StatusNoContent)
	equal(t, app.callsOn(p, m.id, "version", "[]"), "call_timeout")
	pid, err := os.ReadFile(filepath.Join(m.state, "plugins", p.ID, "pid"))
	check(t, err)
	hasEnded(t, string(pid))
}

func TestMachinePartsAndSleep(t *testing.T) {
	s, app, f := newBackendServer(t)
	author := app.addMachine("author").join().connect()
	newPluginHost(s, s.pluginHostToken("ada"))
	list := app.followPlugins()
	m := app.newSleeper(f, "box")
	p := app.link(author.id, "/p")
	author.saves(p, withMachine("P", onMachine(1, `
	addFunction("waits", (ms: number) => new Promise((resolve) => setTimeout(() => resolve("done"), ms)));`)))
	equal(t, app.allowServer(p).StatusCode, http.StatusNoContent)
	serverPart(t, list, p.ID, wire.ProgramRuns)
	equal(t, app.allowMachine(p).StatusCode, http.StatusNoContent)

	// A call keeps it awake, and a process without one does not.
	m.needed()
	waits := make(chan string, 1)
	go func() { waits <- app.callsOn(p, m.id, "waits", "[5000]") }()
	m.stays("plugin")
	equal(t, <-waits, `{"value":"done"}`)
	app.pidOn(p, m.id)
	m.sleeps()

	stops := m.stops()
	equal(t, app.callsOn(p, m.id, "version", "[]"), "asleep")
	equal(t, app.throughServer(p, m.id, "version"), `{"error":"`+refusedAsleep.Text+`"}`)
	equal(t, app.call("GET", "/api/plugins/"+p.ID+"/machines/"+m.id+"/log").refusedWith(), "asleep")
	f.rounds(3)
	equal(t, *app.machine(m.id).Wanted, stateStopped)
	equal(t, m.stops(), stops)

	// The server part waits until the machine has started.
	equal(t, app.callsPart(p, "on", fmt.Sprintf(`[{"machine":%q,"wake":true},"version"]`, m.id)), `{"value":1}`)
	m.needed()
	m.sleeps()
	m.until("a call of the app has woken it", func() bool {
		answer := app.callsAt("/api/plugins/"+p.ID+"/machines/"+m.id+"/call?wake=true", "version", "[]")
		if answer != `{"value":1}` && answer != "waking" && answer != "not_connected" {
			t.Errorf("the call says %s", answer)
		}
		return answer == `{"value":1}`
	})
}
