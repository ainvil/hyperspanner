package repo

import (
	"fmt"
	"strings"
	"testing"
)

// TestChanges compares two commits that differ in all that a commit can hold.
func TestChanges(t *testing.T) {
	a, b, big := blob([]byte("a")), blob([]byte("b")), blob([]byte("same"))
	module := strings.Repeat("1", 40)
	var other Hash
	copy(other[:], strings.Repeat("\x11", 20))
	before := tree(entry{modeFile, ".hidden", a.hash()})
	after := tree(entry{modeFile, ".hidden", b.hash()}, entry{modeLink, "link", a.hash()})
	same := tree(entry{modeFile, "x", big.hash()})
	first := tree(
		entry{modeFile, "file", a.hash()}, entry{modeFile, "gone", a.hash()}, entry{modeFile, "now folder", a.hash()},
		entry{modeFile, "program", a.hash()}, entry{modeFolder, "same", same.hash()}, entry{modeFolder, "sub", before.hash()})
	second := tree(
		entry{modeFile, "file", b.hash()}, entry{modeModule, "module", other}, entry{modeFolder, "now folder", same.hash()},
		entry{modeProgram, "program", a.hash()}, entry{modeFolder, "same", same.hash()}, entry{modeFolder, "sub", after.hash()})
	one, two := commit(first.hash()), commit(second.hash())
	r, err := Open(packOf(a, b, big, before, after, same, first, second, one, two))
	if err != nil {
		t.Fatal(err)
	}
	show := func(f *File) string {
		if f == nil {
			return "-"
		}
		return f.Kind + ":" + string(f.Content)
	}
	list := func(from, to Hash) (text string) {
		t.Helper()
		found, err := r.Changes(from, to)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range found {
			text += fmt.Sprintf("%s %s %s\n", c.Path, show(c.Before), show(c.After))
		}
		return text
	}
	want := "file file:a file:b\ngone file:a -\nmodule - module:" + module + "\nnow folder file:a -\nnow folder/x - file:same\n" +
		"program file:a program:a\nsub/.hidden file:a file:b\nsub/link - link:a\n"
	if got := list(one.hash(), two.hash()); got != want {
		t.Errorf("the changes are\n%swant\n%s", got, want)
	}
	if got := list(two.hash(), two.hash()); got != "" {
		t.Errorf("a commit differs from itself:\n%s", got)
	}
	if got := list(Hash{}, one.hash()); strings.Count(got, " - file:") != 6 || strings.Count(got, "\n") != 6 {
		t.Errorf("the first commit has\n%s", got)
	}
}

// TestChangesThatNobodyCanRead has a name twice, and one folder very often.
func TestChangesThatNobodyCanRead(t *testing.T) {
	a := blob([]byte("a"))
	twice := tree(entry{modeFile, "x", a.hash()}, entry{modeProgram, "x", a.hash()})
	var files, folders []entry
	for n := range 300 {
		files = append(files, entry{modeFile, fmt.Sprintf("f%03d", n), a.hash()})
	}
	folder := tree(files...)
	for n := range 100 {
		folders = append(folders, entry{modeFolder, fmt.Sprintf("d%03d", n), folder.hash()})
	}
	for want, items := range map[string][]item{"twice": {a, twice}, "nobody could look": {a, folder, tree(folders...)}} {
		c := commit(items[len(items)-1].hash())
		r, err := Open(packOf(append(items, c)...))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Changes(Hash{}, c.hash()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
}
