// Package repo holds a person's Git repo in memory, and reads and writes it as one pack.
// It knows neither the database nor HTTP.
// From go-git, it uses only the reader of packs: go-git's own commits and trees would bring code for OpenPGP and more into the server.
package repo

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// Hash names an object of Git.
type Hash = plumbing.Hash

// What a repo can have. Whoever pushes can write a pack that is short and unpacks to very much.
const (
	MaxBytes    = 64 << 20  // as a pack
	maxUnpacked = 256 << 20 // all objects together, which are in memory during each request
	maxObjects  = 200_000
)

// Error says what is wrong with what somebody has pushed, for that person. Any other error is a fault of the server.
type Error struct{ error }

func (e *Error) Unwrap() error { return e.error }

func errorf(format string, args ...any) error { return &Error{fmt.Errorf(format, args...)} }

// ErrTooLarge is for a push after which the repo would be too large.
var ErrTooLarge = errorf("your repo on the server would have more than %d MiB, or %d MiB unpacked, or %d objects", MaxBytes>>20, maxUnpacked>>20, maxObjects)

// errMissing is for a push that lacks objects. Git leaves out what it has just seen on the server, which another push can have removed since.
var errMissing = errorf("git did not send all that the commits need. Push again. If that does not help, the clone is a shallow one, which the server does not take")

// Repo is the objects of a repo. Its branches are in the database.
type Repo struct {
	objects map[Hash]*object
	bytes   int64 // of all objects
}

type object struct {
	kind    plumbing.ObjectType
	content []byte
	packed  *packed // as it came in a pack, or nil
}

// packed is an object as a pack has it: itself, or the difference to another one.
type packed struct {
	base   Hash // zero for the object itself
	length int64
	zlib   []byte
}

// Open reads a pack from Pack, or makes an empty repo from nil.
func Open(pack []byte) (*Repo, error) {
	r := &Repo{objects: map[Hash]*object{}}
	if pack == nil {
		return r, nil
	}
	return r, r.read(pack)
}

func (r *Repo) read(pack []byte) error {
	var found entries
	before := maps.Clone(r.objects)
	parser, err := packfile.NewParserWithStorage(packfile.NewScanner(bytes.NewReader(pack)), storage{r}, &found)
	if err != nil {
		return err
	}
	if _, err := parser.Parse(); err != nil {
		return err
	}
	slices.SortFunc(found.all, func(a, b position) int { return cmp.Compare(a.at, b.at) })
	scanner, hashes := packfile.NewScanner(bytes.NewReader(pack)), map[int64]Hash{}
	for i, e := range found.all {
		end := int64(len(pack) - len(Hash{})) // the pack's own hash
		if i+1 < len(found.all) {
			end = found.all[i+1].at
		}
		if _, twice := r.objects[e.hash]; !twice || e.at >= end {
			return errors.New("the pack is damaged")
		}
		hashes[e.at] = e.hash
		if before[e.hash] == nil {
			if r.objects[e.hash].packed != nil { // with two forms of an object, each could build on the other
				return fmt.Errorf("the pack has the object %s twice", e.hash)
			}
			if r.objects[e.hash].packed, err = readEntry(scanner, pack[:end], e.at, hashes); err != nil {
				return err
			}
		}
	}
	return nil
}

// readEntry reads what a pack has at a position: the type with the length, then the base if it is a difference, then the content.
func readEntry(scanner *packfile.Scanner, pack []byte, at int64, hashes map[int64]Hash) (*packed, error) {
	h, err := scanner.SeekObjectHeader(at)
	if err != nil {
		return nil, err
	}
	text := pack[at:]
	skip := func() {
		for len(text) > 0 && text[0]&0x80 != 0 {
			text = text[1:]
		}
		text = text[min(1, len(text)):]
	}
	p := &packed{length: h.Length}
	skip()
	switch h.Type {
	case plumbing.OFSDeltaObject:
		p.base = hashes[h.OffsetReference]
		skip()
	case plumbing.REFDeltaObject:
		p.base = h.Reference
		text = text[len(p.base):]
	}
	p.zlib = text
	return p, nil
}

