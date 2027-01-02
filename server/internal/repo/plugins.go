package repo

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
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

// PluginTree returns the tree of one plugin in a commit, or zero if the commit lacks it. The rest of the commit can be wrong.
func (r *Repo) PluginTree(commit Hash, id string) (Hash, error) {
	if commit.IsZero() {
		return Hash{}, nil
	}
	tree, _, err := r.commit(commit)
	for _, name := range []string{pluginsFolder, id} {
		if err != nil || tree.IsZero() {
			return Hash{}, err
		}
		var entries []entry
		entries, err = r.tree(tree)
		tree = Hash{}
		if at := slices.IndexFunc(entries, func(e entry) bool { return e.name == name && e.mode == modeFolder }); at >= 0 {
			tree = entries[at].hash
		}
	}
	return tree, err
}

// PutFiles returns the tree of a plugin that has these files, by their paths, in place of its own files in a tree that can be zero.
// What Files leaves out stays, since whoever has the files cannot know of it. So does the mode of a file.
func (r *Repo) PutFiles(tree Hash, files map[string][]byte) (Hash, error) {
	tree, err := r.putFiles(tree, files)
	if err == nil && (r.bytes > maxUnpacked || len(r.objects) > maxObjects) {
		err = ErrTooLarge
	}
	return tree, err
}

func (r *Repo) putFiles(tree Hash, files map[string][]byte) (Hash, error) {
	here, below := map[string][]byte{}, map[string]map[string][]byte{}
	for name, text := range files {
		first, rest, nested := strings.Cut(name, "/")
		if !nested {
			here[name] = text
			continue
		}
		if below[first] == nil {
			below[first] = map[string][]byte{}
		}
		below[first][rest] = text
	}
	var before, after []entry
	var err error
	if !tree.IsZero() {
		if before, err = r.tree(tree); err != nil {
			return Hash{}, err
		}
	}
	modes := map[string]string{}
	for _, e := range before {
		_, isFile := here[e.name]
		_, isFolder := below[e.name]
		switch {
		case e.mode == modeLink || e.mode == modeModule || bundle.Skips(e.name):
			if !isFile && !isFolder {
				after = append(after, e)
			}
		case e.mode != modeFolder:
			modes[e.name] = e.mode
		case !isFile:
			if e.hash, err = r.putFiles(e.hash, below[e.name]); err != nil {
				return Hash{}, err
			}
			if !e.hash.IsZero() {
				after = append(after, e)
			}
			delete(below, e.name)
		}
	}
	for name, text := range here {
		mode := modes[name]
		if mode == "" {
			mode = modeFile
		}
		after = append(after, entry{mode, name, r.write(plumbing.BlobObject, text)})
	}
	for name, files := range below {
		hash, err := r.putFiles(Hash{}, files)
		if err != nil {
			return Hash{}, err
		}
		after = append(after, entry{modeFolder, name, hash})
	}
	if len(after) == 0 {
		return Hash{}, nil
	}
	return r.writeTree(after), nil
}

// SetPlugin adds a commit to the repo that comes after the given one, and gives the plugin's folder this tree. Without a tree, the folder goes.
// The given commit can be zero.
func (r *Repo) SetPlugin(commit Hash, id string, tree Hash, text string) (Hash, error) {
	return r.setFolder(commit, pluginsFolder, id, tree, text)
}

// setFolder does the same for a folder in any folder at the top.
func (r *Repo) setFolder(commit Hash, in, name string, tree Hash, text string) (Hash, error) {
	var root Hash
	parent := ""
	if !commit.IsZero() {
		var err error
		if root, _, err = r.commit(commit); err != nil {
			return Hash{}, err
		}
		parent = fmt.Sprintf("parent %s\n", commit)
	}
	root, err := r.set(root, tree, in, name)
	if err != nil {
		return Hash{}, err
	}
	if root.IsZero() {
		root = r.writeTree(nil)
	}
	who := fmt.Sprintf("Hyperspanner <hyperspanner@localhost> %d +0000", time.Now().Unix())
	return r.write(plumbing.CommitObject, fmt.Appendf(nil, "tree %s\n%sauthor %s\ncommitter %s\n\n%s\n", root, parent, who, who, text)), nil
}

