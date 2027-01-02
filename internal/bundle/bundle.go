// Package bundle packs the source of a plugin into an archive, and builds a plugin from such an archive alone.
// The runner packs the folders that are linked on its machine, and the server builds what it gets.
package bundle

import (
	"archive/tar"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// APIVersion is the version of the plugin API that a plugin.json names.
const APIVersion = 2

// MaxBytes is how long an archive can be.
const MaxBytes = 16 << 20

// maxName is how long the path of a file in an archive can be, in bytes.
const maxName = 1000

// ManifestFile is the file that makes a folder a plugin.
const ManifestFile = "plugin.json"

// packages is the folder in which npm installs packages.
const packages = "node_modules"

// part says how esbuild builds a part of a plugin.
type part struct {
	platform api.Platform
	engines  []api.Engine
	modules  []string // what the part gets from the program that runs it, and not from its build
	banner   string   // the first line of the build
}

var (
	appPart = part{platform: api.PlatformBrowser, modules: []string{"react", "react/jsx-runtime", "hyperspanner"}}
	// The server part and the machine part. An ES module has no `require`, with which many packages for Node load Node's own modules.
	nodePart = part{
		platform: api.PlatformNode,
		engines:  []api.Engine{{Name: api.EngineNode, Version: "24"}},
		modules:  []string{"hyperspanner/program"},
		banner:   `import { createRequire as hyperspannerRequire } from "node:module"; const require = hyperspannerRequire(import.meta.url);`,
	}
)

// has says whether an import is of one of the part's modules, or of a file in one, as esbuild takes them too.
func (p part) has(imported string) bool {
	return slices.ContainsFunc(p.modules, func(module string) bool {
		return imported == module || strings.HasPrefix(imported, module+"/")
	})
}

// Manifest is what plugin.json says.
type Manifest struct {
	Name        string
	API         int
	Description string
	// The paths of the files with the entry functions of the parts. A part that the plugin lacks is empty.
	App, Server, Machine string
	// Agent is the folder of the part for the agent (agent.go), or empty.
	Agent string
	Tools []Tool
}

// readManifest also returns the plugin's name with an error, if it could read that.
func readManifest(text []byte) (m Manifest, err error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(text, &fields); err != nil {
		return m, fmt.Errorf("plugin.json: %w", err)
	}
	read := func(field string, to any) error {
		value, ok := fields[field]
		delete(fields, field)
		if !ok {
			return nil
		}
		if err := json.Unmarshal(value, to); err != nil {
			return fmt.Errorf("the %q in plugin.json: %w", field, err)
		}
		return nil
	}
	var name string
	if err := read("name", &name); err != nil {
		return m, err
	}
	if name == "" {
		return m, errors.New(`plugin.json has no "name"`)
	}
	if !wire.ValidName(name) {
		return m, errors.New(`the "name" in plugin.json has to have at most 100 characters, and no invisible ones`)
	}
	m.Name = name
	if err := cmp.Or(read("api", &m.API), read("description", &m.Description), read("app", &m.App), read("server", &m.Server), read("machine", &m.Machine), read("agent", &m.Agent)); err != nil {
		return m, err
	}
	if m.API != APIVersion {
		return m, fmt.Errorf(`the "api" in plugin.json has to be %d, the version of the plugin API`, APIVersion)
	}
	tools := fields["tools"]
	delete(fields, "tools")
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		return m, fmt.Errorf("plugin.json has a field %q, which this version of Hyperspanner does not know", field)
	}
	if m.App == "" && m.Server == "" && m.Machine == "" && m.Agent == "" {
		return m, errors.New(`plugin.json names no part, such as "app": the file with the entry function, as in "index.tsx"`)
	}
	for _, part := range []struct {
		field string
		path  *string
		is    string
	}{
		{"app", &m.App, `file in the plugin's folder, as in "index.tsx"`},
		{"server", &m.Server, `file in the plugin's folder, as in "index.tsx"`},
		{"machine", &m.Machine, `file in the plugin's folder, as in "index.tsx"`},
		{"agent", &m.Agent, `folder in the plugin's folder, as in "agent"`},
	} {
		if *part.path == "" {
			continue
		}
		*part.path = strings.TrimPrefix(*part.path, "./")
		if part.field == "agent" {
			*part.path = strings.TrimSuffix(*part.path, "/")
		}
		if !fs.ValidPath(*part.path) || *part.path == "." || strings.Contains(*part.path, "*") { // esbuild takes a * for any text
			return m, fmt.Errorf(`the %q in plugin.json has to be the path of a %s`, part.field, part.is)
		}
	}
	m.Tools, err = readTools(tools, m)
	return m, err
}