// entries is told where the parser has found which object.
type entries struct{ all []position }

type position struct {
	at   int64
	hash Hash
}

func (e *entries) OnInflatedObjectContent(h Hash, at int64, _ uint32, _ []byte) error {
	e.all = append(e.all, position{at, h})
	return nil
}
func (*entries) OnHeader(uint32) error                                          { return nil }
func (*entries) OnInflatedObjectHeader(plumbing.ObjectType, int64, int64) error { return nil }
func (*entries) OnFooter(Hash) error                                            { return nil }

// Add takes the objects of a pack that anybody can have made. Its deltas can build on objects of the repo.
// After an error, the repo is of no use any more.
func (r *Repo) Add(pack []byte) error {
	if err := r.checkSize(pack); err != nil {
		return err
	}
	if err := r.read(pack); errors.Is(err, plumbing.ErrObjectNotFound) || errors.Is(err, packfile.ErrReferenceDeltaNotFound) {
		return errMissing
	} else if err != nil {
		return errorf("the server could not read what git sent: %w", err)
	}
	return nil
}

// checkSize adds up how long the objects of the pack say that they are, which the parser holds them to.
func (r *Repo) checkSize(pack []byte) error {
	s := packfile.NewScanner(bytes.NewReader(pack))
	_, count, err := s.Header()
	if err != nil {
		return errorf("the server could not read what git sent: %w", err)
	}
	if int64(count)+int64(len(r.objects)) > maxObjects {
		return ErrTooLarge
	}
	room := maxUnpacked - r.bytes
	for range count {
		h, err := s.NextObjectHeader()
		if err != nil {
			return errorf("the server could not read what git sent: %w", err)
		}
		length := h.Length
		if length < 0 || length > room {
			return ErrTooLarge
		}
		if h.Type.IsDelta() { // it begins with the lengths of its base and of its result
			var delta bytes.Buffer
			if _, _, err := s.NextObject(&delta); err != nil {
				return errorf("the server could not read what git sent: %w", err)
			}
			readLength(&delta)
			length = max(length, readLength(&delta))
		}
		if room -= length; room < 0 {
			return ErrTooLarge
		}
	}
	return nil
}

// readLength reads a number of a delta, which has seven bits in each byte, the lowest ones first.
func readLength(b *bytes.Buffer) int64 {
	var n int64
	for shift := 0; ; shift += 7 {
		c, err := b.ReadByte()
		if err != nil { // the parser refuses it
			return 0
		}
		if shift > 42 {
			return math.MaxInt64 / 2
		}
		n |= int64(c&0x7f) << shift
		if c&0x80 == 0 {
			return n
		}
	}
}

// Has says whether the repo has this object.
func (r *Repo) Has(h Hash) bool { return r.objects[h] != nil }

// Pack packs what these commits need, and nothing else. It fails if something of that is missing.
func (r *Repo) Pack(commits []Hash) ([]byte, error) {
	needed, err := r.reach(commits, nil)
	if err != nil {
		return nil, err
	}
	pack, err := r.encode(needed)
	if err == nil && len(pack) > MaxBytes {
		err = ErrTooLarge
	}
	return pack, err
}

// PackFor packs what somebody needs for the commits in wants who has those in haves.
func (r *Repo) PackFor(wants, haves []Hash) ([]byte, error) {
	known := map[Hash]bool{}
	if _, err := r.reach(haves, known); err != nil {
		return nil, err
	}
	needed, err := r.reach(wants, known)
	if err != nil {
		return nil, err
	}
	return r.encode(needed)
}

// maxDepth is how many differences an object is built from at most. Each push can add one, and a reader stops at 4095.
const maxDepth = 50

