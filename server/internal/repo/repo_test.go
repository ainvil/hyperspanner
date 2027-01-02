package repo

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// The tests of the server push with the real git. These have packs that git does not make.

// item is an object in a pack.
type item struct {
	kind   plumbing.ObjectType
	base   Hash // of a delta
	text   []byte
	length int64 // that it claims, if it is not the one of the text
}

func packOf(items ...item) []byte {
	var out bytes.Buffer
	out.WriteString("PACK")
	binary.Write(&out, binary.BigEndian, [2]uint32{2, uint32(len(items))})
	for _, i := range items {
		if i.length == 0 {
			i.length = int64(len(i.text))
		}
		writeHead(&out, i.kind, i.length)
		if i.kind == plumbing.REFDeltaObject {
			out.Write(i.base[:])
		}
		z := zlib.NewWriter(&out)
		z.Write(i.text)
		z.Close()
	}
	sum := sha1.Sum(out.Bytes())
	return append(out.Bytes(), sum[:]...)
}

func number(n int) []byte { return binary.AppendUvarint(nil, uint64(n)) }

// appended is the difference from a text to the same one with an end.
func appended(before []byte, end string) []byte {
	d := append(number(len(before)), number(len(before)+len(end))...)
	d = append(d, 0b1011_0000, byte(len(before)), byte(len(before)>>8)) // copy this many bytes from the beginning
	return append(append(d, byte(len(end))), end...)
}

func treeOf(entries ...entry) []byte {
	var text []byte
	for _, e := range entries {
		text = fmt.Appendf(text, "%s %s\x00%s", e.mode, e.name, e.hash[:])
	}
	return text
}

func blob(text []byte) item { return item{kind: plumbing.BlobObject, text: text} }
func tree(entries ...entry) item {
	return item{kind: plumbing.TreeObject, text: treeOf(entries...)}
}
func commit(tree Hash, parents ...Hash) item {
	text := "tree " + tree.String() + "\n"
	for _, p := range parents {
		text += "parent " + p.String() + "\n"
	}
	return item{kind: plumbing.CommitObject, text: []byte(text + "author A <a@example.com> 1 +0000\ncommitter A <a@example.com> 1 +0000\n\nA change\n")}
}
func (i item) hash() Hash { return plumbing.ComputeHash(i.kind, i.text) }

