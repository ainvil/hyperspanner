package repo

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/ainvil/hyperspanner/internal/bundle"
)

// treeWith writes the tree with these entries, by their paths.
func (r *Repo) treeWith(all map[string]entry) Hash {
	var here []entry
	below := map[string]map[string]entry{}
	for path, e := range all {
		first, rest, nested := strings.Cut(path, "/")
		if !nested {
			here = append(here, entry{e.mode, first, e.hash})
			continue
		}
		if below[first] == nil {
			below[first] = map[string]entry{}
		}
		below[first][rest] = e
	}
	for name, in := range below {
		here = append(here, entry{modeFolder, name, r.treeWith(in)})
	}
	return r.writeTree(here)
}

// TestPutFiles compares the trees with those that the real git makes.
func TestPutFiles(t *testing.T) {
	dir := t.TempDir()
	git := func(in string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env, cmd.Stdin = dir, []string{"HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH")}, strings.NewReader(in)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("", "init", "--quiet")
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	// The order of a folder "a" and the files "a-b" and "a.b" is the one that is easy to get wrong.
	names := []string{"a", "a-b", "a.b", "a0", ".env", "node_modules", "é"}
	// The function free says whether nothing is at the path, above it or below it.
	free := func(path string, all map[string]bool) bool {
		for other := range all {
			if other == path || strings.HasPrefix(other, path+"/") || strings.HasPrefix(path, other+"/") {
				return false
			}
		}
		return true
	}
	path := func() string {
		parts := []string{}
		for range 1 + random.IntN(3) {
			parts = append(parts, names[random.IntN(len(names))])
		}
		return strings.Join(parts, "/")
	}
	skipped := func(path string) bool { return slices.ContainsFunc(strings.Split(path, "/"), bundle.Skips) }
	kept := 0
	for step := range 150 {
		r := empty(t)
		before, taken := map[string]entry{}, map[string]bool{}
		for range random.IntN(10) {
			if p := path(); free(p, taken) {
				taken[p] = true
				mode := []string{modeFile, modeFile, "100755", modeLink, modeModule}[random.IntN(5)]
				before[p] = entry{mode: mode, hash: r.write(plumbing.BlobObject, fmt.Append(nil, random.IntN(3)))}
			}
		}
		files, taken := map[string][]byte{}, map[string]bool{}
		for range random.IntN(10) {
			if p := path(); !skipped(p) && free(p, taken) {
				taken[p] = true
				files[p] = fmt.Append(nil, random.IntN(3))
			}
		}
		want := map[string]entry{}
		for p, e := range before {
			if (skipped(p) || e.mode == modeLink || e.mode == modeModule) && free(p, taken) {
				want[p] = e
				kept++
			}
		}
		for p, text := range files {
			mode := modeFile
			if before[p].mode == "100755" {
				mode = "100755"
			}
			want[p] = entry{mode: mode, hash: plumbing.ComputeHash(plumbing.BlobObject, text)}
		}
		index := ""
		for p, e := range want {
			index += fmt.Sprintf("%s %s\t%s\n", e.mode, e.hash, p)
		}
		git("", "read-tree", "--empty")
		git(index, "update-index", "--add", "--index-info")
		wanted := git("", "write-tree", "--missing-ok")

		var old Hash
		if len(before) > 0 {
			old = r.treeWith(before)
		}
		got, err := r.PutFiles(old, files)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) == 0 {
			if !got.IsZero() {
				t.Fatalf("step %d: %s is not zero", step, got)
			}
			continue
		}
		if got.String() != wanted {
			t.Fatalf("step %d: %v and %v give %s, want %v", step, slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(files)), got, slices.Sorted(maps.Keys(want)))
		}
	}
	if kept == 0 {
		t.Error("nothing was there to keep")
	}
}

// TestHistory has commits in random graphs, with clocks that go wrong.
func TestHistory(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	for range 200 {
		r := empty(t)
		var all []Hash
		parents, trees := map[Hash][]Hash{}, map[Hash]Hash{}
		for n := range 1 + random.IntN(15) {
			files := map[string]entry{"README": {mode: modeFile, hash: r.write(plumbing.BlobObject, fmt.Append(nil, n))}}
			if v := random.IntN(4); v > 0 {
				files["plugins/clock/v"] = entry{mode: modeFile, hash: r.write(plumbing.BlobObject, fmt.Append(nil, v))}
			}
			text := fmt.Sprintf("tree %s\n", r.treeWith(files))
			var of []Hash
			for range min(n, 1+random.IntN(2)) {
				if p := all[random.IntN(len(all))]; !slices.Contains(of, p) {
					of = append(of, p)
					text += fmt.Sprintf("parent %s\n", p)
				}
			}
			at := r.write(plumbing.CommitObject, fmt.Appendf(nil, "%sauthor Ada <a@example.com> 1 +0000\ncommitter Alan <a@example.com> %d +0000\n\nChange %d\n\nMore", text, random.IntN(100), n))
			tree, err := r.PluginTree(at, "clock")
			if err != nil {
				t.Fatal(err)
			}
			all, parents[at], trees[at] = append(all, at), of, tree
		}
		tip := all[len(all)-1]
		want := map[Hash]bool{}
		for _, c := range all {
			if on, _ := r.Contains(tip, c); on && !trees[c].IsZero() && !slices.ContainsFunc(parents[c], func(p Hash) bool { return trees[p] == trees[c] }) {
				want[c] = true
			}
		}
		got, err := r.History(tip, "clock", 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%d states, want %d", len(got), len(want))
		}
		for i, s := range got {
			if !want[s.Commit] || s.Tree != trees[s.Commit] || s.Author != "Ada" || !strings.HasPrefix(s.Text, "Change ") {
				t.Errorf("the state %+v", s)
			}
			for _, later := range got[i+1:] {
				if before, _ := r.Contains(later.Commit, s.Commit); before {
					t.Errorf("%s comes before %s, which is newer", s.Commit, later.Commit)
				}
			}
		}
		if few, err := r.History(tip, "clock", 2); err != nil || len(few) != min(2, len(got)) {
			t.Errorf("%d states: %v", len(few), err)
		}
	}
}
