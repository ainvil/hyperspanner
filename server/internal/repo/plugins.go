package repo

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/ainvil/hyperspanner/internal/bundle"
)

// pluginsFolder holds a folder for each plugin.
const pluginsFolder = "plugins"

// The name of a folder is also a part of addresses, and has to differ from the others on a Mac too.
var folderName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidPluginID says whether a plugin's folder below `plugins/` can have this name.
func ValidPluginID(id string) bool { return folderName.MatchString(id) }

// PluginIDRule says which names these are, for the person.
const PluginIDRule = "The name of a plugin's folder " + folderNameRule

const folderNameRule = "has 1 to 64 characters: a to z, 0 to 9, - and _, and does not begin with - or _."

// Plugins returns the tree of each plugin that the commit has, by the plugin's ID. The commit can be zero, and then has none.
func (r *Repo) Plugins(commit Hash) (map[string]Hash, error) {
	folders, err := r.foldersBelow(commit, pluginsFolder)
	if err != nil {
		return nil, err
	}
	trees := map[string]Hash{}
	for _, f := range folders {
		if !ValidPluginID(f.name) {
			return nil, errorf("the repo has a folder %q. %s", pluginsFolder+"/"+f.name, PluginIDRule)
		}
		trees[f.name] = f.hash
	}
	return trees, nil
}

// foldersBelow lists the folders in a folder at the top of the commit, without those that are never somebody's own, such as node_modules.
func (r *Repo) foldersBelow(commit Hash, folder string) (found []entry, err error) {
	if commit.IsZero() {
		return nil, nil
	}
	root, _, err := r.commit(commit)
	if err != nil {
		return nil, err
	}
	top, err := r.tree(root)
	if err != nil {
		return nil, err
	}
	for _, e := range top {
		if e.name != folder || e.mode != modeFolder {
			continue
		}
		entries, err := r.tree(e.hash)
		if err != nil {
			return nil, err
		}
		for _, f := range entries {
			if f.mode == modeFolder && !bundle.Skips(f.name) {
				found = append(found, f)
			}
		}
	}
	return found, nil
}

// maxVisits is how many files and folders of a plugin the server looks at, or of all projects. A tree can name the same folder many times.
const maxVisits = 20_000

// Files reads a plugin's own files, by their paths in its folder. It leaves out what a runner leaves out of a linked folder.
func (r *Repo) Files(tree Hash) (map[string][]byte, error) {
	files := map[string][]byte{}
	visits, room := 0, bundle.MaxBytes
	var read func(tree Hash, at string) error
	read = func(tree Hash, at string) error {
		entries, err := r.tree(tree)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if visits++; visits > maxVisits {
				return errorf("the plugin's folder has more than %d files and folders", maxVisits)
			}
			if bundle.Skips(e.name) || e.mode == modeLink || e.mode == modeModule {
				continue
			}
			name := at + e.name
			if e.mode == modeFolder {
				if err := read(e.hash, name+"/"); err != nil {
					return err
				}
				continue
			}
			if files[name], err = r.content(e.hash, plumbing.BlobObject); err != nil {
				return err
			}
			if room -= len(files[name]); room < 0 {
				return errorf("the plugin's own files have more than %d MiB", bundle.MaxBytes>>20)
			}
		}
		return nil
	}
	return files, read(tree, "")
}

// RemovePlugin adds a commit to the repo that comes after the given one and lacks the plugin's folder.
func (r *Repo) RemovePlugin(commit Hash, id string) (Hash, error) {
	root, _, err := r.commit(commit)
	if err != nil {
		return Hash{}, err
	}
	root, _, err = r.without(root, pluginsFolder, id)
	if err != nil {
		return Hash{}, err
	}
	who := fmt.Sprintf("Hyperspanner <hyperspanner@localhost> %d +0000", time.Now().Unix())
	text := fmt.Sprintf("tree %s\nparent %s\nauthor %s\ncommitter %s\n\nRemove the plugin %s\n", root, commit, who, who, id)
	return r.write(plumbing.CommitObject, []byte(text)), nil
}

// without writes a tree that lacks what is at the path, and the folders that are empty then.
func (r *Repo) without(tree Hash, path ...string) (_ Hash, empty bool, err error) {
	entries, err := r.tree(tree)
	if err != nil {
		return tree, false, err
	}
	at := slices.IndexFunc(entries, func(e entry) bool { return e.name == path[0] })
	if at < 0 {
		return tree, false, nil
	}
	gone := len(path) == 1
	if !gone {
		if entries[at].hash, gone, err = r.without(entries[at].hash, path[1:]...); err != nil {
			return tree, false, err
		}
	}
	if gone {
		entries = slices.Delete(entries, at, at+1)
	}
	var text strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&text, "%s %s\x00%s", e.mode, e.name, e.hash[:])
	}
	return r.write(plumbing.TreeObject, []byte(text.String())), len(entries) == 0, nil
}