// Source is the content of an archive: the plugin's own files and those of the npm packages that it uses, by their paths.
type Source struct {
	files    map[string][]byte
	manifest Manifest
	code     [sha256.Size]byte // the hash of what Pack built
}

// SameCode says whether the parts would notice a difference between two sources from Pack.
func (s *Source) SameCode(other *Source) bool {
	return s.code == other.code && reflect.DeepEqual(s.manifest, other.manifest)
}

// Archive returns the same bytes for the same content.
func (s *Source) Archive() []byte { return archive(s.files) }

func archive(files map[string][]byte) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		// Writes to a buffer do not fail, and Pack and Read let no other name through that tar refuses.
		w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(files[name])), Mode: 0o644})
		w.Write(files[name])
	}
	w.Close()
	return out.Bytes()
}

// Hash names the content, whatever the archive around it looks like.
func (s *Source) Hash() string {
	hash := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(s.files)) {
		fmt.Fprintf(hash, "%q %d\n", name, len(s.files[name]))
		hash.Write(s.files[name])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// Manifest returns what the source's plugin.json says.
func (s *Source) Manifest() Manifest { return s.manifest }

// OwnFiles returns the plugin's own files by their paths, without those of its packages.
func (s *Source) OwnFiles() map[string][]byte {
	own := map[string][]byte{}
	for name, text := range s.files {
		if !slices.ContainsFunc(strings.Split(name, "/"), Skips) {
			own[name] = text
		}
	}
	return own
}

// Read reads an archive, which can come from anybody. It refuses all that is not a file in the plugin's own folder.
func Read(archive []byte) (*Source, error) {
	files, err := Files(archive)
	if err != nil {
		return nil, err
	}
	return New(files)
}

// Files returns what an archive holds, by their valid paths, under the same condition.
func Files(archive []byte) (map[string][]byte, error) {
	if len(archive) > MaxBytes {
		return nil, errTooLarge
	}
	files := map[string][]byte{}
	room := int64(MaxBytes)
	for r := tar.NewReader(bytes.NewReader(archive)); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the archive is damaged: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("the archive has %q, which is not a file", h.Name)
		}
		if !fs.ValidPath(h.Name) || h.Name == "." {
			return nil, fmt.Errorf("the archive has the file %q, whose path is not one in the plugin's folder", h.Name)
		}
		if _, twice := files[h.Name]; twice {
			return nil, fmt.Errorf("the archive has the file %q twice", h.Name)
		}
		if room -= h.Size; room < 0 { // a file with holes can be longer than its archive
			return nil, errTooLarge
		}
		if files[h.Name], err = io.ReadAll(r); err != nil {
			return nil, fmt.Errorf("the archive is damaged: %w", err)
		}
	}
	return files, checkPaths(files)
}

// New makes a source of these files, by their valid paths in the plugin's folder.
func New(files map[string][]byte) (*Source, error) {
	if err := checkPaths(files); err != nil {
		return nil, err
	}
	text, ok := files[ManifestFile]
	if !ok {
		return nil, errors.New("the source has no plugin.json")
	}
	m, err := readManifest(text)
	if err != nil {
		return nil, err
	}
	return &Source{files: files, manifest: m}, nil
}

