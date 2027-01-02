package server

import (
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

func (a testApp) allowAgent(p Plugin) reply {
	a.s.t.Helper()
	body, _ := json.Marshal(map[string]*string{"machine": p.Machine, "folder": p.Folder})
	return a.call("POST", "/api/plugins/"+p.ID+"/agent", string(body))
}

// forAgents is a plugin with a part for the agent, and with a tool of each kind.
func forAgents(version int) map[string]string {
	return map[string]string{
		"plugin.json": `{"name": "Tickets", "api": 2, "agent": "agent", "server": "server.ts", "machine": "machine.ts", "tools": [
			{"name": "search", "part": "server", "description": "Searches the person's tickets.",
				"arguments": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]}},
			{"name": "day", "part": "server", "description": "Says which day it is.", "harmless": true},
			{"name": "read", "part": "machine", "description": "Reads a file in the home folder.",
				"arguments": {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"]}}]}`,
		"server.ts": `import { addFunction, addTool } from "hyperspanner/program";
export default () => {
	addFunction("search", () => "not the tool");
	addTool<{ text: string }>("search", ({ text }, by) => ({ found: text, by }));
	addTool("day", () => "Monday");
};`,
		"machine.ts": `import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { addTool } from "hyperspanner/program";
export default () => addTool<{ name: string }>("read", ({ name }, by) => readFileSync(homedir() + "/" + name, "utf8") + " for " + by.session);`,
		"version.ts": fmt.Sprintf("export const version = %d;", version),
		"agent/extensions/version.ts": `import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import { version } from "../../version.ts";
export default (pi: ExtensionAPI) => pi.registerTool({
	name: "ticket_version", label: "Version", description: "Says the version.", parameters: Type.Object({}),
	execute: async () => ({ content: [{ type: "text", text: "extension " + version }], details: {} }),
});`,
		"agent/skills/tickets/SKILL.md": fmt.Sprintf("---\nname: tickets\ndescription: How to work with tickets.\n---\n\nThe skill of version %d.\n", version),
	}
}

// withRealPi has the machine's next sessions use the real pi, with the scripted model of the host's tests.
func (b *box) withRealPi() {
	b.t.Helper()
	pi := os.Getenv("PI_BIN")
	if pi == "" {
		if os.Getenv("CI") != "" {
			b.t.Fatal("PI_BIN does not name the real pi")
		}
		b.t.Skip("PI_BIN does not name the real pi")
	}
	model, err := filepath.Abs("../../../host/tests/real-pi/scripted-model.ts")
	check(b.t, err)
	b.stop()
	b.pi = filepath.Join(filepath.Dir(b.state), "pi.sh")
	check(b.t, os.WriteFile(b.pi, fmt.Appendf(nil, "#!/bin/sh\nexport PI_OFFLINE=1\nexec '%s' \"$@\" -e '%s' --provider fake --model scripted --thinking off\n", pi, model), 0o700))
	connected := strings.Count(b.log.String(), "connected to the server")
	b.start()
	eventually(b.t, 10*time.Second, "the box is connected again", func() bool {
		return strings.Count(b.log.String(), "connected to the server") > connected
	})
}

// gets sends a message to a session, and returns the last text of this role once the run has ended.
func (b *box) gets(a testApp, session, message, role string) string {
	b.t.Helper()
	before := len(b.textsOf(session, "assistant"))
	b.sends(a, session, message)
	eventually(b.t, 60*time.Second, "the run has ended", func() bool { return len(b.textsOf(session, "assistant")) > before && b.phase(session) == "idle" })
	texts := b.textsOf(session, role)
	if len(texts) == 0 {
		return ""
	}
	return texts[len(texts)-1]
}

func (b *box) sends(a testApp, session, message string) {
	b.t.Helper()
	l := a.lines(b.id)
	defer l.conn.Close()
	l.ask("attach", session, "")
	l.send(`{"session":"` + session + `","rec":{"t":"hello","v":2}}`)
	l.until(`"session":"`+session+`"`, `"t":"snapshot"`)
	text, _ := json.Marshal(message)
	l.send(fmt.Sprintf(`{"session":%q,"rec":{"t":"req","id":"send","op":"send","text":%s}}`, session, text))
	l.until(`"session":"`+session+`"`, `"id":"send"`, `"ok":true`)
}

func (b *box) phase(session string) string {
	var chat struct{ Phase string }
	j, _ := os.ReadFile(filepath.Join(b.state, "chats", session+".json"))
	json.Unmarshal(j, &chat)
	return chat.Phase
}

func (b *box) reloads(a testApp, session string) {
	b.t.Helper()
	b.sends(a, session, "/reload")
	eventually(b.t, 60*time.Second, "pi has started again", func() bool { return b.phase(session) == "idle" })
}

func TestPartsForAgents(t *testing.T) {
	s := newServer(t, "ada,alan")
	app := s.signIn("ada", "Mac")
	author := app.addMachine("author").join().connect()
	newPluginHost(s, s.pluginHostToken("ada"))
	list := app.followPlugins()
	home := func(b *box, name string) string { return filepath.Join(filepath.Dir(b.state), name) }
	one := app.newBox("one")
	one.withRealPi()
	check(t, os.WriteFile(home(one, "name"), []byte("this is one"), 0o600))
	p := app.installs(author, "/tickets", forAgents(1))
	serverPart(t, list, p.ID, wire.ProgramRuns)
	part := func(state string) {
		t.Helper()
		eventually(t, 5*time.Second, "the part for the agent is "+state, func() bool {
			return len(list()) == 1 && list()[0].AgentPart != nil && *list()[0].AgentPart == state
		})
	}
	// The result of a tool, which the scripted model calls for a message like this.
	tool := func(b *box, session, name, args string) string {
		t.Helper()
		return b.gets(app, session, name+" "+args, "toolResult")
	}
	contains := func(got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	const missing = "not found"
	ofPlugin := "mcp__hyperspanner__tickets__"

	// Each part needs a yes of its own.
	part(partAsks)
	one.open(app, "before")
	contains(tool(one, "before", "ticket_version", "{}"), missing)
	contains(tool(one, "before", ofPlugin+"read", `{"name":"name"}`), missing)
	contains(tool(one, "before", ofPlugin+"day", "{}"), "Monday")
	equal(t, app.allowAgent(p).StatusCode, http.StatusNoContent)
	equal(t, app.allowMachine(p).StatusCode, http.StatusNoContent)
	part(partAllowed)

	// A machine that joins later has all of it.
	two := app.newBox("two")
	two.withRealPi()
	check(t, os.WriteFile(home(two, "name"), []byte("this is two"), 0o600))
	two.open(app, "a")
	equal(t, tool(two, "a", "ticket_version", "{}"), "extension 1")
	contains(two.gets(app, "a", "/skill:tickets now", "assistant"), "The skill of version 1.")
	equal(t, tool(two, "a", ofPlugin+"read", `{"name":"name"}`), "this is two for a")
	contains(tool(two, "a", ofPlugin+"read", `{"name":"none"}`), "ENOENT")

	// A tool of the server part is only for a machine that may reach the others, unless it is harmless.
	contains(tool(two, "a", ofPlugin+"search", `{"text":"x"}`), missing)
	asTwo := testApp{s: s, token: two.key()}
	calls := func(path, body string) string {
		t.Helper()
		res := asTwo.call("POST", "/api/runner/tools/"+path, body)
		if code := res.refusedWith(); res.StatusCode != http.StatusOK {
			return code
		}
		return res.body
	}
	equal(t, calls("tickets/search", `{"session":"a","arguments":{"text":"x"}}`), "no_permission")
	app.allow(two.id, true)
	two.reloads(app, "a")
	want := fmt.Sprintf(`{"found":"x","by":{"machine":%q,"session":"a"}}`, two.id)
	equal(t, tool(two, "a", ofPlugin+"search", `{"text":"x"}`), want)
	app.allow(two.id, false) // during the session
	contains(tool(two, "a", ofPlugin+"search", `{"text":"x"}`), "does not allow this machine")

	for body, want := range map[string]string{
		`{"session":"a","arguments":{}}`:                "bad_arguments",
		`{"session":"a","arguments":{"name":7}}`:        "bad_arguments",
		`{"session":"a b","arguments":{"name":"name"}}`: "bad_request",
		`{"arguments":{"name":"name"}}`:                 "bad_request",
		`{"session":"a"}`:                               "bad_request",
	} {
		equal(t, calls("tickets/read", body), want)
	}
	equal(t, calls("tickets/none", `{"session":"a","arguments":{}}`), "no_tool")
	equal(t, calls("none/read", `{"session":"a","arguments":{"name":"name"}}`), "no_tool")
	alan := s.signIn("alan", "Mac")
	his := alan.addMachine("his").join()
	equal(t, testApp{s: s, token: his.key}.call("POST", "/api/runner/tools/tickets/day", `{"session":"a","arguments":{}}`).refusedWith(), "no_tool")
	equal(t, testApp{s: s, token: his.key}.call("GET", "/api/runner/agent-parts").body, `{"parts":[]}`+"\n")

	// The guide's example, with tickets in its store.
	guide := app.installs(author, "/guide", map[string]string{
		"plugin.json": strings.Replace(guideExample(t, "{\n  \"name\": \"Tickets\""), "server.ts", "tickets.ts", 1),
		"server.ts":   guideExample(t, "import { addTool, type Program, store }"),
		"tickets.ts": `import { store } from "hyperspanner/program";
import tickets from "./server.ts";
export default () => {
	tickets();
	return store.set("tickets", [{ number: 7, title: "Broken build" }, { number: 8, title: "New logo" }]);
};`,
	})
	serverPart(t, list, guide.ID, wire.ProgramRuns)
	app.allow(two.id, true)
	eventually(t, 10*time.Second, "the guide's tool finds the ticket", func() bool {
		return calls("guide/search", `{"session":"a","arguments":{"text":"build"}}`) == `{"value":[{"number":7,"title":"Broken build"}]}`
	})
	app.allow(two.id, false)
	equal(t, app.call("DELETE", "/api/plugins/guide").StatusCode, http.StatusNoContent)

	// Nobody else can call a tool, or pass for an agent.
	contains(app.callsPart(p, "day", "[]"), "no function “day”")
	equal(t, app.callsPart(p, "search", "[]"), `{"value":"not the tool"}`)
	forged := app.call("POST", "/api/plugins/tickets/server/call", `{"function":"search","args":[{"text":"x"}],"by":{"machine":"x","session":"a"}}`)
	equal(t, forged.refusedWith(), "bad_request")

	// A save during a run does not disturb it. The new version comes once pi starts again.
	done := len(two.textsOf("a", "toolResult")) + 2
	two.sends(app, "a", `bash {"command":"sleep 3"}`+"\nthen {}\nticket_version {}")
	author.saves(p, forAgents(2))
	part(partAllowed)
	eventually(t, 30*time.Second, "the run goes on", func() bool { return len(two.textsOf("a", "toolResult")) == done && two.phase("a") == "idle" })
	equal(t, two.textsOf("a", "toolResult")[done-1], "extension 1")
	two.reloads(app, "a")
	equal(t, tool(two, "a", "ticket_version", "{}"), "extension 2")
	contains(two.gets(app, "a", "/skill:tickets now", "assistant"), "The skill of version 2.")

	// The yes to a commit counts for all its parts, also once the link has ended.
	changes := app.changes(p.ID, "")
	equal(t, strings.Join(changes.Parts, " "), "server machine agent")
	equal(t, app.publishes(p.ID, changes).StatusCode, http.StatusNoContent)
	equal(t, app.call("DELETE", "/api/plugins/"+p.ID+"/link").StatusCode, http.StatusNoContent)
	part(partAllowed)
	two.open(app, "b")
	equal(t, tool(two, "b", "ticket_version", "{}"), "extension 2")
	equal(t, tool(two, "b", ofPlugin+"read", `{"name":"name"}`), "this is two for b")

	// Of a plugin that is off, a new start of pi has nothing. Until then, its tools only say so.
	equal(t, app.call("POST", "/api/plugins/"+p.ID+"/off").StatusCode, http.StatusNoContent)
	contains(tool(two, "b", ofPlugin+"read", `{"name":"name"}`), "There is no such tool any more")
	two.reloads(app, "b")
	contains(tool(two, "b", "ticket_version", "{}"), missing)
	contains(tool(two, "b", ofPlugin+"read", `{"name":"name"}`), missing)
}