// encode writes a pack. It takes over the differences that git has found, since looking for them anew takes minutes for a large repo.
func (r *Repo) encode(objects []Hash) ([]byte, error) {
	in := make(map[Hash]bool, len(objects))
	for _, h := range objects {
		in[h] = true
	}
	depths := map[Hash]int{}
	var depth func(Hash) int // the reader of packs has made sure that this is not deep
	depth = func(h Hash) int {
		if d, ok := depths[h]; ok {
			return d
		}
		d := 0
		if p := r.objects[h].packed; p != nil && !p.base.IsZero() && in[p.base] {
			if d = depth(p.base) + 1; d > maxDepth {
				d = 0
			}
		}
		depths[h] = d
		return d
	}
	var out bytes.Buffer
	out.WriteString("PACK")
	binary.Write(&out, binary.BigEndian, [2]uint32{2, uint32(len(objects))}) // the version of the format
	for _, h := range objects {
		o := r.objects[h]
		switch {
		case depth(h) > 0:
			writeHead(&out, plumbing.REFDeltaObject, o.packed.length)
			out.Write(o.packed.base[:])
			out.Write(o.packed.zlib)
		case o.packed != nil && o.packed.base.IsZero():
			writeHead(&out, o.kind, o.packed.length)
			out.Write(o.packed.zlib)
		default:
			writeHead(&out, o.kind, int64(len(o.content)))
			z := zlib.NewWriter(&out)
			z.Write(o.content)
			if err := z.Close(); err != nil {
				return nil, err
			}
		}
	}
	sum := sha1.Sum(out.Bytes())
	out.Write(sum[:])
	return out.Bytes(), nil
}

// writeHead writes the type and the length of an entry: four bits of the length, and then seven in each byte.
func writeHead(out *bytes.Buffer, kind plumbing.ObjectType, length int64) {
	c := byte(kind)<<4 | byte(length&0x0f)
	for length >>= 4; length > 0; length >>= 7 {
		out.WriteByte(c | 0x80)
		c = byte(length & 0x7f)
	}
	out.WriteByte(c)
}

// reach lists the objects that these commits need, and that are not in known. It adds them there.
func (r *Repo) reach(commits []Hash, known map[Hash]bool) (found []Hash, err error) {
	if known == nil {
		known = map[Hash]bool{}
	}
	type step struct {
		hash Hash
		kind plumbing.ObjectType
	}
	var next []step
	add := func(h Hash, kind plumbing.ObjectType) {
		if !known[h] {
			known[h] = true
			next = append(next, step{h, kind})
		}
	}
	for _, h := range commits {
		add(h, plumbing.CommitObject)
	}
	for len(next) > 0 {
		at := next[len(next)-1]
		next = next[:len(next)-1]
		found = append(found, at.hash)
		switch at.kind {
		case plumbing.CommitObject:
			tree, parents, err := r.commit(at.hash)
			if err != nil {
				return nil, err
			}
			add(tree, plumbing.TreeObject)
			for _, p := range parents {
				add(p, plumbing.CommitObject)
			}
		case plumbing.TreeObject:
			entries, err := r.tree(at.hash)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				switch e.mode {
				case modeFolder:
					add(e.hash, plumbing.TreeObject)
				case modeModule: // a commit of another repo
				default:
					add(e.hash, plumbing.BlobObject)
				}
			}
		default:
			if _, err := r.content(at.hash, at.kind); err != nil {
				return nil, err
			}
		}
	}
	return found, nil
}

// Contains says whether the commit is the older one or comes after it.
func (r *Repo) Contains(commit, older Hash) (bool, error) {
	seen, next := map[Hash]bool{commit: true}, []Hash{commit}
	for len(next) > 0 {
		at := next[len(next)-1]
		next = next[:len(next)-1]
		if at == older {
			return true, nil
		}
		_, parents, err := r.commit(at)
		if err != nil {
			return false, err
		}
		for _, p := range parents {
			if !seen[p] {
				seen[p] = true
				next = append(next, p)
			}
		}
	}
	return false, nil
}