// set returns a tree that has this folder at the path, or lacks it if the folder is zero. A tree that is empty then is zero.
func (r *Repo) set(tree, folder Hash, path ...string) (Hash, error) {
	var entries []entry
	if !tree.IsZero() {
		var err error
		if entries, err = r.tree(tree); err != nil {
			return Hash{}, err
		}
	}
	at := slices.IndexFunc(entries, func(e entry) bool { return e.name == path[0] })
	if at >= 0 && entries[at].mode != modeFolder {
		return Hash{}, errorf("the repo has a file %q where a folder would be", path[0])
	}
	if len(path) > 1 {
		var below Hash
		if at >= 0 {
			below = entries[at].hash
		}
		var err error
		if folder, err = r.set(below, folder, path[1:]...); err != nil {
			return Hash{}, err
		}
	}
	if at >= 0 {
		entries = slices.Delete(entries, at, at+1)
	}
	if !folder.IsZero() {
		entries = append(entries, entry{modeFolder, path[0], folder})
	}
	if len(entries) == 0 {
		return Hash{}, nil
	}
	return r.writeTree(entries), nil
}

// writeTree puts the entries in Git's order, in which the name of a folder counts as if it ended with a slash.
func (r *Repo) writeTree(entries []entry) Hash {
	key := func(e entry) string {
		if e.mode == modeFolder {
			return e.name + "/"
		}
		return e.name
	}
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(key(a), key(b)) })
	var text []byte
	for _, e := range entries {
		text = fmt.Appendf(text, "%s %s\x00%s", e.mode, e.name, e.hash[:])
	}
	return r.write(plumbing.TreeObject, text)
}

// State is a commit that gave a plugin's folder the content that it has there.
type State struct {
	Commit, Tree Hash
	Time         time.Time
	Author, Text string // the name, and the first line of the message
}

// History returns the states of a plugin up to a commit, the newest one first, and at most max of them.
// A merge that only brings together what its parents have is none, and neither is a commit that lacks the plugin.
func (r *Repo) History(tip Hash, id string, max int) ([]State, error) {
	if tip.IsZero() {
		return nil, nil
	}
	type node struct {
		state    State
		parents  []Hash
		children int // that are not in the order yet
	}
	nodes := map[Hash]*node{}
	for next := []Hash{tip}; len(next) > 0; {
		at := next[len(next)-1]
		next = next[:len(next)-1]
		if nodes[at] != nil {
			continue
		}
		_, parents, err := r.commit(at)
		if err != nil {
			return nil, err
		}
		n := &node{state: r.Describe(at), parents: parents}
		if n.state.Tree, err = r.PluginTree(at, id); err != nil {
			return nil, err
		}
		nodes[at] = n
		next = append(next, parents...)
	}
	for _, n := range nodes {
		for _, p := range n.parents {
			nodes[p].children++
		}
	}
	// A commit comes before its parents, whatever the clocks of the machines said. Otherwise, the newer one comes first.
	var found []State
	for ready := []*node{nodes[tip]}; len(ready) > 0 && len(found) < max; {
		at := 0
		for i, n := range ready {
			if n.state.Time.After(ready[at].state.Time) {
				at = i
			}
		}
		n := ready[at]
		ready = slices.Delete(ready, at, at+1)
		changed := !n.state.Tree.IsZero()
		for _, p := range n.parents {
			parent := nodes[p]
			changed = changed && parent.state.Tree != n.state.Tree
			if parent.children--; parent.children == 0 {
				ready = append(ready, parent)
			}
		}
		if changed {
			found = append(found, n.state)
		}
	}
	return found, nil
}

// Describe reads who made a commit of the repo, when and why. It leaves the tree out. Whoever pushed it can have written anything there.
func (r *Repo) Describe(commit Hash) State {
	s := State{Commit: commit}
	head, text, _ := strings.Cut(string(r.objects[commit].content), "\n\n")
	s.Text, _, _ = strings.Cut(strings.TrimLeft(text, "\n"), "\n")
	s.Text = strings.ToValidUTF8(s.Text, "")
	for line := range strings.Lines(head) {
		who, isAuthor := strings.CutPrefix(line, "author ")
		if isAuthor {
			name, _, _ := strings.Cut(who, " <")
			s.Author = strings.ToValidUTF8(name, "")
		} else if who, ok := strings.CutPrefix(line, "committer "); ok {
			_, when, _ := strings.Cut(who, "> ")
			seconds, _, _ := strings.Cut(when, " ")
			n, err := strconv.ParseInt(seconds, 10, 64)
			if err != nil || n < 0 || n > maxTime {
				n = 0
			}
			s.Time = time.Unix(n, 0).UTC()
		}
	}
	return s
}

// maxTime is the last second of the year 9999, after which a time has no form in JSON.
const maxTime = 253402300799