func empty(t *testing.T) *Repo {
	t.Helper()
	r, err := Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestWrongPacks also covers packs that would take far more memory than they have bytes.
func TestWrongPacks(t *testing.T) {
	file := blob([]byte("text"))
	zeros := make([]byte, 50<<20)
	var bombs []item
	for i := range 6 {
		zeros[0] = byte(i)
		bombs = append(bombs, blob(bytes.Clone(zeros)))
	}
	// Each delta copies the same 16 MiB many times.
	large := blob(make([]byte, 1<<20))
	copies := append(number(1<<20), number(1<<30)...)
	for range 1 << 10 {
		copies = append(copies, 0b1100_0000, 0x10)
	}
	good := packOf(file, tree(entry{"100644", "a", file.hash()}))
	cut := good[:len(good)-30]
	changed := bytes.Clone(good)
	changed[len(changed)-1]++
	many := []byte("PACK\x00\x00\x00\x02\xff\xff\xff\xff")
	for what, c := range map[string]struct {
		pack  []byte
		large bool
	}{
		"nothing":                 {[]byte{}, false},
		"no pack":                 {[]byte("PUCK, and then more than a header"), false},
		"cut off":                 {cut, false},
		"another hash at the end": {changed, false},
		"many objects":            {many, true},
		"a long file":             {packOf(item{kind: plumbing.BlobObject, text: []byte("x"), length: 1 << 40}), true},
		"a wrong length":          {packOf(item{kind: plumbing.BlobObject, text: bytes.Repeat([]byte("x"), 1000), length: 3}), false},
		"many long files":         {packOf(bombs...), true},
		"a long difference":       {packOf(large, item{kind: plumbing.REFDeltaObject, base: large.hash(), text: copies}), true},
		"an object twice":         {packOf(file, file), false},
		"a base that is missing":  {packOf(item{kind: plumbing.REFDeltaObject, base: file.hash(), text: appended(file.text, "x")}), false},
	} {
		var wrong *Error
		if err := empty(t).Add(c.pack); !errors.As(err, &wrong) || errors.Is(err, ErrTooLarge) != c.large {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestWrongObjects(t *testing.T) {
	file := blob([]byte("text"))
	in := func(name, mode string, h Hash) item { return tree(entry{mode, name, h}) }
	for what, top := range map[string]item{
		"did not send all":           in("a", "100644", plumbing.NewHash(strings.Repeat("1", 40))),
		"is a blob and not a tree":   in("a", modeFolder, file.hash()),
		`the name ".."`:              in("..", "100644", file.hash()),
		`the name ".GIT"`:            in(".GIT", "100644", file.hash()),
		`the name "a/b"`:             in("a/b", "100644", file.hash()),
		`the name ""`:                in("", "100644", file.hash()),
		"is damaged":                 {kind: plumbing.TreeObject, text: []byte("100644 a\x00short")},
		"is a blob and not a commit": {},
	} {
		r, at := empty(t), commit(top.hash())
		pack := packOf(file, top, at)
		tip := at.hash()
		if top.kind == 0 {
			pack, tip = packOf(file), file.hash()
		}
		if err := r.Add(pack); err != nil {
			t.Fatal(what, err)
		}
		var wrong *Error
		if _, err := r.Pack([]Hash{tip}); !errors.As(err, &wrong) || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// TestFoldersInFolders has a few trees that stand for very many folders.
func TestFoldersInFolders(t *testing.T) {
	file := blob([]byte("text"))
	items := []item{file}
	at := entry{"100644", "a", file.hash()}
	for range 50 {
		two := tree(at, entry{at.mode, "b", at.hash})
		items = append(items, two)
		at = entry{modeFolder, "a", two.hash()}
	}
	top := commit(at.hash)
	r := empty(t)
	if err := r.Add(packOf(append(items, top)...)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Pack([]Hash{top.hash()}); err != nil {
		t.Error(err)
	}
	var wrong *Error
	if _, err := r.Files(at.hash); !errors.As(err, &wrong) {
		t.Errorf("the files: %v", err)
	}
}

// TestManyPushes adds differences of differences for longer than git reads them, and has the real git check each tenth repo.
func TestManyPushes(t *testing.T) {
	text := []byte("the beginning\n")
	file := blob(text)
	top := tree(entry{"100644", "a", file.hash()})
	tip := commit(top.hash())
	next := packOf(file, top, tip)
	var pack []byte
	r := rand.New(rand.NewPCG(1, 2))
	for push := range 200 {
		repo, err := Open(pack)
		if err != nil {
			t.Fatal(push, err)
		}
		if err := repo.Add(next); err != nil {
			t.Fatal(push, err)
		}
		if pack, err = repo.Pack([]Hash{tip.hash()}); err != nil {
			t.Fatal(push, err)
		}
		if push%10 == 9 {
			gitChecks(t, pack, push*3+3)
		}
		base, end := file, fmt.Sprintf("line %d %d\n", push, r.Uint64())
		file = blob(append(bytes.Clone(base.text), end...))
		top = tree(entry{"100644", "a", file.hash()})
		tip = commit(top.hash(), tip.hash())
		next = packOf(item{kind: plumbing.REFDeltaObject, base: base.hash(), text: appended(base.text, end)}, top, tip)
	}
}

// gitChecks reads the pack with git, and wants this many objects in it, with no more than maxDepth differences for each.
func gitChecks(t *testing.T, pack []byte, objects int) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", args[0], err, out)
		}
		return string(out)
	}
	git("init", "--quiet", "--bare")
	file := filepath.Join(dir, "objects/pack/pack-1.pack")
	if err := os.WriteFile(file, pack, 0o600); err != nil {
		t.Fatal(err)
	}
	git("index-pack", "--strict", file)
	found := 0
	for line := range strings.Lines(git("verify-pack", "--verbose", file)) {
		fields := strings.Fields(line)
		if len(fields) < 5 || !plumbing.IsHash(fields[0]) {
			continue
		}
		found++
		if len(fields) == 7 {
			if depth, err := strconv.Atoi(fields[5]); err != nil || depth > maxDepth {
				t.Errorf("%s", line)
			}
		}
	}
	if found != objects {
		t.Errorf("the pack has %d objects, want %d", found, objects)
	}
}

// TestProjectsWithOneTree has many projects whose folders are the same large one.
func TestProjectsWithOneTree(t *testing.T) {
	file := blob([]byte("{}"))
	hash := func(i item) Hash { return plumbing.ComputeHash(i.kind, i.text) }
	for files, want := range map[int]string{100: "", 300: "more than 20000"} {
		entries := []entry{{"100644", ProjectFile, hash(file)}}
		for n := range files {
			entries = append(entries, entry{"100644", fmt.Sprintf("x%05d", n), hash(file)})
		}
		folder := tree(entries...)
		var same []entry
		for n := range 100 {
			same = append(same, entry{modeFolder, fmt.Sprintf("p%03d", n), hash(folder)})
		}
		projects := tree(same...)
		top := tree(entry{modeFolder, projectsFolder, hash(projects)})
		commit := item{kind: plumbing.CommitObject, text: fmt.Appendf(nil, "tree %s\n\n", hash(top))}
		r, err := Open(packOf(file, folder, projects, top, commit))
		if err != nil {
			t.Fatal(err)
		}
		found, err := r.Projects(hash(commit))
		if want == "" && (err != nil || len(found) != 100) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("with %d files: %d projects, %v", files, len(found), err)
		}
	}
}