// checkPaths refuses files that no folder can hold together.
func checkPaths(files map[string][]byte) error {
	for name := range files {
		if len(name) > maxName {
			return errLongName(name)
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, both := files[dir]; both {
				return fmt.Errorf("the source has %q as a file and as a folder", dir)
			}
		}
	}
	return nil
}

func errLongName(name string) error {
	return fmt.Errorf("the path of a file in the plugin's folder has more than %d bytes: %s…", maxName, strings.ToValidUTF8(name[:100], ""))
}

var errTooLarge = fmt.Errorf("the plugin's source has more than %d MiB, which is the most that the server takes", MaxBytes>>20)

// Build is a built plugin.
type Build struct {
	// Hash names all that the app loads anew for: the code, and also the name and the API's version.
	// Hash and App are empty if the plugin has no part for the app.
	Hash string
	App  []byte // an ES module
	// ServerHash and MachineHash name the code of these two parts, with the tools that each has. Hash and code are empty if there is no such part.
	ServerHash  string
	Server      []byte // an ES module for Node
	MachineHash string
	Machine     []byte // the same
	AgentHash   string
	Agent       []byte // an archive with the folder that pi loads, which Files reads
}

// Build builds the plugin from nothing but the source: the same source gives the same build on any computer.
// An error in the source is a *SourceError. Any other one is a fault of this computer.
func (s *Source) Build() (*Build, error) {
	return s.build(func(dir string) (codes, error) {
		code, _, _, err := runParts(dir, s.manifest)
		return code, err
	})
}

// running is held while esbuild runs, since it needs much memory for a large plugin.
var running sync.Mutex

func (s *Source) build(run func(dir string) (codes, error)) (*Build, error) {
	dir, err := os.MkdirTemp("", "hyperspanner-plugin-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return nil, err
	}
	for name, text := range s.files {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(file, text, 0o600); err != nil {
			return nil, err
		}
	}
	code, err := run(dir)
	var mine *fault
	if errors.As(err, &mine) {
		return nil, mine.error
	}
	if err != nil {
		return nil, &SourceError{err}
	}
	b := &Build{App: code.app, Server: code.server, Machine: code.machine, Agent: code.agent, AgentHash: hashOf(code.agent),
		ServerHash: hashOf(code.server, s.manifest.ToolsOf(OfServer)...), MachineHash: hashOf(code.machine, s.manifest.ToolsOf(OfMachine)...)}
	if b.App != nil {
		hash := sha256.New()
		fmt.Fprintf(hash, "%q %d\n", s.manifest.Name, s.manifest.API)
		hash.Write(b.App)
		b.Hash = hex.EncodeToString(hash.Sum(nil))[:16]
	}
	return b, nil
}

