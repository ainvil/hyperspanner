package bundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/google/jsonschema-go/jsonschema"
)

// The part of a plugin for the agent is a folder with the layout of a package for pi: `extensions`, `skills` and `prompts`.
// Its build is the same folder, in which each extension is one file with all that it imports.

// agentPart is an extension. Pi loads it with its own loader, which provides a `require`, and with the packages that it brings itself.
var agentPart = part{
	platform: api.PlatformNode,
	engines:  nodePart.engines,
	modules: []string{
		"@earendil-works/pi-coding-agent", "@earendil-works/pi-agent-core", "@earendil-works/pi-ai", "@earendil-works/pi-tui", "typebox",
		// Their names before.
		"@mariozechner/pi-coding-agent", "@mariozechner/pi-agent-core", "@mariozechner/pi-ai", "@mariozechner/pi-tui", "@sinclair/typebox",
	},
}

// extensions is the folder with the code of an agent part.
const extensions = "extensions"

// buildAgent returns an archive with what pi loads, and also the files and the packages that the extensions used.
func buildAgent(dir, folder string) (_ []byte, used []string, imports []bare, err error) {
	if _, err := inFolder(dir, filepath.Join(dir, filepath.FromSlash(folder))); err != nil {
		return nil, nil, nil, fmt.Errorf(`the "agent" in plugin.json: %w`, err)
	}
	root := filepath.Join(dir, filepath.FromSlash(folder))
	names, err := ownFiles(root)
	if err != nil {
		return nil, nil, nil, err
	}
	files := map[string][]byte{}
	for _, name := range names {
		if files[name], err = readFile(root, name); err != nil {
			return nil, nil, nil, err
		}
	}
	if !slices.ContainsFunc(names, func(name string) bool {
		top, _, in := strings.Cut(name, "/")
		return in && (top == extensions || top == "skills" || top == "prompts")
	}) {
		return nil, nil, nil, fmt.Errorf("the folder %q of the agent part has to have files in %q, %q or %q", folder, extensions, "skills", "prompts")
	}
	if err := checkPackageFiles(files); err != nil {
		return nil, nil, nil, err
	}
	entries, err := entriesOf(names)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, entry := range entries {
		code, ofThis, packages, err := run(dir, path.Join(folder, entry), agentPart)
		imports = append(imports, packages...)
		if err != nil {
			return nil, nil, imports, err
		}
		used = append(used, ofThis...)
		delete(files, entry)
		files[strings.TrimSuffix(entry, path.Ext(entry))+".js"] = code
	}
	if err := checkPaths(files); err != nil {
		return nil, nil, imports, err
	}
	packed := archive(files)
	if len(packed) > MaxBytes {
		return nil, nil, imports, fmt.Errorf("the built agent part has more than %d MiB", MaxBytes>>20)
	}
	return packed, used, imports, nil
}

// checkPackageFiles refuses a package.json that tells pi to load something else than the folders with the usual names.
func checkPackageFiles(files map[string][]byte) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		inExtensions := strings.HasPrefix(name, extensions+"/") && strings.Count(name, "/") <= 2
		if path.Base(name) != "package.json" || name != "package.json" && !inExtensions {
			continue
		}
		var q struct{ Pi json.RawMessage }
		if err := json.Unmarshal(files[name], &q); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if q.Pi != nil {
			return fmt.Errorf(`%s of the agent part has a "pi", which a plugin cannot use. Put the files into the folders "extensions", "skills" and "prompts" instead`, name)
		}
	}
	return nil
}

// entriesOf returns the files that pi would load as extensions, by the rules of pi for such a folder.
func entriesOf(names []string) ([]string, error) {
	index := func(dir string) string {
		for _, name := range []string{"index.ts", "index.js"} {
			if file := path.Join(dir, name); slices.Contains(names, file) {
				return file
			}
		}
		return ""
	}
	if all := index(extensions); all != "" {
		return []string{all}, nil
	}
	var entries []string
	for _, name := range names {
		below, ok := strings.CutPrefix(name, extensions+"/")
		if !ok {
			continue
		}
		if folder, _, in := strings.Cut(below, "/"); in {
			if entry := index(path.Join(extensions, folder)); entry != "" && !slices.Contains(entries, entry) {
				entries = append(entries, entry)
			}
			continue
		}
		if ext := path.Ext(name); ext == ".ts" || ext == ".js" {
			if ext == ".ts" && slices.Contains(names, strings.TrimSuffix(name, ext)+".js") {
				return nil, fmt.Errorf("the agent part has the extension %s both as .ts and as .js", strings.TrimSuffix(name, ext))
			}
			entries = append(entries, name)
		}
	}
	return entries, nil
}

