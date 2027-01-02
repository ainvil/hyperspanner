package bundle

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestAgentPart(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"plugin.json":                        `{"name": "Tickets", "api": 2, "agent": "./agent/"}`,
		"shared.ts":                          `export const shared: string = "from the plugin";`,
		"agent/extensions/one.ts":            `import { Type } from "typebox/value"; import { shared } from "../../shared.ts"; import { ten } from "ten"; export default (pi: any) => pi.on(Type, shared, ten);`,
		"agent/extensions/two/index.ts":      `import type { ExtensionAPI } from "@earendil-works/pi-coding-agent"; import help from "./help.ts"; export default (pi: ExtensionAPI) => help(pi);`,
		"agent/extensions/two/help.ts":       `export default (pi: any) => pi.on("two");`,
		"agent/extensions/two/words.txt":     "words",
		"agent/extensions/data/no-entry.txt": "data",
		"agent/skills/tickets/SKILL.md":      "the skill",
		"agent/skills/tickets/find.sh":       "echo found",
		"agent/prompts/triage.md":            "the prompt",
		"agent/skills/.env":                  "TOKEN=secret",
		"agent/package.json":                 `{"type": "module"}`,
		"node_modules/ten/package.json":      `{"main": "index.js"}`,
		"node_modules/ten/index.js":          "module.exports = { ten: 10 };",
	}
	source, b := unpacked(t, folder(t, files))
	if source.Manifest().Agent != "agent" || b.AgentHash == "" || b.Hash != "" || b.ServerHash != "" || b.MachineHash != "" {
		t.Errorf("the build is %+v of %+v", b, source.Manifest())
	}
	built, err := Files(b.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(slices.Sorted(maps.Keys(built)), " "), "extensions/data/no-entry.txt extensions/one.js extensions/two/help.ts extensions/two/index.js extensions/two/words.txt package.json prompts/triage.md skills/tickets/SKILL.md skills/tickets/find.sh"; got != want {
		t.Errorf("the build has %s", got)
	}
	one := string(built["extensions/one.js"])
	for _, want := range []string{`from "typebox/value"`, "from the plugin", "ten: 10"} {
		if !strings.Contains(one, want) {
			t.Errorf("the extension lacks %s:\n%s", want, one)
		}
	}
	if two := string(built["extensions/two/index.js"]); !strings.Contains(two, `pi.on("two")`) {
		t.Errorf("the extension is\n%s", two)
	}

	// Each file counts, also one that is no code.
	again := folder(t, files)
	before := pack(t, again)
	if _, same := unpacked(t, folder(t, files)); same.AgentHash != b.AgentHash {
		t.Error("the same files give another hash")
	}
	save(t, again, map[string]string{"agent/skills/tickets/SKILL.md": "another skill"})
	after := pack(t, again)
	if changed, err := after.Build(); err != nil || changed.AgentHash == b.AgentHash || before.SameCode(after) {
		t.Errorf("another skill gives the same build, or %v", err)
	}
}

// Pi would load only this one, and a plugin does the same.
func TestOneExtensionForAll(t *testing.T) {
	t.Parallel()
	_, b := unpacked(t, folder(t, map[string]string{
		"plugin.json": `{"name": "One", "api": 2, "agent": "agent"}`, "agent/extensions/index.ts": `import "./other.ts"; export default () => {};`,
		"agent/extensions/other.ts": "console.log(1);", "agent/extensions/third/index.ts": "this is no code",
	}))
	built, err := Files(b.Agent)
	if got := strings.Join(slices.Sorted(maps.Keys(built)), " "); err != nil || got != "extensions/index.js extensions/other.ts extensions/third/index.ts" {
		t.Errorf("the build has %s, %v", got, err)
	}
}