// hashOf names the code of a part with its tools, and is empty if there is no such part.
// The person's yes is to this hash, and so covers what the agent reads about the tools.
func hashOf(code []byte, tools ...Tool) string {
	if code == nil {
		return ""
	}
	hash := sha256.New()
	hash.Write(code)
	if len(tools) > 0 {
		text, err := json.Marshal(tools)
		if err != nil {
			panic(err) // readTools has read them from JSON
		}
		hash.Write(text)
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

// fault is an error of this computer or of the registry, and not of the source.
type fault struct{ error }

// SourceError says what is wrong with a plugin's source, for its author.
type SourceError struct{ Err error }

func (e *SourceError) Error() string { return e.Err.Error() }
func (e *SourceError) Unwrap() error { return e.Err }

// bare is an import of a package by its name, in a file of the folder from.
type bare struct{ name, from string }

// codes has the built parts of a plugin. A part that it lacks is nil.
type codes struct{ app, server, machine, agent []byte }

// runParts builds the parts that the manifest names, and also returns the files and the packages that they used.
// The packages come with an error too.
func runParts(dir string, m Manifest) (built codes, used []string, imports []bare, err error) {
	for _, one := range []struct {
		entry string
		part  part
		code  *[]byte
	}{{m.App, appPart, &built.app}, {m.Server, nodePart, &built.server}, {m.Machine, nodePart, &built.machine}} {
		if one.entry == "" {
			continue
		}
		code, files, packages, err := run(dir, one.entry, one.part)
		imports = append(imports, packages...)
		if err != nil {
			return codes{}, nil, imports, err
		}
		*one.code, used = code, append(used, files...)
	}
	if m.Agent != "" {
		code, files, packages, err := buildAgent(dir, m.Agent)
		imports = append(imports, packages...)
		if err != nil {
			return codes{}, nil, imports, err
		}
		built.agent, used = code, append(used, files...)
	}
	return built, used, imports, nil
}

// run builds one part in the folder, and also returns the files and the packages that it used.
// The packages come with an error too.
func run(dir, entry string, p part) (code []byte, used []string, imports []bare, err error) {
	running.Lock()
	defer running.Unlock()
	var mu sync.Mutex
	// Esbuild asks before it reads a file of code, whatever way the import has led there.
	guard := api.Plugin{Name: "guard", Setup: func(b api.PluginBuild) {
		b.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: "file"}, func(f api.OnLoadArgs) (api.OnLoadResult, error) {
			name, err := inFolder(dir, f.Path)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			if err := checkPatterns(f.Path, name); err != nil {
				return api.OnLoadResult{}, err
			}
			mu.Lock()
			defer mu.Unlock()
			used = append(used, name)
			return api.OnLoadResult{}, nil // esbuild reads it
		})
		b.OnResolve(api.OnResolveOptions{Filter: "^[^./#]"}, func(i api.OnResolveArgs) (api.OnResolveResult, error) {
			mu.Lock()
			defer mu.Unlock()
			if !p.has(i.Path) {
				imports = append(imports, bare{i.Path, i.ResolveDir})
			}
			return api.OnResolveResult{}, nil // esbuild looks for it
		})
	}}
	result := api.Build(api.BuildOptions{
		AbsWorkingDir: dir,
		EntryPoints:   []string{"./" + entry},
		Outdir:        dir, // nothing is written
		Bundle:        true,
		Format:        api.FormatESModule,
		Platform:      p.platform,
		Target:        api.ESNext,
		Engines:       p.engines,
		Banner:        map[string]string{"js": p.banner},
		JSX:           api.JSXAutomatic,
		External:      p.modules,
		Loader:        map[string]api.Loader{".css": api.LoaderText},
		// A link leads to a file that the source does not hold, so the guard has to see the link and not that file.
		PreserveSymlinks: true,
		// Without this, esbuild reads each tsconfig.json, which can name files anywhere.
		TsconfigRaw: "{}",
		Plugins:     []api.Plugin{guard},
		LogLevel:    api.LogLevelSilent,
		LogLimit:    5,
	})
	if len(result.Errors) > 0 {
		for i := range result.Errors {
			result.Errors[i].PluginName = "" // the person would take it for the name of a plugin of theirs
		}
		messages := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		text := strings.ReplaceAll(strings.Join(messages, ""), "✘ [ERROR] ", "")
		return nil, nil, imports, errors.New(strings.TrimSpace(text))
	}
	return result.OutputFiles[0].Contents, used, imports, nil
}

// For an import such as import(`./lang/${name}.js`), esbuild lists all files that fit, before it asks the guard for any.
// With a .. in the pattern, it would go through folders outside of the plugin's.
// The expressions look at the code as esbuild prints it, with each constant in its place.
var (
	// The argument of an import that begins with a text that can lead to a relative path.
	relative = regexp.MustCompile("\\b(?:import|require)(?:\\.\\w+)?\\((?:\\s|\\(|/\\*(?s:.*?)\\*/|//.*\\n)*([\"'`](?:[.\"'`]|\\$\\{))")
	// An import of one file.
	single = regexp.MustCompile("^(?:\"(?:[^\"\\\\\\n]|\\\\.)*\"|'(?:[^'\\\\\\n]|\\\\.)*'|`(?:[^`\\\\$]|\\\\.)*`)\\s*[,)]")
	// A pattern for files below the folder of the code: texts without a .., and names of variables.
	below = regexp.MustCompile("^(?:`\\./(?:" + plain + "|\\$\\{[\\w$.]+\\})*`|\"\\./" + plain + "*\"(?:\\s*\\+\\s*(?:[a-zA-Z_$][\\w$.]*|\"" + plain + "*\"))*)\\s*[,)]")
)