func (r *Repo) content(h Hash, kind plumbing.ObjectType) ([]byte, error) {
	o := r.objects[h]
	if o == nil {
		return nil, errMissing
	}
	if o.kind != kind {
		return nil, errorf("%s is a %s and not a %s", h, o.kind, kind)
	}
	return o.content, nil
}

// commit reads the lines at the beginning of a commit: its tree, and then each parent.
func (r *Repo) commit(h Hash) (tree Hash, parents []Hash, err error) {
	text, err := r.content(h, plumbing.CommitObject)
	if err != nil {
		return tree, nil, err
	}
	for line := range strings.Lines(string(text)) {
		what, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		first := tree.IsZero()
		if first != (what == "tree") || !first && what != "parent" {
			break
		}
		if !plumbing.IsHash(name) {
			return tree, nil, errorf("the commit %s is damaged", h)
		}
		if first {
			tree = plumbing.NewHash(name)
		} else {
			parents = append(parents, plumbing.NewHash(name))
		}
	}
	if tree.IsZero() {
		return tree, nil, errorf("the commit %s is damaged", h)
	}
	return tree, parents, nil
}

// The modes of Git. A file that is a program has another one.
const (
	modeFile   = "100644"
	modeFolder = "40000"
	modeLink   = "120000"
	modeModule = "160000"
)

// entry is a file or folder in a tree.
type entry struct {
	mode, name string
	hash       Hash
}

func (r *Repo) tree(h Hash) (entries []entry, err error) {
	rest, err := r.content(h, plumbing.TreeObject)
	if err != nil {
		return nil, err
	}
	for len(rest) > 0 {
		head, after, ok := bytes.Cut(rest, []byte{0})
		mode, name, both := strings.Cut(string(head), " ")
		if !ok || !both || len(after) < len(Hash{}) {
			return nil, errorf("the tree %s is damaged", h)
		}
		// Git makes no such names, and refuses to check them out.
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") || strings.EqualFold(name, ".git") {
			return nil, errorf("the tree %s has the name %q, which Git does not allow", h, name)
		}
		e := entry{mode: mode, name: name}
		copy(e.hash[:], after)
		entries, rest = append(entries, e), after[len(e.hash):]
	}
	return entries, nil
}

func (r *Repo) write(kind plumbing.ObjectType, content []byte) Hash {
	h := plumbing.ComputeHash(kind, content)
	if r.objects[h] == nil {
		r.objects[h] = &object{kind: kind, content: content}
		r.bytes += int64(len(content))
	}
	return h
}

// storage is the repo as go-git's reader of packs uses it.
type storage struct{ *Repo }

func (s storage) NewEncodedObject() plumbing.EncodedObject { return &plumbing.MemoryObject{} }

func (s storage) SetEncodedObject(o plumbing.EncodedObject) (Hash, error) {
	in, err := o.Reader()
	if err != nil {
		return Hash{}, err
	}
	content := make([]byte, o.Size())
	if _, err := io.ReadFull(in, content); err != nil {
		return Hash{}, err
	}
	return s.write(o.Type(), content), nil
}

func (s storage) EncodedObject(kind plumbing.ObjectType, h Hash) (plumbing.EncodedObject, error) {
	found := s.objects[h]
	if found == nil || kind != plumbing.AnyObject && found.kind != kind {
		return nil, plumbing.ErrObjectNotFound
	}
	o := &plumbing.MemoryObject{}
	o.SetType(found.kind)
	o.Write(found.content)
	return o, nil
}

func (s storage) HasEncodedObject(h Hash) error {
	if s.objects[h] == nil {
		return plumbing.ErrObjectNotFound
	}
	return nil
}

func (s storage) EncodedObjectSize(h Hash) (int64, error) {
	if s.objects[h] == nil {
		return 0, plumbing.ErrObjectNotFound
	}
	return int64(len(s.objects[h].content)), nil
}

// The reader of packs does not call these two.

func (storage) IterEncodedObjects(plumbing.ObjectType) (storer.EncodedObjectIter, error) {
	return nil, errors.ErrUnsupported
}

func (storage) AddAlternate(string) error { return errors.ErrUnsupported }
