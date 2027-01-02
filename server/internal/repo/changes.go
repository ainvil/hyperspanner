package repo

import (
	"maps"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
)

// File is what a commit has at a path. The content of a link is where it leads, and that of a module is the other repo's commit.
type File struct {
	Kind    string // "file", "program", "link" or "module"
	Content []byte
}

// Change is a path at which two commits differ. A side without a file is nil.
type Change struct {
	Path          string
	Before, After *File
}

// Changes lists all that differs between two commits, by the paths. Unlike Files, it leaves nothing out, since the person looks at it before their yes.
// The first commit can be zero.
func (r *Repo) Changes(before, after Hash) ([]Change, error) {
	c := comparison{repo: r}
	var sides [2]Hash
	for i, commit := range []Hash{before, after} {
		if commit.IsZero() {
			continue
		}
		var err error
		if sides[i], _, err = r.commit(commit); err != nil {
			return nil, err
		}
	}
	if err := c.folders(sides[0], sides[1], ""); err != nil {
		return nil, err
	}
	slices.SortFunc(c.found, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return c.found, nil
}

type comparison struct {
	repo   *Repo
	found  []Change
	visits int
}

// folders compares two trees, each of which can be zero.
func (c *comparison) folders(before, after Hash, at string) error {
	if before == after {
		return nil
	}
	old, err := c.entries(before)
	if err != nil {
		return err
	}
	now, err := c.entries(after)
	if err != nil {
		return err
	}
	names := maps.Clone(old)
	maps.Copy(names, now)
	for name := range names {
		a, b := old[name], now[name]
		if a == b {
			continue
		}
		var trees [2]Hash
		change := Change{Path: at + name}
		for i, e := range []entry{a, b} {
			if e.mode == modeFolder {
				trees[i] = e.hash
				continue
			}
			file, err := c.repo.file(e)
			if err != nil {
				return err
			}
			if i == 0 {
				change.Before = file
			} else {
				change.After = file
			}
		}
		if change.Before != nil || change.After != nil {
			c.found = append(c.found, change)
		}
		if err := c.folders(trees[0], trees[1], at+name+"/"); err != nil {
			return err
		}
	}
	return nil
}

func (c *comparison) entries(tree Hash) (map[string]entry, error) {
	found := map[string]entry{}
	if tree.IsZero() {
		return found, nil
	}
	list, err := c.repo.tree(tree)
	if err != nil {
		return nil, err
	}
	// A tree can name the same folder many times.
	if c.visits += len(list); c.visits > maxVisits {
		return nil, errorf("the folders that differ have more than %d files and folders, which nobody could look through", maxVisits)
	}
	for _, e := range list {
		if _, twice := found[e.name]; twice { // Git makes no such tree, and one of the two would not show
			return nil, errorf("the tree %s has the name %q twice", tree, e.name)
		}
		found[e.name] = e
	}
	return found, nil
}

// file reads an entry that is no folder, or returns nil if there is none.
func (r *Repo) file(e entry) (*File, error) {
	switch e.mode {
	case "":
		return nil, nil
	case modeModule:
		return &File{"module", []byte(e.hash.String())}, nil
	}
	content, err := r.content(e.hash, plumbing.BlobObject)
	kind := "file"
	if e.mode == modeLink {
		kind = "link"
	} else if e.mode == modeProgram {
		kind = "program"
	}
	return &File{kind, content}, err
}
