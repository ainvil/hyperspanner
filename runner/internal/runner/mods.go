package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/evanw/esbuild/pkg/api"
)

// modsInterval is how often the runner looks for changes in the mods while an app is connected.
// It builds a mod once two looks in a row found the same, so that it does not build files that are half saved.
// After maxLooks it builds one whose files never rest, such as because a program writes a log there.
const (
	modsInterval = 250 * time.Millisecond
	maxLooks     = 8
)

const (
	modPieceBytes = 256 * 1024 // so that a large mod does not hold up a streamed answer
	maxModBytes   = 16 * 1024 * 1024
)

// modules are what a mod gets from the app and not from its build.
var modules = []string{"react", "react/jsx-runtime", "hyperspanner"}

// mods holds the mods in ~/.config/hyperspanner/mods, by the names of their folders.
type mods struct {
	dir   string
	saved string // the folder with the last build of each mod, for a runner that starts when a mod is broken

	refreshing sync.Mutex // held while the list is made; it guards seen
	seen       map[string]look

	mu   sync.Mutex // guards what follows
	all  map[string]mod
	list []byte // the record `mods`, or nil until the runner has looked at each mod
	// counts the changes of list
	version int
}

// look is what the runner found in a mod's folder, and how many looks in a row found something else each time.
type look struct {
	files string
	looks int
}

// mod is what the runner knows of one: the last build that worked, and why the current files have none.
type mod struct {
	files string // the fingerprint of the files that were built last
	build *build
	name  string
	err   string
}

type build struct {
	Name string `json:"name"`
	API  int    `json:"api"`
	Hash string `json:"hash"`
	Code []byte `json:"code"`
}

// modEntry is a mod as the apps see it.
type modEntry struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	API   int     `json:"api"`
	Hash  *string `json:"hash"`
	Error *string `json:"error"`
}

func newMods(stateDir string) (*mods, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return &mods{
		dir:   filepath.Join(home, ".config", "hyperspanner", "mods"),
		saved: filepath.Join(stateDir, "mods"),
		seen:  map[string]look{},
		all:   map[string]mod{},
	}, nil
}

// refresh builds the mods whose files have changed.
// It returns whether the list is another one now.
func (m *mods) refresh() bool {
	m.refreshing.Lock()
	defer m.refreshing.Unlock()
	folders, err := m.folders()
	if err != nil {
		log.Printf("could not read the mods: %v", err)
		return false
	}
	seen := map[string]look{}
	settled := true
	next := map[string]mod{}
	for _, id := range folders {
		dir := filepath.Join(m.dir, id)
		known, ok := m.all[id]
		files, err := fingerprint(dir)
		if err != nil {
			files = err.Error()
		}
		seen[id] = look{files: files}
		last := m.seen[id]
		switch {
		case ok && known.files == files:
			next[id] = known
		case last.files != files && last.looks < maxLooks:
			seen[id] = look{files, last.looks + 1}
			settled = false
			if ok {
				next[id] = known
			}
		default:
			next[id] = m.rebuild(id, dir, files, known)
		}
	}
	m.seen = seen
	if m.list == nil {
		if !settled {
			return false // a list without these mods would tell the app to remove them
		}
		m.removeSaved(next)
	}
	for id := range m.all {
		if _, ok := next[id]; !ok {
			os.Remove(m.savedPath(id))
		}
	}
	entries := []modEntry{} // in the order of the folders' names
	for _, id := range folders {
		if mod, ok := next[id]; ok {
			entries = append(entries, mod.entry(id))
		}
	}
	list := record(map[string]any{"t": "mods", "mods": entries})
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all = next
	if string(m.list) == string(list) {
		return false
	}
	m.list = list
	m.version++
	return true
}

func (m mod) entry(id string) modEntry {
	e := modEntry{ID: id, Name: m.name}
	if m.build != nil {
		e.API, e.Hash = m.build.API, &m.build.Hash
	}
	if m.err != "" {
		e.Error = &m.err
	}
	return e
}