// Tool is a tool for the agent, which a function of the plugin's server part or machine part answers.
type Tool struct {
	Name        string `json:"name"`
	Part        string `json:"part"` // OfServer or OfMachine
	Description string `json:"description"`
	// Arguments is a JSON schema for an object.
	Arguments json.RawMessage `json:"arguments"`
	// Harmless lets an agent use a tool of the server part also on a machine that may not reach the others.
	Harmless bool `json:"harmless,omitempty"`
}

// The parts that can have tools.
const (
	OfServer  = "server"
	OfMachine = "machine"
)

// ToolsOf returns the tools of one part.
func (m Manifest) ToolsOf(part string) []Tool {
	var tools []Tool
	for _, t := range m.Tools {
		if t.Part == part {
			tools = append(tools, t)
		}
	}
	return tools
}

// Two underscores part the names of the plugin and the tool (runner/internal/runner/plugintools.go).
var toolName = regexp.MustCompile(`^[A-Za-z0-9](?:_?[A-Za-z0-9-])*$`)

const (
	maxToolName  = 40
	maxToolText  = 4 << 10  // the description
	maxArguments = 32 << 10 // the schema
	maxTools     = 50
)

func readTools(text json.RawMessage, m Manifest) ([]Tool, error) {
	if text == nil {
		return nil, nil
	}
	wrong := func(format string, args ...any) ([]Tool, error) {
		return nil, fmt.Errorf(`the "tools" in plugin.json: `+format, args...)
	}
	var tools []Tool
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&tools); err != nil {
		return wrong("%w", err)
	}
	if len(tools) > maxTools {
		return wrong("a plugin can have at most %d", maxTools)
	}
	seen := map[string]bool{}
	for i := range tools {
		t := &tools[i]
		if len(t.Name) > maxToolName || !toolName.MatchString(t.Name) {
			return wrong(`the "name" %q has to have 1 to %d letters, digits, - and single _ between them`, t.Name, maxToolName)
		}
		if seen[t.Name] {
			return wrong("%q is there twice", t.Name)
		}
		seen[t.Name] = true
		if t.Part != OfServer && t.Part != OfMachine {
			return wrong(`the "part" of %q has to be %q or %q`, t.Name, OfServer, OfMachine)
		}
		if t.Part == OfServer && m.Server == "" || t.Part == OfMachine && m.Machine == "" {
			return wrong("%q is of the part %q, which the plugin lacks", t.Name, t.Part)
		}
		if t.Harmless && t.Part != OfServer {
			return wrong(`only a tool of the server part can be "harmless", and %q is not one`, t.Name)
		}
		if strings.TrimSpace(t.Description) == "" || len(t.Description) > maxToolText || strings.Contains(t.Description, "\x00") {
			return wrong(`%q needs a "description" of at most %d KiB, by which the agent knows when to use it`, t.Name, maxToolText>>10)
		}
		if t.Arguments == nil {
			t.Arguments = json.RawMessage(`{"type":"object"}`)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, t.Arguments); err != nil {
			return wrong("%w", err)
		}
		t.Arguments = compact.Bytes()
		if len(t.Arguments) > maxArguments {
			return wrong(`the "arguments" of %q have more than %d KiB`, t.Name, maxArguments>>10)
		}
		if _, err := t.checks(); err != nil {
			return wrong(`the "arguments" of %q: %w`, t.Name, err)
		}
	}
	return tools, nil
}

func (t Tool) checks() (*jsonschema.Resolved, error) {
	var schema *jsonschema.Schema
	if err := json.Unmarshal(t.Arguments, &schema); err != nil {
		return nil, err
	}
	if schema == nil || schema.Type != "object" {
		return nil, errors.New(`they have to be a JSON schema with "type": "object"`)
	}
	return schema.Resolve(nil)
}

// Check says what is wrong with the arguments of a call.
func (t Tool) Check(arguments json.RawMessage) error {
	checks, err := t.checks()
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(arguments, &value); err != nil {
		return err
	}
	return checks.Validate(value)
}