// plain is a part of a text that has no two dots in a row, also not with the part after it.
const plain = `(?:\.?[\w/@-])`

// loaders are for the files that esbuild reads as code.
var loaders = map[string]api.Loader{
	".js": api.LoaderJS, ".mjs": api.LoaderJS, ".cjs": api.LoaderJS, ".jsx": api.LoaderJSX,
	".ts": api.LoaderTS, ".mts": api.LoaderTS, ".cts": api.LoaderTS, ".tsx": api.LoaderTSX,
}

// checkPatterns refuses a file of code whose imports could have esbuild look outside of the folder.
func checkPatterns(file, name string) error {
	loader, ok := loaders[path.Ext(name)]
	if !ok {
		return nil
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	// If this fails, then so does the build, which says why.
	code := api.Transform(string(text), api.TransformOptions{Loader: loader, JSX: api.JSXPreserve, TsconfigRaw: "{}", LogLevel: api.LogLevelSilent}).Code
	for _, at := range relative.FindAllSubmatchIndex(code, -1) {
		if argument := code[at[2]:]; !single.Match(argument) && !below.Match(argument) {
			line, _, _ := strings.Cut(string(code[at[0]:]), "\n")
			return fmt.Errorf("%s has an import whose path is put together in a way that a plugin cannot use: %s\nA plugin can only use a pattern for files below the folder of its code, as in import(`./lang/${name}.js`)", name, strings.ToValidUTF8(line[:min(len(line), 200)], ""))
		}
	}
	return nil
}

// inFolder returns the path of a file that the build needs, from the plugin's folder on, if the source can hold that file.
func inFolder(dir, file string) (string, error) {
	rel, err := filepath.Rel(dir, file)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside of the plugin's folder. A plugin can only use files in its folder", file)
	}
	name := filepath.ToSlash(rel)
	if path.Ext(name) == ".node" {
		return "", fmt.Errorf("%s is native code, which a plugin cannot use", name)
	}
	at, inPackages := "", false
	for part := range strings.SplitSeq(name, "/") {
		at = path.Join(at, part)
		inPackages = inPackages || part == packages
		if !inPackages && strings.HasPrefix(part, ".") {
			return "", fmt.Errorf("the name of %s begins with a dot. A plugin's source does not hold such files, since they can have secrets", at)
		}
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(at))); err != nil {
			return "", err
		} else if info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a link. A plugin's source does not hold what a link leads to, so copy it into the folder", at)
		}
	}
	return name, nil
}