// folders returns the names of the mods' folders, sorted.
// Links to folders count too.
func (m *mods) folders() ([]string, error) {
	entries, err := os.ReadDir(m.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, e := range entries {
		if skipped(e.Name()) {
			continue
		}
		if info, err := os.Stat(filepath.Join(m.dir, e.Name())); err == nil && info.IsDir() {
			folders = append(folders, e.Name())
		}
	}
	return folders, nil
}

// skipped says whether a file or folder is none of a mod's own code.
// Editors keep their temporary files under names with a dot.
func skipped(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

// fingerprint changes with each saved change to the folder's files.
func fingerprint(dir string) (string, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed just now
			}
			return err
		}
		if path != dir && skipped(d.Name()) {
			if !d.IsDir() {
				return nil
			}
			if d.Name() == "node_modules" { // npm changes the folder's time with each installation
				if info, err := d.Info(); err == nil {
					fmt.Fprintf(hash, "%q %d\n", path, info.ModTime().UnixNano())
				}
			}
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(hash, "%q %d %d\n", path, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return string(hash.Sum(nil)), err
}

// rebuild builds a mod.
// If that fails, the last build stays.
func (m *mods) rebuild(id, dir, files string, known mod) mod {
	name, b, err := buildMod(dir)
	if err == nil {
		if text, err := json.Marshal(b); err != nil {
			log.Printf("could not keep the build of the mod %q: %v", id, err)
		} else if err := writeFile(m.savedPath(id), text); err != nil {
			log.Printf("could not keep the build of the mod %q: %v", id, err)
		}
		return mod{files: files, build: b, name: name}
	}
	log.Printf("could not build the mod %q: %v", id, err)
	last := known.build
	if known.files == "" {
		last = m.readSaved(id)
	}
	if name == "" {
		name = id
		if last != nil {
			name = last.Name
		}
	}
	return mod{files: files, build: last, name: name, err: err.Error()}
}

// buildMod also returns the mod's name if it fails, unless mod.json has none.
func buildMod(dir string) (name string, _ *build, _ error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	text, err := os.ReadFile(filepath.Join(dir, "mod.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, errors.New("the folder has no mod.json")
	}
	if err != nil {
		return "", nil, err
	}
	var manifest struct {
		Name  string `json:"name"`
		API   int    `json:"api"`
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(text, &manifest); err != nil {
		return "", nil, fmt.Errorf("mod.json: %w", err)
	}
	if manifest.Name == "" {
		return "", nil, errors.New(`mod.json has no "name"`)
	}
	if manifest.API == 0 {
		return manifest.Name, nil, errors.New(`mod.json has no "api": the version of the mod API that the mod is for, such as 1`)
	}
	if manifest.Entry == "" {
		return manifest.Name, nil, errors.New(`mod.json has no "entry": the file with the entry function, such as "index.tsx"`)
	}
	result := api.Build(api.BuildOptions{
		AbsWorkingDir: dir,
		EntryPoints:   []string{manifest.Entry},
		Outdir:        dir, // nothing is written
		Bundle:        true,
		Format:        api.FormatESModule,
		Platform:      api.PlatformBrowser,
		Target:        api.ESNext,
		JSX:           api.JSXAutomatic,
		External:      modules,
		Loader:        map[string]api.Loader{".css": api.LoaderText},
		LogLevel:      api.LogLevelSilent,
		LogLimit:      5,
	})
	if len(result.Errors) > 0 {
		messages := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		text := strings.ReplaceAll(strings.Join(messages, ""), "✘ [ERROR] ", "")
		return manifest.Name, nil, errors.New(strings.TrimSpace(text))
	}
	code := result.OutputFiles[0].Contents
	if len(code) > maxModBytes {
		return manifest.Name, nil, fmt.Errorf("the built mod has more than %d MiB, which is the most that the app takes", maxModBytes/1024/1024)
	}
	// All that the app loads anew for: a changed name or API too.
	hash := sha256.New()
	fmt.Fprintf(hash, "%q %d\n", manifest.Name, manifest.API)
	hash.Write(code)
	b := &build{Name: manifest.Name, API: manifest.API, Hash: hex.EncodeToString(hash.Sum(nil))[:16], Code: code}
	return manifest.Name, b, nil
}

func (m *mods) savedPath(id string) string {
	return filepath.Join(m.saved, id+".json")
}

func (m *mods) readSaved(id string) *build {
	text, err := os.ReadFile(m.savedPath(id))
	if err != nil {
		return nil
	}
	var b build
	if err := json.Unmarshal(text, &b); err != nil {
		log.Printf("could not read the last build of the mod %q: %v", id, err)
		return nil
	}
	return &b
}

// removeSaved removes the builds of the mods that went while no runner ran.
func (m *mods) removeSaved(present map[string]mod) {
	files, _ := os.ReadDir(m.saved) // there is no folder before the first build
	for _, file := range files {
		if _, ok := present[strings.TrimSuffix(file.Name(), ".json")]; !ok {
			os.Remove(filepath.Join(m.saved, file.Name()))
		}
	}
}

// piece returns a part of a mod's code, and the size of all of it.
func (m *mods) piece(id, hash string, offset int) ([]byte, int, error) {
	m.mu.Lock()
	b := m.all[id].build
	m.mu.Unlock()
	if b == nil {
		b = m.readSaved(id) // a runner that has just started has not built it yet
	}
	if b == nil || b.Hash != hash {
		return nil, 0, errors.New("the mod has changed or is gone")
	}
	if offset < 0 || offset > len(b.Code) {
		return nil, 0, errors.New("the mod's code ends before this offset")
	}
	return b.Code[offset:min(offset+modPieceBytes, len(b.Code))], len(b.Code), nil
}