func TestBadAgentParts(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no folder":        {map[string]string{"a.txt": ""}, `the "agent" in plugin.json: `},
		"nothing for pi":   {map[string]string{"agent/readme.md": "", "agent/skills": ""}, `the folder "agent" of the agent part has to have files in`},
		"a manifest":       {map[string]string{"agent/package.json": `{"pi": {"skills": ["."]}}`, "agent/skills/a/SKILL.md": ""}, `package.json of the agent part has a "pi"`},
		"an inner one":     {map[string]string{"agent/extensions/a/package.json": `{"pi": {"extensions": ["b.ts"]}}`, "agent/extensions/a/b.ts": ""}, `extensions/a/package.json of the agent part has a "pi"`},
		"two of a name":    {map[string]string{"agent/extensions/a.ts": "", "agent/extensions/a.js": ""}, "the agent part has the extension extensions/a both as"},
		"code with errors": {map[string]string{"agent/extensions/a.ts": "const a = ;"}, "Unexpected \";\"\n\n    agent/extensions/a.ts:1:10:"},
		"no such package":  {map[string]string{"agent/extensions/a.ts": `import "missing"`}, `Could not resolve "missing"`},
	} {
		c.files["plugin.json"] = `{"name": "Bad", "api": 2, "agent": "agent"}`
		if _, _, err := Pack(folder(t, c.files)); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTools(t *testing.T) {
	t.Parallel()
	build := func(tools string) (*Source, *Build, error) {
		_, s, err := Pack(folder(t, map[string]string{
			"plugin.json": `{"name": "Tickets", "api": 2, "server": "s.ts", "tools": ` + tools + `}`, "s.ts": "console.log(1);",
		}))
		if err != nil {
			return nil, nil, err
		}
		b, err := s.Build()
		return s, b, err
	}
	s, b, err := build(`[{"name": "search", "part": "server", "description": "Searches.", "arguments": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]}, "harmless": true},
		{"name": "list_all", "part": "server", "description": "Lists."}]`)
	if err != nil {
		t.Fatal(err)
	}
	tools := s.Manifest().ToolsOf(OfServer)
	if len(tools) != 2 || !tools[0].Harmless || tools[1].Harmless || string(tools[1].Arguments) != `{"type":"object"}` || len(s.Manifest().ToolsOf(OfMachine)) != 0 {
		t.Errorf("the tools are %+v", tools)
	}
	// The person says yes to the hash, and so to what the agent reads.
	_, without, err := build(`[]`)
	_, other, err2 := build(`[{"name": "search", "part": "server", "description": "Searches more."}]`)
	if err != nil || err2 != nil || without.ServerHash == b.ServerHash || other.ServerHash == b.ServerHash || other.ServerHash == without.ServerHash {
		t.Errorf("the hashes are %s, %s and %s; %v, %v", b.ServerHash, without.ServerHash, other.ServerHash, err, err2)
	}

	for tools, want := range map[string]string{
		`{}`: "json: cannot unmarshal object",
		`[{"name": "a", "part": "server", "description": "A", "safe": true}]`:                                 `json: unknown field "safe"`,
		`[{"part": "server", "description": "A"}]`:                                                            `the "name" "" has to have`,
		`[{"name": "a__b", "part": "server", "description": "A"}]`:                                            `the "name" "a__b" has to have`,
		`[{"name": "a_", "part": "server", "description": "A"}]`:                                              `the "name" "a_" has to have`,
		`[{"name": "a", "part": "server", "description": "A"}, {"name": "a", "part": "server"}]`:              `"a" is there twice`,
		`[{"name": "a", "part": "app", "description": "A"}]`:                                                  `the "part" of "a" has to be`,
		`[{"name": "a", "part": "machine", "description": "A"}]`:                                              `"a" is of the part "machine", which the plugin lacks`,
		`[{"name": "a", "part": "server", "description": " "}]`:                                               `"a" needs a "description"`,
		`[{"name": "a", "part": "server", "description": "A", "arguments": {"type": "string"}}]`:              `the "arguments" of "a": they have to be a JSON schema`,
		`[{"name": "a", "part": "server", "description": "A", "arguments": {"type": "object", "$ref": "x"}}]`: `the "arguments" of "a": `,
	} {
		if _, _, err := build(tools); err == nil || !strings.HasPrefix(err.Error(), `the "tools" in plugin.json: `+want) {
			t.Errorf("%s: %v", tools, err)
		}
	}
	_, _, err = Pack(folder(t, map[string]string{"s.ts": "", "plugin.json": `{"name": "A", "api": 2, "machine": "s.ts", "tools": [{"name": "a", "part": "machine", "description": "A", "harmless": true}]}`}))
	if err == nil || !strings.Contains(err.Error(), "only a tool of the server part") {
		t.Errorf("a harmless tool of the machine part: %v", err)
	}
}