// Pack reads the source of the plugin in a folder. The name of the plugin also comes with an error, if Pack could read it.
// An error can also say that the plugin cannot be built, which Pack tries in order to find the packages that it uses.
func Pack(dir string) (name string, _ *Source, _ error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	_, err = inFolder(dir, filepath.Join(dir, ManifestFile))
	var text []byte
	if err == nil {
		text, err = readFile(dir, ManifestFile)
	}
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(dir, "mod.json")); err == nil {
			return "", nil, errors.New(`the folder has a mod.json, in place of which it now needs a plugin.json, as in {"name": "Clock", "api": 2, "app": "index.tsx"}`)
		}
		return "", nil, errors.New("the folder has no plugin.json")
	}
	if err != nil {
		return "", nil, err
	}
	m, err := readManifest(text)
	if err != nil {
		return m.Name, nil, err
	}
	built, used, imports, err := runParts(dir, m)
	if err != nil {
		return m.Name, nil, err
	}
	names, err := ownFiles(dir)
	if err != nil {
		return m.Name, nil, err
	}
	ofPackages, err := packageFiles(dir, used, imports)
	if err != nil {
		return m.Name, nil, err
	}
	s := &Source{files: map[string][]byte{ManifestFile: text}, manifest: m}
	all := sha256.New()
	for _, code := range [][]byte{built.app, built.server, built.machine, built.agent} {
		fmt.Fprintf(all, "%d\n", len(code))
		all.Write(code)
	}
	s.code = [sha256.Size]byte(all.Sum(nil))
	room := MaxBytes
	for _, name := range slices.Concat(names, ofPackages) {
		if name == ManifestFile {
			continue
		}
		if len(name) > maxName {
			return m.Name, nil, errLongName(name)
		}
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed just now
		}
		if err != nil {
			return m.Name, nil, err
		}
		if room -= int(min(info.Size(), MaxBytes+1)); room < 0 {
			return m.Name, nil, fmt.Errorf("%w. It holds all files of the folder whose names do not begin with a dot, such as %s", errTooLarge, name)
		}
		text, err := readFile(dir, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return m.Name, nil, err
		}
		s.files[name] = text
	}
	if len(s.Archive()) > MaxBytes { // with the names
		return m.Name, nil, errTooLarge
	}
	return m.Name, s, nil
}

func readFile(dir, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
}

// Skips says whether a file or folder is none of a plugin's own code.
// Editors keep their temporary files under names with a dot, and such a file can hold a secret.
func Skips(name string) bool {
	return strings.HasPrefix(name, ".") || name == packages
}

// ownFiles lists the files of the folder that are not of a package. It leaves out links, pipes and the like.
func ownFiles(dir string) (names []string, err error) {
	return find(dir, ".", func(name string, d fs.DirEntry) bool { return d.Type().IsRegular() }, Skips)
}

// packageFiles adds what esbuild reads of the packages besides their code: each package.json.
// One in a folder below the package can say where the code for an import of that folder is, so all of them count.
// Those of an imported package count too if none of its own files is used, since its package.json can name one elsewhere.
func packageFiles(dir string, used []string, imports []bare) (names []string, err error) {
	roots := map[string]bool{}
	for _, name := range used {
		parts := strings.Split(name, "/")
		for i, part := range parts {
			if part != packages || i+2 >= len(parts) {
				continue
			}
			end := i + 2
			if strings.HasPrefix(parts[i+1], "@") && end+1 < len(parts) {
				end++
			}
			roots[strings.Join(parts[:end], "/")] = true
		}
		if slices.Contains(parts, packages) {
			names = append(names, name)
		}
	}
	for _, i := range imports {
		name := packageOf(i.name)
		from, err := filepath.Rel(dir, i.from)
		if err != nil || !filepath.IsLocal(from) || !fs.ValidPath(name) {
			continue
		}
		for at := filepath.ToSlash(from); ; at = path.Dir(at) {
			root := path.Join(at, packages, name)
			if _, err := inFolder(dir, filepath.Join(dir, filepath.FromSlash(root))); err == nil {
				roots[root] = true
			}
			if at == "." {
				break
			}
		}
	}
	for root := range roots {
		found, err := find(dir, root,
			func(name string, d fs.DirEntry) bool {
				return d.Type().IsRegular() && path.Base(name) == "package.json"
			},
			func(name string) bool { return name == packages }) // the packages in there are roots too, if they are used
		if err != nil {
			return nil, err
		}
		names = append(names, found...)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// find lists the files below root that takes picks, by their paths from dir on.
func find(dir, root string, takes func(name string, d fs.DirEntry) bool, skips func(base string) bool) (names []string, err error) {
	err = fs.WalkDir(os.DirFS(dir), root, func(name string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed just now
		}
		if err != nil {
			return err
		}
		if name != root && skips(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if takes(name, d) {
			names = append(names, name)
		}
		return nil
	})
	return names, err
}
