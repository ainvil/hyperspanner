package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"

	"github.com/ainvil/hyperspanner/internal/wire"
	"github.com/ainvil/hyperspanner/server/internal/repo"
)

// The server speaks version 0 of Git's protocol over HTTP, which every git knows:
// https://git-scm.com/docs/http-protocol and https://git-scm.com/docs/pack-protocol.
// The few messages that it needs are written here, since go-git's package for them also brings in the reading of Git's settings and files.

// withGit lets only a machine of the person through. The key of its runner is the password that git sends, and the name beside it does not count.
func (s *server) withGit(handle func(http.ResponseWriter, *http.Request, Machine)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, key, _ := r.BasicAuth()
		m, err := s.useKey(r, key)
		if err != nil {
			failGit(w, err)
			return
		}
		handle(w, r, m)
	}
}

// failGit answers with a text, which git prints.
func failGit(w http.ResponseWriter, err error) {
	why := refusedNoKey // as git begins, without a key
	if err != why {
		why = refusalOf(err)
	}
	if why.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="hyperspanner"`) // else git does not ask its credential helper
	}
	http.Error(w, why.Text, why.status)
}

// The two services of the protocol, by the names of the programs that they stand for.
const (
	uploadPack  = "git-upload-pack"  // for a clone and a fetch
	receivePack = "git-receive-pack" // for a push
)

// listBranches begins each fetch and each push.
func (s *server) listBranches(w http.ResponseWriter, r *http.Request, m Machine) {
	service := r.URL.Query().Get("service")
	if service != uploadPack && service != receivePack {
		failGit(w, refusedRequest)
		return
	}
	saved, err := s.store.repo(r.Context(), m.owner, false)
	if err != nil {
		failGit(w, err)
		return
	}
	can := "object-format=sha1 agent=hyperspanner "
	var lines []string
	if service == uploadPack {
		can += "multi_ack_detailed"
		if !saved.main.IsZero() {
			can += " symref=HEAD:refs/heads/" + mainBranch
			lines = append(lines, saved.main.String()+" HEAD")
		}
	} else {
		can += "report-status delete-refs ofs-delta atomic side-band-64k"
	}
	if !saved.main.IsZero() {
		saved.branches[mainBranch] = saved.main
	}
	for _, name := range slices.Sorted(maps.Keys(saved.branches)) {
		lines = append(lines, saved.branches[name].String()+" refs/heads/"+name)
	}
	if lines == nil {
		lines = []string{repo.Hash{}.String() + " capabilities^{}"}
	}
	lines[0] += "\x00" + can
	var out bytes.Buffer
	e := pktline.NewEncoder(&out)
	e.EncodeString("# service=" + service + "\n") // a write to a buffer does not fail
	e.Flush()
	for _, line := range lines {
		e.EncodeString(line + "\n")
	}
	e.Flush()
	w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
	w.Write(out.Bytes())
}

// maxWants is how long the lists of commits that git wants and has can be.
const maxWants = 4 << 20

// sendCommits answers a clone or a fetch. Git sends what it wants, and then some of what it has, in one or more requests.
func (s *server) sendCommits(w http.ResponseWriter, r *http.Request, m Machine) {
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		z, err := gzip.NewReader(r.Body)
		if err != nil {
			failGit(w, refusedRequest)
			return
		}
		body = z
	}
	var wants, haves []repo.Hash
	done := false
	lines := pktline.NewScanner(io.LimitReader(body, maxWants))
	for !done && lines.Scan() {
		line := strings.TrimSuffix(string(lines.Bytes()), "\n")
		what, hash, _ := strings.Cut(line, " ")
		hash, _, _ = strings.Cut(hash, " ") // what git can do follows the first one
		switch {
		case line == "":
		case line == "done":
			done = true
		case what == "want" && plumbing.IsHash(hash):
			wants = append(wants, plumbing.NewHash(hash))
		case what == "have" && plumbing.IsHash(hash):
			haves = append(haves, plumbing.NewHash(hash))
		default: // such as for a shallow clone, which the list of branches does not offer
			failGit(w, refusedRequest)
			return
		}
	}
	if lines.Err() != nil || len(wants) == 0 {
		failGit(w, refusedRequest)
		return
	}
	var out bytes.Buffer
	if err := s.packFor(r.Context(), &out, m.owner, wants, haves, done); err != nil {
		failGit(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-"+uploadPack+"-result")
	w.Write(out.Bytes())
}

// packFor says which of the haves the repo has too. Once git is done with them, the pack follows.
func (s *server) packFor(ctx context.Context, out io.Writer, owner string, wants, haves []repo.Hash, done bool) error {
	s.repos.sending.Lock()
	defer s.repos.sending.Unlock()
	saved, err := s.store.repo(ctx, owner, true)
	if err != nil {
		return err
	}
	objects, err := repo.Open(saved.pack)
	if err != nil {
		return err
	}
	for _, want := range wants {
		if !objects.Has(want) {
			return refusedMoved
		}
	}
	haves = slices.DeleteFunc(haves, func(h repo.Hash) bool { return !objects.Has(h) })
	e := pktline.NewEncoder(out)
	for _, have := range haves {
		e.EncodeString("ACK " + have.String() + " common\n")
	}
	if !done || len(haves) == 0 {
		e.EncodeString("NAK\n")
	} else {
		e.EncodeString("ACK " + haves[len(haves)-1].String() + "\n")
	}
	if !done {
		return nil
	}
	pack, err := objects.PackFor(wants, haves)
	if err != nil {
		return err
	}
	_, err = out.Write(pack)
	return err
}

// maxPushed is how many branches one push can change.
const maxPushed = 100

// takeBranches answers a push.
func (s *server) takeBranches(w http.ResponseWriter, r *http.Request, m Machine) {
	// The server has a shorter limit for other requests.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(wire.UploadTimeout)); err != nil {
		failGit(w, err)
		return
	}
	var pushed []pushedBranch
	var can []string
	for lines := pktline.NewScanner(r.Body); ; {
		if !lines.Scan() || len(pushed) > maxPushed {
			failGit(w, refusedRequest)
			return
		}
		if len(lines.Bytes()) == 0 {
			break
		}
		line, more, first := strings.Cut(strings.TrimSuffix(string(lines.Bytes()), "\n"), "\x00")
		if first {
			can = strings.Fields(more)
		}
		if strings.HasPrefix(line, "shallow ") {
			continue // the commits that are missing are an error later
		}
		parts := strings.SplitN(line, " ", 3)
		if len(parts) != 3 || !plumbing.IsHash(parts[0]) || !plumbing.IsHash(parts[1]) {
			failGit(w, refusedRequest)
			return
		}
		pushed = append(pushed, pushedBranch{parts[2], plumbing.NewHash(parts[0]), plumbing.NewHash(parts[1])})
	}
	w.Header().Set("Content-Type", "application/x-"+receivePack+"-result")
	if len(pushed) == 0 { // before a large push, git asks in this way whether the key works
		return
	}
	pack, err := io.ReadAll(io.LimitReader(r.Body, repo.MaxBytes+1))
	if err == nil && len(pack) > repo.MaxBytes {
		err = repo.ErrTooLarge
		io.Copy(io.Discard, r.Body) // git reads the answer only once it has sent everything
	}
	if err == nil {
		err = s.takePush(r.Context(), m, pushed, pack)
	}
	if err == nil {
		slog.Info("branches pushed", "machine", m.ID, "branches", len(pushed))
		s.changes.tell(m.owner)
	}
	w.Write(pushReport(pushed, err, slices.Contains(can, "side-band-64k")))
}

// branchOf returns the name of a branch that a machine may push.
func branchOf(ref string) (string, error) {
	name, ok := strings.CutPrefix(ref, "refs/heads/")
	switch {
	case !ok:
		return "", refusedBranch("the server takes only branches")
	case name == mainBranch || strings.HasPrefix(name, mainBranch+"/"): // git cannot have both
		return "", refusedBranch("main moves only after the person’s yes, so push a branch with another name")
	case name == remoteBranch:
		return "", refusedBranch("the server itself keeps this branch, with what the remote of the repo has")
	case name == "HEAD" || !wire.ValidName(name) || plumbing.ReferenceName(ref).Validate() != nil:
		return "", refusedBranch("the server does not take a branch with this name, which can have at most 100 characters")
	}
	return name, nil
}

func refusedBranch(why string) error { return &refusal{http.StatusConflict, "bad_branch", why} }

// pushReport says for each branch whether the server took it. With a side band, git also prints that the person has to agree, or an error with more than one line.
func pushReport(pushed []pushedBranch, err error, sideBand bool) []byte {
	var report, out bytes.Buffer
	lines := pktline.NewEncoder(&report)
	lines.EncodeString("unpack ok\n")
	var why, rest string
	var more bool
	var asks []string
	var of *refusedRef
	errors.As(err, &of)
	if err != nil {
		var wrong *repo.Error
		if errors.As(err, &wrong) {
			why = wire.ErrorText(wrong)
		} else {
			why = refusalOf(err).Text
		}
		why, rest, more = strings.Cut(why, "\n")
	}
	for _, p := range pushed {
		switch {
		case err == nil:
			lines.EncodeString("ok " + p.ref + "\n")
			if !p.new.IsZero() {
				asks = append(asks, strings.TrimPrefix(p.ref, "refs/heads/"))
			}
		case of == nil || of.ref == p.ref:
			lines.EncodeString(fmt.Sprintf("ng %s %s\n", p.ref, why))
		default:
			lines.EncodeString(fmt.Sprintf("ng %s the server takes all branches of a push or none\n", p.ref))
		}
	}
	lines.Flush()
	if !sideBand {
		return report.Bytes()
	}
	e := pktline.NewEncoder(&out)
	if more {
		e.EncodeString("\x02" + why + "\n" + rest + "\n")
	}
	if asks != nil {
		e.EncodeString("\x02" + askedOfPerson(asks) + "\n")
	}
	for piece := range slices.Chunk(report.Bytes(), 32<<10) {
		e.Encode(append([]byte{1}, piece...))
	}
	e.Flush()
	return out.Bytes()
}
